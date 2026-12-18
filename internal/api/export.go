package api

// 导出：TXT / EPUB。走 jobs 表做异步任务，前端提交后轮询进度。
//
// 为什么异步：1500 章的书按 6 并发抓也要几分钟，同步请求会先被反代 504，
// 而且用户没法知道"到底是在跑还是死了"。
// 为什么导出时不复用 handleChapter：那条路径每次都要重读并解析书源配置，
// 1500 次解析纯属浪费，导出把 Engine 和 Source 准备好只解析一次。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jiyueji/LookSaver/internal/export"
	"github.com/jiyueji/LookSaver/internal/source/legado"
	"github.com/jiyueji/LookSaver/internal/store"
)

const (
	exportWorkers     = 6                // 单任务并发抓章
	exportJobsMax     = 2                // 同时跑的任务数，别把出口带宽打满
	exportChapterTTL  = 20 * time.Second // 单章抓取上限
	exportMaxChapters = 10000
)

type exportReq struct {
	BookSourceID int64  `json:"bookSourceId"`
	Format       string `json:"format"`
}

type exportResp struct {
	JobID  int64  `json:"jobId"`
	Status string `json:"status"`
	Format string `json:"format"`
}

// exportFromSourceReq 是「还没读过这本书，直接按来源下载」的入参。
// 它不要求 bookSourceId——搜索卡片上本来就没有，服务端自己建档。
type exportFromSourceReq struct {
	SourceID int64  `json:"sourceId"`
	BookURL  string `json:"bookUrl"`
	Title    string `json:"title"`
	Author   string `json:"author"`
	Format   string `json:"format"`
}

var exportSlots = make(chan struct{}, exportJobsMax)

// handleExportCreate 建任务并立刻返回，抓取在后台跑。
func (s *Server) handleExportCreate(w http.ResponseWriter, r *http.Request) {
	claims := ClaimsFrom(r.Context())
	if !s.checkQuota(w, r, claims.UserID, store.JobTypeExport, s.cfg.DailyExportLimit, "导出") {
		return
	}
	var req exportReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil {
		writeErr(w, r, http.StatusBadRequest, "BAD_REQUEST", "请求体不合法")
		return
	}
	format := strings.ToLower(strings.TrimSpace(req.Format))
	if format != "txt" && format != "epub" {
		writeErr(w, r, http.StatusBadRequest, "BAD_FORMAT", "只支持 txt 或 epub")
		return
	}
	if req.BookSourceID <= 0 {
		writeErr(w, r, http.StatusBadRequest, "BAD_REQUEST", "缺少 bookSourceId")
		return
	}
	ref, err := s.st.GetBookSourceRef(r.Context(), req.BookSourceID)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, r, http.StatusNotFound, "NOT_FOUND", "这本书还没有目录，请先打开一次阅读页")
		return
	}
	if err != nil {
		writeErr(w, r, http.StatusInternalServerError, "DB_ERROR", "读取书籍记录失败")
		return
	}

	jobID, ok := s.createJobLimited(w, r, claims.UserID, store.JobTypeExport, s.cfg.DailyExportLimit, "导出",
		store.ExportPayload{BookSourceID: req.BookSourceID, Format: format})
	if !ok {
		return
	}

	s.safeGo("export", jobID, func() { s.runExport(jobID, claims.UserID, ref, format) })
	writeJSON(w, http.StatusAccepted, exportResp{JobID: jobID, Status: "queued", Format: format})
}

// handleExportFromSource 让搜索结果直接能下单：只给 (源, 书籍地址) 就够。
//
// 之前只有 handleExportCreate，要求 bookSourceId——可搜索卡片上没有这个 id，
// 用户必须先把书打开一次阅读页才解锁下载按钮，这没有道理。
func (s *Server) handleExportFromSource(w http.ResponseWriter, r *http.Request) {
	claims := ClaimsFrom(r.Context())
	// 从搜索卡片直接下单这条路以前没查配额，等于把每日上限绕过去了
	if !s.checkQuota(w, r, claims.UserID, store.JobTypeExport, s.cfg.DailyExportLimit, "导出") {
		return
	}
	var req exportFromSourceReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil {
		writeErr(w, r, http.StatusBadRequest, "BAD_REQUEST", "请求体不合法")
		return
	}
	format := strings.ToLower(strings.TrimSpace(req.Format))
	if format != "txt" && format != "epub" {
		writeErr(w, r, http.StatusBadRequest, "BAD_FORMAT", "只支持 txt 或 epub")
		return
	}
	if req.SourceID <= 0 {
		writeErr(w, r, http.StatusBadRequest, "BAD_REQUEST", "缺少 sourceId")
		return
	}

	// 建档要抓详情 + 目录，给足时间（目录规则失配时源站本身就慢）
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	ref, err := s.ensureBookRecord(ctx, req.SourceID, req.BookURL, req.Title, req.Author)
	if err != nil {
		var be *bookErr
		if errors.As(err, &be) {
			writeErr(w, r, be.status, be.code, be.msg)
			return
		}
		writeErr(w, r, http.StatusInternalServerError, "DB_ERROR", err.Error())
		return
	}

	jobID, ok := s.createJobLimited(w, r, claims.UserID, store.JobTypeExport, s.cfg.DailyExportLimit, "导出",
		store.ExportPayload{BookSourceID: ref.BookSourceID, Format: format})
	if !ok {
		return
	}
	s.safeGo("export", jobID, func() { s.runExport(jobID, claims.UserID, ref, format) })
	writeJSON(w, http.StatusAccepted, exportResp{JobID: jobID, Status: "queued", Format: format})
}

type exportStatus struct {
	JobID        int64    `json:"jobId"`
	Status       string   `json:"status"`
	Progress     int      `json:"progress"`
	Format       string   `json:"format"`
	Title        string   `json:"title,omitempty"`
	Chapters     int      `json:"chapters,omitempty"`
	Written      int      `json:"written,omitempty"`
	Failed       int      `json:"failed,omitempty"`
	Stitched     int      `json:"stitched,omitempty"`
	Remaining    int      `json:"remaining,omitempty"`
	MixSources   []string `json:"mixSources,omitempty"`
	FailedTitles []string `json:"failedTitles,omitempty"`
	FileName     string   `json:"fileName,omitempty"`
	FileSize     int64    `json:"fileSize,omitempty"`
	ServerPath   string   `json:"serverPath,omitempty"`
	Error        string   `json:"error,omitempty"`
	ElapsedMS    int64    `json:"elapsedMs,omitempty"`
	Download     string   `json:"downloadUrl,omitempty"`
}

func (s *Server) handleExportGet(w http.ResponseWriter, r *http.Request) {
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
	// 任务只对发起人可见；管理员能看全部，便于排查
	if job.UserID != claims.UserID && claims.Role != "admin" {
		writeErr(w, r, http.StatusForbidden, "FORBIDDEN", "无权查看该任务")
		return
	}

	var payload store.ExportPayload
	_ = json.Unmarshal([]byte(job.Payload), &payload)
	resp := exportStatus{
		JobID: job.ID, Status: job.Status, Progress: job.Progress,
		Format: payload.Format, Error: job.ErrorMsg,
	}
	if job.Result != "" {
		var stat struct {
			Chapters     int      `json:"chapters"`
			Failed       int      `json:"failed"`
			Written      int      `json:"written"`
			Stitched     int      `json:"stitched"`
			Remaining    int      `json:"remaining"`
			Sources      []string `json:"sources"`
			FailedTitles []string `json:"failedTitles"`
		}
		if json.Unmarshal([]byte(job.Result), &stat) == nil {
			resp.Chapters, resp.Failed, resp.Written = stat.Chapters, stat.Failed, stat.Written
			resp.Stitched, resp.Remaining, resp.MixSources = stat.Stitched, stat.Remaining, stat.Sources
			resp.FailedTitles = stat.FailedTitles
		}
	}
	// 书名要先读出来，下面算展示文件名和下载响应时都要用
	if ref, err := s.st.GetBookSourceRef(r.Context(), payload.BookSourceID); err == nil {
		resp.Title = ref.Title
		resp.Chapters = ref.ChapterCount
	}
	if job.Status == "done" {
		path := s.exportPath(job.ID, payload.Format)
		if st, err := os.Stat(path); err == nil {
			resp.FileName = s.exportDisplayName(resp.Title, payload.Format, job.ID)
			resp.FileSize = st.Size()
			resp.ServerPath = s.exportRelPath(baseName(path))
			resp.Download = fmt.Sprintf("/api/v1/exports/%d/file", job.ID)
			resp.ElapsedMS = job.FinishedAt.Sub(job.CreatedAt).Milliseconds()
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

// handleExportDownload 把生成好的文件发出去，文件名按书名给，别让用户下到 job_12.epub。
func (s *Server) handleExportDownload(w http.ResponseWriter, r *http.Request) {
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
	if job.UserID != claims.UserID && claims.Role != "admin" {
		writeErr(w, r, http.StatusForbidden, "FORBIDDEN", "无权下载该文件")
		return
	}
	if job.Status != "done" {
		writeErr(w, r, http.StatusConflict, "NOT_READY", "任务还没完成")
		return
	}
	var payload store.ExportPayload
	_ = json.Unmarshal([]byte(job.Payload), &payload)
	path := s.exportPath(job.ID, payload.Format)
	st, err := os.Stat(path)
	if err != nil {
		writeErr(w, r, http.StatusNotFound, "FILE_MISSING", "文件已被清理，请重新导出")
		return
	}
	// 早期版本有「0 章也算成功」的漏洞，会留下只有书名页的空文件。
	// 这类文件不该再让用户下载，直接指回去重新导出。
	if st.Size() < 100 {
		writeErr(w, r, http.StatusGone, "EMPTY_FILE", "这个导出文件是空的（当时源站没返回正文），请换一个源重新导出")
		return
	}
	title := ""
	if ref, err := s.st.GetBookSourceRef(r.Context(), payload.BookSourceID); err == nil {
		title = ref.Title
	}
	name := s.exportDisplayName(title, payload.Format, job.ID)
	w.Header().Set("Content-Type", contentTypeOf(payload.Format))
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"; filename*=UTF-8''%s`,
		asciiFallback(name), urlEscape(name)))
	http.ServeFile(w, r, path)
}

func (s *Server) exportDir() string {
	dir := filepath.Join(filepath.Dir(s.cfg.DBPath), "exports")
	_ = os.MkdirAll(dir, 0o755)
	return dir
}

func (s *Server) exportPath(jobID int64, format string) string {
	return filepath.Join(s.exportDir(), fmt.Sprintf("job_%d.%s", jobID, format))
}

// exportDisplayName 是给人看的文件名：书名 + 扩展名。
// 落盘名仍然是 job_<id>（不会重名、删除任务时也好定位），只有展示和下载用这个。
func (s *Server) exportDisplayName(title, format string, jobID int64) string {
	base := export.SafeName(strings.TrimSpace(title))
	if base == "" || base == "未命名" {
		return fmt.Sprintf("job_%d.%s", jobID, format)
	}
	return base + "." + format
}

// exportRelPath 把出口位置折成相对启动目录的样子（如 data/exports/诡秘之主.epub）。
// 不返回绝对路径，但自建用户要能顺着它去文件夹里找到原件。
func (s *Server) exportRelPath(name string) string {
	abs := filepath.Join(s.exportDir(), name)
	if rel, err := filepath.Rel(".", abs); err == nil && !strings.HasPrefix(rel, "..") {
		return filepath.ToSlash(rel)
	}
	return name
}

// runExport 是任务主体：并发抓章 → 拼文件 → 原子落盘。
func (s *Server) runExport(jobID, userID int64, ref store.BookSourceRef, format string) {
	exportSlots <- struct{}{}
	defer func() { <-exportSlots }()

	ctx := context.Background()
	start := time.Now()
	_ = s.st.UpdateJob(ctx, jobID, "running", 1, "", "")

	fail := func(code, msg string) {
		slog.Warn("导出失败", "job", jobID, "code", code, "msg", msg)
		_ = s.st.UpdateJob(ctx, jobID, "failed", 0, code, msg)
	}

	chapters, err := s.st.ListChapters(ctx, ref.BookSourceID)
	if err != nil || len(chapters) == 0 {
		fail("NO_TOC", "这本书还没有目录，请先打开一次阅读页")
		return
	}
	if len(chapters) > exportMaxChapters {
		chapters = chapters[:exportMaxChapters]
	}

	sourceName, _, config, err := s.st.GetSourceConfig(ctx, ref.SourceID)
	if err != nil {
		fail("BAD_SOURCE", "读取书源配置失败，可能该源已被删除")
		return
	}
	src, perr := legado.ParseEntry(json.RawMessage(config))
	if perr != nil {
		fail("BAD_SOURCE", "书源配置无法解析："+perr.Error())
		return
	}
	engine := s.engine()

	bodies := make([]string, len(chapters))
	cached := make([]bool, len(chapters))
	failed := 0
	var mu sync.Mutex
	var done int

	// 带缓冲：即使所有 worker 都因为异常退出，主 goroutine 也不会永远卡在发送上。
	// 章节总数上限一万，缓冲这些下标的内存开销可以忽略。
	idxCh := make(chan int, len(chapters))
	var wg sync.WaitGroup
	for w := 0; w < exportWorkers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			// 兜底：worker 循环本身出问题时只让这个 worker 退出；缓冲通道保证
			// 生产者仍能走完，最后按实际抓到的章节收尾或失败。
			defer func() {
				if r := recover(); r != nil {
					slog.Error("导出 worker panic", "job", jobID,
						"panic", r, "stack", string(debug.Stack()))
				}
			}()
			for i := range idxCh {
				// 每章单独 recover：一章的规则/引擎 panic 不能带走整个 worker，
				// 否则六章连续 panic 就能让任务永久停在 running。
				func() {
					defer func() {
						if r := recover(); r != nil {
							slog.Error("导出章节 panic", "job", jobID, "chapter", i,
								"panic", r, "stack", string(debug.Stack()))
							mu.Lock()
							failed++
							done++
							mu.Unlock()
						}
					}()
					ch := chapters[i]
					if body, hit, err := s.st.GetChapterContent(ctx, ref.BookSourceID, ch.Idx); err == nil && hit {
						mu.Lock()
						bodies[i], cached[i], done = body, true, done+1
						mu.Unlock()
						return
					}
					cctx, cancel := context.WithTimeout(ctx, exportChapterTTL)
					body, err := engine.Content(cctx, &src, ch.URL)
					cancel()
					body = cleanContent(body)
					if err != nil || body == "" {
						mu.Lock()
						failed++
						done++
						mu.Unlock()
						return
					}
					_ = s.st.SaveChapterContent(ctx, ref.BookSourceID, ch.Idx, body)
					mu.Lock()
					bodies[i], done = body, done+1
					mu.Unlock()
				}()
			}
		}()
	}

	// 进度写库不要太勤：每 2% 或每秒一次足够，避免把 SQLite 写满。
	// 退出条件不能只看 done>=n：worker 全灭时 done 可能到不了 n；
	// 没有这条 stop 通道，这个 goroutine 会每 900ms 醒一次直到进程重启。
	tickerStop := make(chan struct{})
	defer close(tickerStop)
	go func() {
		last := -1
		tick := time.NewTicker(900 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-tickerStop:
				return
			case <-tick.C:
				mu.Lock()
				d, n := done, len(chapters)
				mu.Unlock()
				if d >= n {
					return
				}
				p := 5 + d*90/n
				if p != last {
					last = p
					_ = s.st.UpdateJob(ctx, jobID, "running", p, "", "")
				}
			}
		}
	}()

	for i := range chapters {
		idxCh <- i
	}
	close(idxCh)
	wg.Wait()

	// 正常路径每章只会让 done 加一次。done 少说明有 worker 在章节外异常退出，
	// 这时不能拿剩下的正文拼一个「成功」文件，直接失败让用户重试。
	if done < len(chapters) {
		fail("WORKER_LOST", "导出线程异常退出，请重试")
		return
	}

	if done == 0 {
		fail("EMPTY", "一章都没抓下来，源站可能整站不可用")
		return
	}

	// 主源缺的章，去同一本书的其他源按标题补齐（只补进产物，不写主源缓存）
	stitched := stitchResult{}
	if failed > 0 {
		_ = s.st.UpdateJob(ctx, jobID, "running", 96, "", "")
		stitched = s.stitchInto(ctx, ref, chapters, bodies)
	}

	book := export.Book{Title: ref.Title, Author: ref.Author, Intro: ref.Intro, Source: sourceName}
	out := make([]export.Chapter, 0, len(chapters))
	for i, ch := range chapters {
		if bodies[i] == "" {
			continue // 缺章不写空标题，阅读器会以为这章本来就是空的
		}
		out = append(out, export.Chapter{Index: ch.Idx, Title: ch.Title, Content: bodies[i]})
	}

	// 抓取「成功」但正文全空的典型场景：源站改版、规则失配、目录只解析到 1 章。
	// 这类结果绝不能标 done——用户点下载会拿到一个只有书名页的空 txt，以为导出成功了。
	if len(out) == 0 {
		fail("EMPTY_CONTENT", "抓到的章节正文全是空的，源站可能改版或规则失配，换一个源再导出")
		return
	}

	tmp := s.exportPath(jobID, format) + ".part"
	f, err := os.Create(tmp)
	if err != nil {
		fail("WRITE_FAILED", "创建文件失败："+err.Error())
		return
	}
	switch format {
	case "epub":
		err = export.EPUB(f, book, out)
	default:
		_, err = f.Write(export.TXT(book, out))
	}
	cerr := f.Close()
	if err != nil || cerr != nil {
		_ = os.Remove(tmp)
		fail("WRITE_FAILED", "写文件失败："+firstNonEmpty(errText(err), errText(cerr)))
		return
	}
	if err := os.Rename(tmp, s.exportPath(jobID, format)); err != nil {
		_ = os.Remove(tmp)
		fail("WRITE_FAILED", "落盘失败："+err.Error())
		return
	}

	_ = s.st.UpdateJobResult(ctx, jobID, fmt.Sprintf(`{"chapters":%d,"failed":%d,"written":%d,"stitched":%d,"remaining":%d,"sources":%s,"failedTitles":%s}`,
		len(chapters), failed, len(out), stitched.Filled, stitched.Remaining, jsonList(stitched.Sources), jsonList(missingTitles(chapters, bodies, 20))))
	_ = s.st.UpdateJob(ctx, jobID, "done", 100, "", "")
	slog.Info("导出完成", "job", jobID, "format", format, "chapters", len(out),
		"failed", failed, "stitched", stitched.Filled, "ms", time.Since(start).Milliseconds())
}

// missingTitles 给出还没抓到正文的章节标题，最多 limit 条：前端要能告诉用户
// 「哪几章缺了」，光给个数字等于什么都没说。
func missingTitles(chapters []store.ChapterRow, bodies []string, limit int) []string {
	out := make([]string, 0, limit)
	for i := range chapters {
		if bodies[i] != "" {
			continue
		}
		if len(out) >= limit {
			break
		}
		out = append(out, chapters[i].Title)
	}
	return out
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// jsonList 把字符串切片编成 JSON 数组字面量，空切片给 []，避免拼出 null。
func jsonList(items []string) string {
	if len(items) == 0 {
		return "[]"
	}
	b, err := json.Marshal(items)
	if err != nil {
		return "[]"
	}
	return string(b)
}

func contentTypeOf(format string) string {
	if format == "epub" {
		return "application/epub+zip"
	}
	return "text/plain; charset=utf-8"
}

// asciiFallback 给老浏览器一个纯 ASCII 文件名，中文名走 RFC 5987 的 filename*。
func asciiFallback(name string) string {
	var b strings.Builder
	for _, r := range name {
		if r < 128 {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	s := b.String()
	if strings.Trim(s, "_.") == "" {
		s = "book.txt"
	}
	return s
}

func urlEscape(s string) string {
	var b strings.Builder
	for _, c := range []byte(s) {
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			c == '-' || c == '_' || c == '.' || c == '~' {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}
