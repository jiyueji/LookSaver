package api

// 任务中心：列出当前用户的导出任务、删除记录、清理文件。
// 重试不做专门接口——前端拿原任务的 bookSourceId + format 重新 POST /exports 即可，
// 多一条路由就多一份状态要维护。

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/jiyueji/LookSaver/internal/store"
)

type jobItem struct {
	JobID        int64    `json:"jobId"`
	Type         string   `json:"type"`
	Status       string   `json:"status"`
	Progress     int      `json:"progress"`
	Format       string   `json:"format"`
	BookSourceID int64    `json:"bookSourceId"`
	Title        string   `json:"title"`
	Chapters     int      `json:"chapters"`
	Written      int      `json:"written"`
	Failed       int      `json:"failed"`
	Stitched     int      `json:"stitched"`
	Remaining    int      `json:"remaining"`
	FailedTitles []string `json:"failedTitles,omitempty"`
	// 转存任务用这几个字段
	Files      int      `json:"files,omitempty"`
	Names      []string `json:"names,omitempty"`
	ToDir      string   `json:"toDir,omitempty"`
	DriveType  string   `json:"driveType,omitempty"`
	ShareTitle string   `json:"shareTitle,omitempty"`
	Quick      bool     `json:"quick,omitempty"`
	FileName   string   `json:"fileName,omitempty"`
	FileSize   int64    `json:"fileSize,omitempty"`
	// ServerPath 是文件在服务器上的位置（相对启动目录），因为「下载」是浏览器拉一份，
	// 服务器上的原件还在原地；用户问「下载到哪了」得能回答出来。
	ServerPath string `json:"serverPath,omitempty"`
	Download   string `json:"downloadUrl,omitempty"`
	Error      string `json:"error,omitempty"`
	CreatedAt  int64  `json:"createdAt"`
	FinishedAt int64  `json:"finishedAt,omitempty"`
	ElapsedMS  int64  `json:"elapsedMs,omitempty"`
}

func (s *Server) handleJobsList(w http.ResponseWriter, r *http.Request) {
	claims := ClaimsFrom(r.Context())
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	rows, err := s.st.ListJobs(r.Context(), claims.UserID, limit)
	if err != nil {
		writeErr(w, r, http.StatusInternalServerError, "DB_ERROR", "读取任务列表失败")
		return
	}

	items := make([]jobItem, 0, len(rows))
	// 上传任务可能引用同一条导出任务，导出任务又可能指向同一本书；
	// 一页 100 条任务时按 id 缓存，避免在单连接上把同一条 SQL 打几十遍。
	refCache := make(map[int64]store.BookSourceRef)
	jobCache := make(map[int64]store.JobRow)
	getRef := func(id int64) (store.BookSourceRef, error) {
		if ref, ok := refCache[id]; ok {
			return ref, nil
		}
		ref, err := s.st.GetBookSourceRef(r.Context(), id)
		if err == nil {
			refCache[id] = ref
		}
		return ref, err
	}
	getJob := func(id int64) (store.JobRow, error) {
		if j, ok := jobCache[id]; ok {
			return j, nil
		}
		j, err := s.st.GetJob(r.Context(), id)
		if err == nil {
			jobCache[id] = j
		}
		return j, err
	}
	for _, j := range rows {
		var payload store.ExportPayload
		_ = json.Unmarshal([]byte(j.Payload), &payload)
		it := jobItem{
			JobID: j.ID, Type: j.Type, Status: j.Status, Progress: j.Progress,
			Format: payload.Format, BookSourceID: payload.BookSourceID,
			Error: j.ErrorMsg, CreatedAt: j.CreatedAt.Unix(),
		}
		if !j.FinishedAt.IsZero() {
			it.FinishedAt = j.FinishedAt.Unix()
			it.ElapsedMS = j.FinishedAt.Sub(j.CreatedAt).Milliseconds()
		}
		if j.Result != "" {
			var stat struct {
				Chapters     int      `json:"chapters"`
				Written      int      `json:"written"`
				Failed       int      `json:"failed"`
				Stitched     int      `json:"stitched"`
				Remaining    int      `json:"remaining"`
				Sources      []string `json:"sources"`
				FailedTitles []string `json:"failedTitles"`
				Files        int      `json:"files"`
				Names        []string `json:"names"`
				ToDir        string   `json:"toDir"`
				DriveType    string   `json:"driveType"`
				ShareTitle   string   `json:"shareTitle"`
				Title        string   `json:"title"`
				Quick        bool     `json:"quick"`
				FileSize     int64    `json:"fileSize"`
			}
			if json.Unmarshal([]byte(j.Result), &stat) == nil {
				it.Chapters, it.Written, it.Failed = stat.Chapters, stat.Written, stat.Failed
				it.Stitched, it.Remaining = stat.Stitched, stat.Remaining
				it.FailedTitles = stat.FailedTitles
				it.Files, it.Names = stat.Files, stat.Names
				it.ToDir, it.DriveType, it.ShareTitle = stat.ToDir, stat.DriveType, stat.ShareTitle
				it.Quick = stat.Quick
				if stat.FileSize > 0 {
					it.FileSize = stat.FileSize
				}
				if stat.Title != "" {
					it.Title = stat.Title
				}
			}
		}
		if j.Type == store.JobTypeUpload {
			// 上传任务的标题和文件名只能靠建任务时带上：失败时网盘里什么都没写，
			// 结果串里自然没有 names，任务行就会变成一条没名字的记录。
			var up store.UploadPayload
			_ = json.Unmarshal([]byte(j.Payload), &up)
			it.Title = up.Title
			it.FileName = up.FileName
			if len(it.Names) > 0 {
				it.FileName = it.Names[0]
			}
			if it.Title == "" && up.ExportJobID > 0 {
				// 老任务的 payload 里没记书名（这几个字段是后加的），顺手反查一次导出任务：
				// 导出结果串里没有 title，得从它的 payload 拿 bookSourceId 再查书。
				if exp, err := getJob(up.ExportJobID); err == nil {
					var ep store.ExportPayload
					if json.Unmarshal([]byte(exp.Payload), &ep) == nil && ep.BookSourceID > 0 {
						if ref, e := getRef(ep.BookSourceID); e == nil {
							it.Title = ref.Title
							it.BookSourceID = ep.BookSourceID
						}
					}
				}
			}
			items = append(items, it)
			continue
		}
		if j.Type == store.JobTypeTransfer {
			it.Title = it.ShareTitle
			// 分享标题经常是空的（夸克对「文件夹分享」不返回 title），
			// 那就用转进去的第一条名字当标题——总比让任务行显示「分享已失效」强。
			if it.Title == "" && len(it.Names) > 0 {
				it.Title = it.Names[0]
			}
			items = append(items, it)
			continue
		}
		if j.Type == store.JobTypeMedia {
			// 影音下载：payload 里已经有作品名和集名，结果串里补文件大小
			var dl mediaDownloadPayload
			_ = json.Unmarshal([]byte(j.Payload), &dl)
			it.Title = displayTitle(dl)
			var result struct {
				Ext      string   `json:"ext"`
				FileName string   `json:"fileName"`
				Size     int64    `json:"size"`
				Total    int      `json:"total"`
				Missing  []string `json:"missing"`
			}
			_ = json.Unmarshal([]byte(j.Result), &result)
			if j.Status == "done" {
				it.FileName = result.FileName
				it.FileSize = result.Size
				// 打包时缺的那几集：任务照旧是「已完成」，但要把缺口说出来，
				// 否则用户以为整季齐了，看到最后一集缺失才发现。
				it.FailedTitles = result.Missing
				it.Failed = len(result.Missing)
				it.Remaining = len(result.Missing)
				it.Chapters = result.Total
				if path := s.mediaDownloadPath(j.ID, result.Ext); path != "" {
					if st, err := os.Stat(path); err == nil {
						it.FileSize = st.Size()
						it.ServerPath = s.mediaRelPath(baseName(path))
					}
				}
				// 任务列表里的下载地址也给签名：<a href> 带不了 Authorization，
				// 不签名点「下载到本机」就是 403。
				sig, exp := s.media.SignPath(fmt.Sprintf("dl|%d", j.ID), 6*time.Hour)
				it.Download = fmt.Sprintf("/api/v1/media/download/%d/file?exp=%d&sig=%s",
					j.ID, exp, sig)
			}
			items = append(items, it)
			continue
		}
		if ref, err := getRef(payload.BookSourceID); err == nil {
			it.Title = ref.Title
			if it.Chapters == 0 {
				it.Chapters = ref.ChapterCount
			}
		}
		// 导出件的展示名跟下载接口保持一致：按书名给，别让人在列表里看到 job_22.epub
		if j.Status == "done" {
			path := s.exportPath(j.ID, payload.Format)
			if st, err := os.Stat(path); err == nil {
				it.FileName = s.exportDisplayName(it.Title, payload.Format, j.ID)
				it.FileSize = st.Size()
				it.ServerPath = s.exportRelPath(baseName(path))
				it.Download = "/api/v1/exports/" + strconv.FormatInt(j.ID, 10) + "/file"
			}
		}
		items = append(items, it)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
}

func (s *Server) handleJobDelete(w http.ResponseWriter, r *http.Request) {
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
		writeErr(w, r, http.StatusForbidden, "FORBIDDEN", "无权删除该任务")
		return
	}
	if job.Status == "running" || job.Status == "queued" {
		writeErr(w, r, http.StatusConflict, "RUNNING", "任务还在跑，等它结束再删")
		return
	}
	var payload store.ExportPayload
	_ = json.Unmarshal([]byte(job.Payload), &payload)
	if payload.Format != "" {
		_ = os.Remove(s.exportPath(id, payload.Format))
	}
	if err := s.st.DeleteJob(r.Context(), id); err != nil {
		writeErr(w, r, http.StatusInternalServerError, "DB_ERROR", "删除任务失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleJobRetry 用原任务的 payload 重新建一条同类型任务。
//
// 为什么不让前端拼参数：三类任务的 payload 形状完全不同（导出是 bookSourceId+format、
// 转存是分享链接+目录+fid 列表、上传是导出任务号+账号+目录）。前端要把这些内部结构抄一遍
// 才能重试，任务中心只需要传一个 jobId 就够。
func (s *Server) handleJobRetry(w http.ResponseWriter, r *http.Request) {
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
		writeErr(w, r, http.StatusForbidden, "FORBIDDEN", "无权重试该任务")
		return
	}

	switch job.Type {
	case store.JobTypeExport:
		// 重试也是新跑一次导出，得占当天的额度，不然失败重试就成了绕过上限的后门
		if !s.checkQuota(w, r, claims.UserID, store.JobTypeExport, s.cfg.DailyExportLimit, "导出") {
			return
		}
		var p store.ExportPayload
		if json.Unmarshal([]byte(job.Payload), &p) != nil || p.BookSourceID <= 0 ||
			(p.Format != "txt" && p.Format != "epub") {
			writeErr(w, r, http.StatusBadRequest, "BAD_PAYLOAD", "这条任务的书籍信息不完整，没法重试")
			return
		}
		ref, err := s.st.GetBookSourceRef(r.Context(), p.BookSourceID)
		if errors.Is(err, store.ErrNotFound) {
			writeErr(w, r, http.StatusConflict, "BOOK_GONE", "这本书的来源记录已经不在了，去「找书」页重新下一单")
			return
		}
		if err != nil {
			writeErr(w, r, http.StatusInternalServerError, "DB_ERROR", "读取书籍记录失败")
			return
		}
		jobID, ok := s.createJobLimited(w, r, claims.UserID, store.JobTypeExport, s.cfg.DailyExportLimit, "导出", p)
		if !ok {
			return
		}
		s.safeGo("export", jobID, func() { s.runExport(jobID, claims.UserID, ref, p.Format) })
		writeJSON(w, http.StatusAccepted, map[string]any{"jobId": jobID, "status": "queued"})

	case store.JobTypeTransfer:
		if !s.checkQuota(w, r, claims.UserID, store.JobTypeTransfer, s.cfg.DailyTransferLimit, "转存") {
			return
		}
		var in TransferPayload
		if json.Unmarshal([]byte(job.Payload), &in) != nil || strings.TrimSpace(in.ShareURL) == "" {
			writeErr(w, r, http.StatusBadRequest, "BAD_PAYLOAD", "这条任务没有记下分享链接，去「分享库」里重新转一次")
			return
		}
		jobID, ok := s.createJobLimited(w, r, claims.UserID, store.JobTypeTransfer, s.cfg.DailyTransferLimit, "转存", in)
		if !ok {
			return
		}
		s.safeGo("transfer", jobID, func() { s.runTransfer(jobID, claims.UserID, in) })
		writeJSON(w, http.StatusAccepted, map[string]any{"jobId": jobID, "status": "queued"})

	case store.JobTypeUpload:
		var up store.UploadPayload
		if json.Unmarshal([]byte(job.Payload), &up) != nil || up.ExportJobID <= 0 || up.DriveID <= 0 {
			writeErr(w, r, http.StatusBadRequest, "BAD_PAYLOAD", "这条上传任务没记下是哪个导出件、哪个账号，去导出任务那一行点「存网盘」")
			return
		}
		exp, err := s.st.GetJob(r.Context(), up.ExportJobID)
		if errors.Is(err, store.ErrNotFound) || (err == nil && exp.Status != "done") {
			writeErr(w, r, http.StatusConflict, "EXPORT_GONE", "原导出任务已经不在了或还没跑完，去导出任务那一行点「存网盘」")
			return
		}
		if err != nil {
			writeErr(w, r, http.StatusInternalServerError, "DB_ERROR", "读取导出任务失败")
			return
		}
		var ep store.ExportPayload
		_ = json.Unmarshal([]byte(exp.Payload), &ep)
		path := s.exportPath(exp.ID, ep.Format)
		fi, err := os.Stat(path)
		if err != nil {
			writeErr(w, r, http.StatusNotFound, "FILE_MISSING", "产物文件已被清理，先在导出任务上点「再导一次」")
			return
		}
		d, usable, err := s.driveReady(r.Context(), claims.UserID, up.DriveID)
		if err != nil {
			writeErr(w, r, http.StatusBadRequest, "NO_DRIVE", "这个网盘账号已经不在了，重新选一个")
			return
		}
		// 这里是「重试」最常见的一道坎：Cookie 真的失效了，再重两遍也只会再失败两遍。
		// 但 status 可能是上一次失败误标下来的，所以不是直接拒，而是先复核一次。
		if !usable {
			writeErr(w, r, http.StatusConflict, "COOKIE_EXPIRED", "这个网盘账号的 Cookie 已失效，先去「网盘」页重新绑定")
			return
		}
		title := up.Title
		if title == "" {
			if ref, e := s.st.GetBookSourceRef(r.Context(), ep.BookSourceID); e == nil {
				title = ref.Title
			}
		}
		fileName := up.FileName
		if fileName == "" {
			fileName = exportFileName(title, ep.Format, exp.ID)
		}
		jobID, err := s.st.CreateJob(r.Context(), store.JobTypeUpload, claims.UserID, store.UploadPayload{
			ExportJobID: exp.ID, DriveID: up.DriveID, Dir: up.Dir, Title: title, FileName: fileName,
		})
		if err != nil {
			writeErr(w, r, http.StatusInternalServerError, "DB_ERROR", "创建上传任务失败")
			return
		}
		s.safeGo("upload", jobID, func() {
			s.runUpload(jobID, claims.UserID, d, up.Dir, path, fileName, contentTypeOf(ep.Format), fi.Size(), title)
		})
		writeJSON(w, http.StatusAccepted, map[string]any{"jobId": jobID, "status": "queued"})

	case store.JobTypeMedia:
		// 重试就是重下一集：源站偶尔抽风，让用户自己再点一次比留着失败记录好
		if !s.checkQuota(w, r, claims.UserID, store.JobTypeMedia, s.cfg.DailyMediaLimit, "下载") {
			return
		}
		var dl mediaDownloadPayload
		if json.Unmarshal([]byte(job.Payload), &dl) != nil || (dl.Item == "" && dl.LibraryID == 0) {
			writeErr(w, r, http.StatusBadRequest, "BAD_PAYLOAD", "这条任务没记下是哪一集，去详情页重新点下载")
			return
		}
		if dl.LibraryID == 0 {
			// 搜索页直接下的（老任务）：作品还得在缓存里才拿得到地址
			ref, err := s.media.EpisodeRef(dl.Item, dl.Edition, dl.Episode)
			if err != nil {
				writeErr(w, r, http.StatusNotFound, "MEDIA_NOT_FOUND", err.Error())
				return
			}
			// 打包任务的集数列表在 payload 里，重试要一起带着，别退化成只下一集
			dl.Title, dl.EpTitle = ref.ItemTitle, ref.EpTitle
			dl.Provider, dl.Quality = ref.Provider, ref.Quality
		}
		jobID, ok := s.createJobLimited(w, r, claims.UserID, store.JobTypeMedia, s.cfg.DailyMediaLimit, "下载", dl)
		if !ok {
			return
		}
		s.safeGo("mediadl", jobID, func() { s.runMediaDownload(jobID, claims.UserID, dl) })
		writeJSON(w, http.StatusAccepted, map[string]any{
			"jobId": jobID, "status": "queued", "pack": dl.Pack,
		})

	default:
		writeErr(w, r, http.StatusBadRequest, "NOT_RETRYABLE", "这种任务不支持重试")
	}
}

// baseName 只取路径最后一段，避免把服务器目录结构回给前端。
func baseName(p string) string {
	if i := strings.LastIndexAny(p, `/\`); i >= 0 {
		return p[i+1:]
	}
	return p
}
