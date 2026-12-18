package api

// 影音下载：把某一集 / 一首歌做成文件存到 data/downloads。
//
// 为什么也走 jobs 表：一集 40 分钟的高清要下几百兆、几十个分段，
// 同步请求必然被反代 504；而且用户要能看到「下到 63% 了」。
//
// 和导出不一样的地方只有一处：文件可能很大，所以下载链接是签名的，
// 前端可以直接 <a href> 让浏览器流式保存，不必先读成 blob 塞进内存。

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jiyueji/LookSaver/internal/export"
	"github.com/jiyueji/LookSaver/internal/media"
	"github.com/jiyueji/LookSaver/internal/store"
)

// 同时最多下 2 集：再多就是把出口带宽和磁盘 IO 一起打满。
var mediaDLSlots = make(chan struct{}, 2)

type mediaDownloadPayload struct {
	Item    string `json:"item"`
	Edition int    `json:"edition"`
	Episode int    `json:"episode"`
	// Episodes 非空表示「打包下多集」：一次任务下完再压成一个 zip。
	// 单集任务不带这个字段，老任务也能照常重试。
	Episodes []int  `json:"episodes,omitempty"`
	Pack     bool   `json:"pack,omitempty"`
	Title    string `json:"title"`
	EpTitle  string `json:"epTitle"`
	Provider string `json:"provider"`
	Quality  string `json:"quality"`

	// 三期：从影库 / 音仓的条目下载。带 LibraryID 时不看 Item / Edition，
	// 直接按库里存的地址取——库里的片子不该依赖 1 小时就过期的作品缓存。
	LibraryID int64 `json:"libraryId,omitempty"`
}

// maxMediaPackEpisodes 一次最多打多少集。再多就不是「整季」而是「整站」了，
// 磁盘和出口带宽都扛不住，也让用户等不到结果。
const maxMediaPackEpisodes = 200

type mediaDownloadResp struct {
	JobID      int64  `json:"jobId"`
	Status     string `json:"status"`
	Progress   int    `json:"progress"`
	Title      string `json:"title,omitempty"`
	FileName   string `json:"fileName,omitempty"`
	FileSize   int64  `json:"fileSize,omitempty"`
	ServerPath string `json:"serverPath,omitempty"`
	Download   string `json:"downloadUrl,omitempty"`
	// Total 是这次要下几集，Pack 为真时前端会显示「整季」
	Total int  `json:"total,omitempty"`
	Pack  bool `json:"pack,omitempty"`
	// Missing 是打包时没下下来的那几集（其余都在包里）
	Missing []string `json:"missing,omitempty"`
	Error   string   `json:"error,omitempty"`
}

func (s *Server) handleMediaDownloadCreate(w http.ResponseWriter, r *http.Request) {
	claims := ClaimsFrom(r.Context())
	if !s.checkQuota(w, r, claims.UserID, store.JobTypeMedia, s.cfg.DailyMediaLimit, "下载") {
		return
	}
	var in mediaDownloadPayload
	if err := decodeJSON(r, &in); err != nil {
		writeErr(w, r, http.StatusBadRequest, "BAD_REQUEST", "请求体格式不对")
		return
	}
	// 影库来的下载：作品编号不是必需的，条目在库里
	if in.LibraryID == 0 && strings.TrimSpace(in.Item) == "" {
		writeErr(w, r, http.StatusBadRequest, "BAD_REQUEST", "缺少作品编号")
		return
	}
	in.Episodes = normalizeEpisodeList(in.Episodes)
	if len(in.Episodes) > maxMediaPackEpisodes {
		writeErr(w, r, http.StatusBadRequest, "TOO_MANY", fmt.Sprintf("一次最多下 %d 集", maxMediaPackEpisodes))
		return
	}
	if len(in.Episodes) > 1 {
		in.Pack = true
		if in.Episode == 0 {
			in.Episode = in.Episodes[0]
		}
	}
	if in.LibraryID > 0 {
		// 库内下载：先用第一条确认地址还在，建任务前就报错，别让用户等一个必然失败的任务
		if in.Episode == 0 && len(in.Episodes) > 0 {
			in.Episode = in.Episodes[0]
		}
		refs, err := s.lib.EntryRefs(r.Context(), claims.UserID, in.LibraryID, in.Episodes)
		if err != nil {
			writeErr(w, r, http.StatusNotFound, "MEDIA_NOT_FOUND", err.Error())
			return
		}
		in.Title, in.EpTitle = refs[0].ItemTitle, refs[0].EpTitle
		in.Provider, in.Quality = refs[0].Provider, refs[0].Quality
		jobID, ok := s.createJobLimited(w, r, claims.UserID, store.JobTypeMedia, s.cfg.DailyMediaLimit, "下载", in)
		if !ok {
			return
		}
		s.safeGo("mediadl", jobID, func() { s.runMediaDownload(jobID, claims.UserID, in) })
		writeJSON(w, http.StatusAccepted, mediaDownloadResp{
			JobID: jobID, Status: "queued", Title: displayTitle(in),
			Total: len(in.Episodes), Pack: in.Pack,
		})
		return
	}

	// 先用第一集确认作品还在缓存里：缓存过期时这里就该报「重新搜索」，
	// 别等任务建好了才在后台失败。
	ref, err := s.media.EpisodeRef(in.Item, in.Edition, in.Episode)
	if err != nil {
		writeErr(w, r, http.StatusNotFound, "MEDIA_NOT_FOUND", err.Error())
		return
	}
	in.Title, in.EpTitle = ref.ItemTitle, ref.EpTitle
	in.Provider, in.Quality = ref.Provider, ref.Quality

	jobID, ok := s.createJobLimited(w, r, claims.UserID, store.JobTypeMedia, s.cfg.DailyMediaLimit, "下载", in)
	if !ok {
		return
	}
	s.safeGo("mediadl", jobID, func() { s.runMediaDownload(jobID, claims.UserID, in) })

	writeJSON(w, http.StatusAccepted, mediaDownloadResp{
		JobID: jobID, Status: "queued", Title: displayTitle(in),
		Total: len(in.Episodes), Pack: in.Pack,
	})
}

// normalizeEpisodeList 去重 + 升序，顺手剔掉 0 和负数。
func normalizeEpisodeList(in []int) []int {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[int]bool, len(in))
	out := make([]int, 0, len(in))
	for _, v := range in {
		if v <= 0 || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	sort.Ints(out)
	return out
}

// handleMediaDownloadGet 返回进度。job.Result 里放着扩展名与最终文件名。
func (s *Server) handleMediaDownloadGet(w http.ResponseWriter, r *http.Request) {
	claims := ClaimsFrom(r.Context())
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, r, http.StatusBadRequest, "BAD_REQUEST", "任务号不合法")
		return
	}
	job, err := s.st.GetJob(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, r, http.StatusNotFound, "NOT_FOUND", "任务不存在")
		return
	}
	if err != nil {
		writeErr(w, r, http.StatusInternalServerError, "DB_ERROR", "读取任务失败")
		return
	}
	if job.Type != store.JobTypeMedia {
		writeErr(w, r, http.StatusBadRequest, "BAD_TYPE", "这不是下载任务")
		return
	}
	if job.UserID != claims.UserID && claims.Role != "admin" {
		writeErr(w, r, http.StatusForbidden, "FORBIDDEN", "无权查看该任务")
		return
	}

	resp := mediaDownloadResp{
		JobID: job.ID, Status: job.Status, Progress: job.Progress, Error: job.ErrorMsg,
	}
	var payload mediaDownloadPayload
	_ = json.Unmarshal([]byte(job.Payload), &payload)
	resp.Title = displayTitle(payload)
	resp.Pack = payload.Pack
	resp.Total = len(payload.Episodes)
	if resp.Total == 0 {
		resp.Total = 1
	}

	if job.Status == "done" {
		var result struct {
			Ext      string   `json:"ext"`
			FileName string   `json:"fileName"`
			Size     int64    `json:"size"`
			Missing  []string `json:"missing"`
		}
		_ = json.Unmarshal([]byte(job.Result), &result)
		resp.FileName = result.FileName
		resp.FileSize = result.Size
		resp.Missing = result.Missing
		if path := s.mediaDownloadPath(job.ID, result.Ext); path != "" {
			if st, err := os.Stat(path); err == nil {
				resp.FileSize = st.Size()
				resp.ServerPath = s.mediaRelPath(filepath.Base(path))
				sig, exp := s.media.SignPath(fmt.Sprintf("dl|%d", job.ID), 6*time.Hour)
				resp.Download = fmt.Sprintf("%s/api/v1/media/download/%d/file?exp=%d&sig=%s",
					baseURL(r), job.ID, exp, sig)
			}
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

// handleMediaDownloadFile 把下好的文件发出去。签名绑定任务号，6 小时有效，
// 这样浏览器可以直接下载（<a href> 带不了 Authorization 头）。
func (s *Server) handleMediaDownloadFile(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		http.Error(w, "任务号不合法", http.StatusBadRequest)
		return
	}
	q := r.URL.Query()
	exp := int64(atoi(q.Get("exp")))
	if !s.media.Verify(fmt.Sprintf("dl|%d", id), q.Get("sig"), exp) {
		http.Error(w, "下载链接无效或已过期", http.StatusForbidden)
		return
	}
	job, err := s.st.GetJob(r.Context(), id)
	if err != nil || job.Type != store.JobTypeMedia {
		http.Error(w, "任务不存在", http.StatusNotFound)
		return
	}
	if job.Status != "done" {
		http.Error(w, "任务还没完成", http.StatusConflict)
		return
	}
	var result struct {
		Ext      string `json:"ext"`
		FileName string `json:"fileName"`
	}
	_ = json.Unmarshal([]byte(job.Result), &result)
	path := s.mediaDownloadPath(id, result.Ext)
	if path == "" {
		http.Error(w, "文件已被清理，请重新下载", http.StatusNotFound)
		return
	}
	if st, err := os.Stat(path); err != nil || st.Size() == 0 {
		http.Error(w, "这个文件是空的（源站没给出内容），换个源再试", http.StatusGone)
		return
	}
	name := result.FileName
	if name == "" {
		name = "looksaver_" + strconv.FormatInt(id, 10) + "." + result.Ext
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"; filename*=UTF-8''%s`,
		asciiFallback(name), urlEscape(name)))
	http.ServeFile(w, r, path)
}

// displayTitle 拼任务列表里那一行字：作品名 + 第几集 / 全N集。
func displayTitle(p mediaDownloadPayload) string {
	it := strings.TrimSpace(p.Title)
	if p.Pack && len(p.Episodes) > 1 {
		return fmt.Sprintf("%s 全%d集", it, len(p.Episodes))
	}
	ep := strings.TrimSpace(p.EpTitle)
	if ep == "" || ep == it {
		return it
	}
	if strings.HasPrefix(ep, "第") && strings.Contains(ep, "集") {
		return it + " " + ep
	}
	return it + " " + ep
}

func (s *Server) mediaDownloadDir() string {
	dir := filepath.Join(filepath.Dir(s.cfg.DBPath), "downloads")
	_ = os.MkdirAll(dir, 0o755)
	return dir
}

func (s *Server) mediaDownloadPath(jobID int64, ext string) string {
	if ext == "" {
		return ""
	}
	return filepath.Join(s.mediaDownloadDir(), fmt.Sprintf("job_%d.%s", jobID, ext))
}

func (s *Server) mediaRelPath(name string) string {
	abs := filepath.Join(s.mediaDownloadDir(), name)
	candidates := []string{".", filepath.Join(filepath.Dir(s.cfg.DBPath), "..")}
	for _, base := range candidates {
		if rel, err := filepath.Rel(base, abs); err == nil && !strings.HasPrefix(rel, "..") {
			return filepath.ToSlash(rel)
		}
	}
	return abs
}

// runMediaDownload 真正干活：边下边写盘，进度按百分比回写 jobs 表。
// 一集直接出原文件；多集先逐集落临时目录，最后压成一个 zip，进度按「已完成集数 + 当前集进度」折算。
func (s *Server) runMediaDownload(jobID, userID int64, p mediaDownloadPayload) {
	mediaDLSlots <- struct{}{}
	defer func() { <-mediaDLSlots }()

	eps := p.Episodes
	if len(eps) == 0 {
		eps = []int{p.Episode}
	}
	// 整季十几集、每集几百兆，30 分钟肯定不够；给足时间但必须有上限
	limit := 30 * time.Minute
	if len(eps) > 1 {
		limit = 3 * time.Hour
	}
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	_ = s.st.UpdateJob(ctx, jobID, "running", 1, "", "")

	refs := make([]media.EpisodeRef, 0, len(eps))
	if p.LibraryID > 0 {
		// 影库 / 音仓：地址在库里，跟作品缓存无关
		got, err := s.lib.EntryRefs(ctx, userID, p.LibraryID, p.Episodes)
		if err != nil {
			s.failMediaDownload(jobID, err.Error())
			return
		}
		refs = got
	} else {
		for _, idx := range eps {
			ref, err := s.media.EpisodeRef(p.Item, p.Edition, idx)
			if err != nil {
				s.failMediaDownload(jobID, fmt.Sprintf("第 %d 集取不到：%s", idx, err.Error()))
				return
			}
			refs = append(refs, ref)
		}
	}

	lastPct := -1
	progress := func(pct int, _ string) {
		if pct < 1 {
			pct = 1
		}
		if pct > 99 {
			pct = 99
		}
		if pct == lastPct {
			return
		}
		lastPct = pct
		_ = s.st.UpdateJob(context.Background(), jobID, "running", pct, "", "")
	}

	// 先写临时文件，成功后再改名：中途失败不会留下一个「看着像成片」的半截文件
	tmp := filepath.Join(s.mediaDownloadDir(), fmt.Sprintf("job_%d.part", jobID))

	var (
		ext     string
		name    string
		missing []string
		err     error
	)
	if len(refs) == 1 {
		ext, err = s.saveOne(ctx, refs[0], tmp, progress)
		if err == nil {
			name = export.SafeName(refs[0].Title()) + "." + ext
		}
	} else {
		ext, missing, err = s.savePack(ctx, jobID, refs, tmp, progress)
		if err == nil {
			name = export.SafeName(refs[0].ItemTitle) + " 全" + strconv.Itoa(len(refs)) + "集.zip"
		}
	}
	if err != nil {
		_ = os.Remove(tmp)
		s.failMediaDownload(jobID, err.Error())
		return
	}

	path := s.mediaDownloadPath(jobID, ext)
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		s.failMediaDownload(jobID, "保存文件失败："+err.Error())
		return
	}
	st, err := os.Stat(path)
	if err != nil || st.Size() == 0 {
		_ = os.Remove(path)
		s.failMediaDownload(jobID, "下载到的内容不完整（源站可能返回了错误页）")
		return
	}
	// 采集站偶尔不给 4xx，直接回一页 HTML。按「开头是不是 HTML」判比按体积判准：
	// 体积阈值会把真正的短视频/试听片段当成坏文件删掉。
	if isHTMLErrorPage(path) {
		_ = os.Remove(path)
		s.failMediaDownload(jobID, "源站返回的是网页而不是音视频文件，换一条线路试试")
		return
	}

	result, _ := json.Marshal(map[string]any{
		"ext":      ext,
		"fileName": name,
		"size":     st.Size(),
		"total":    len(refs),
		"missing":  missing,
	})
	// 终态写库同样不能用任务 ctx：恰好在超时边缘完成时它可能已过期，
	// 成果都落盘了却报不出 done，比直接失败更迷惑。
	finCtx, finCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer finCancel()
	_ = s.st.UpdateJobResult(finCtx, jobID, string(result))
	_ = s.st.UpdateJob(finCtx, jobID, "done", 100, "", "")
	slog.Info("影音下载完成", "job", jobID, "file", path, "size", st.Size(),
		"episodes", len(refs), "missing", len(missing))
}

// saveOne 把一集写进 dst，返回扩展名。dst 由调用方决定（单集是 .part，打包时是临时目录里的文件）。
func (s *Server) saveOne(ctx context.Context, ref media.EpisodeRef, dst string, progress func(int, string)) (string, error) {
	f, err := os.Create(dst)
	if err != nil {
		return "", fmt.Errorf("写文件失败：%w", err)
	}
	ext, err := s.media.SaveEpisode(ctx, ref, f, progress)
	if cerr := f.Close(); err == nil && cerr != nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(dst)
		return "", err
	}
	if isHTMLErrorPage(dst) {
		_ = os.Remove(dst)
		return "", errors.New("源站返回的是网页而不是音视频文件")
	}
	return ext, nil
}

// savePack 逐集下载到临时目录，再压成一个 zip 写到 dst（不压缩，视频本来就压不动）。
// 单集失败不中断：能下几集算几集，缺的那几集写进包里的「缺失.txt」，返回值也带出去。
// 只有一集都没成时才整体失败——那种情况一般是源整体挂了，给个空包没意义。
func (s *Server) savePack(ctx context.Context, jobID int64, refs []media.EpisodeRef, dst string, progress func(int, string)) (string, []string, error) {
	work, err := os.MkdirTemp(s.mediaDownloadDir(), fmt.Sprintf(".work_%d_", jobID))
	if err != nil {
		return "", nil, fmt.Errorf("建临时目录失败：%w", err)
	}
	defer os.RemoveAll(work)

	n := len(refs)
	exts := make([]string, n)
	missing := make([]string, 0)
	reasons := make([]string, 0, n)

	for i, ref := range refs {
		// 第 i 集占 [i/n, (i+1)/n) 这段进度
		sub := func(p int, _ string) { progress((i*100+p)/n, "") }
		ext, err := s.saveOne(ctx, ref, filepath.Join(work, fmt.Sprintf("ep_%03d.bin", i)), sub)
		if err != nil {
			missing = append(missing, ref.Title())
			reasons = append(reasons, fmt.Sprintf("%s：%s", ref.Title(), err.Error()))
			progress((i+1)*100/n, "")
			continue
		}
		exts[i] = ext
		progress((i+1)*100/n, "")
	}
	if len(missing) == n {
		return "", missing, fmt.Errorf("这一批 %d 集全部失败，第一集的失败原因：%s", n, reasons[0])
	}

	f, err := os.Create(dst)
	if err != nil {
		return "", nil, fmt.Errorf("写压缩包失败：%w", err)
	}
	zw := zip.NewWriter(f)

	// 缺集的说明放进包里：用户在解压后能直接看到少了哪几集，不用回来翻任务中心
	if len(missing) > 0 {
		w, err := zw.CreateHeader(&zip.FileHeader{Name: "缺失.txt", Method: zip.Deflate})
		if err == nil {
			_, err = w.Write([]byte(buildMissingNote(refs[0].ItemTitle, reasons)))
		}
		if err != nil {
			zw.Close()
			f.Close()
			return "", nil, fmt.Errorf("写缺失说明失败：%w", err)
		}
	}

	for i, ref := range refs {
		if exts[i] == "" {
			continue
		}
		src := filepath.Join(work, fmt.Sprintf("ep_%03d.bin", i))
		in, err := os.Open(src)
		if err != nil {
			zw.Close()
			f.Close()
			return "", nil, fmt.Errorf("读第 %d 集临时文件失败：%w", i+1, err)
		}
		entry := packEntryName(ref, exts[i])
		w, err := zw.CreateHeader(&zip.FileHeader{Name: entry, Method: zip.Store})
		if err == nil {
			_, err = io.Copy(w, in)
		}
		in.Close()
		if err != nil {
			zw.Close()
			f.Close()
			return "", nil, fmt.Errorf("打包第 %d 集失败：%w", i+1, err)
		}
	}
	if err := zw.Close(); err != nil {
		f.Close()
		return "", nil, fmt.Errorf("收尾压缩包失败：%w", err)
	}
	if err := f.Close(); err != nil {
		return "", nil, fmt.Errorf("收尾压缩包失败：%w", err)
	}
	return "zip", missing, nil
}

// buildMissingNote 是压缩包里那份说明的文字。带上线路和时间：
// 同一部剧换个线路往往就能补齐，用户需要知道是用哪条线路失败的。
func buildMissingNote(title string, reasons []string) string {
	var b strings.Builder
	b.WriteString("收藏宝库 · 打包下载说明\n\n")
	fmt.Fprintf(&b, "作品：%s\n", title)
	fmt.Fprintf(&b, "时间：%s\n", time.Now().Format("2006-01-02 15:04"))
	fmt.Fprintf(&b, "缺了 %d 集（其余都已正常打包）：\n", len(reasons))
	for _, r := range reasons {
		b.WriteString("  - " + r + "\n")
	}
	b.WriteString("\n换一条线路重新下一遍，通常就能补上。\n")
	return b.String()
}

// packEntryName 压缩包里那一集的显示名：作品名 + 集名 + 扩展名。
// 集名就是作品名（单集电影那种）时只留作品名，别拼成「XX XX.mp4」。
func packEntryName(ref media.EpisodeRef, ext string) string {
	title := export.SafeName(ref.ItemTitle)
	base := strings.TrimSpace(ref.EpTitle)
	name := title
	switch {
	case base == "" || base == ref.ItemTitle:
		// 只有作品名就够
	default:
		name = title + " " + export.SafeName(base)
	}
	if ext != "" {
		name += "." + ext
	}
	return name
}

func (s *Server) failMediaDownload(jobID int64, msg string) {
	slog.Warn("影音下载失败", "job", jobID, "err", msg)
	// 这里绝不能用任务的 ctx：超时恰恰是最常见的失败原因，走到这里时那个 ctx
	// 已经死了，拿它写库会静默失败，任务从此永远卡在 running——删除只认终态，
	// 用户只能重启进程。终态写入必须用独立的新 ctx。
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = s.st.UpdateJob(ctx, jobID, "failed", 0, "MEDIA_DL_FAILED", msg)
}

// isHTMLErrorPage 看文件开头像不像网页。只读 512 字节，读不到就当不是。
func isHTMLErrorPage(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	head := make([]byte, 512)
	n, _ := f.Read(head)
	if n == 0 {
		return false
	}
	s := strings.ToLower(strings.TrimSpace(string(head[:n])))
	for _, p := range []string{"<!doctype", "<html", "<head", "<body", "<?xml"} {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}
