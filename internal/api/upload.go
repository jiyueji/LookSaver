package api

// 把导出产物直接推到自己的网盘。
//
// 为什么不做「浏览器下载再上传」：用户已经在这台机器上生成了文件，
// 再让他下载一遍、拖进夸克网页，等于把服务端能做的事推回给用户。
//
// 走 jobs 表而不是同步请求：一本 1500 章的书 EPUB 可能几十 MB，
// 分片上传在国内家宽上要几分钟，同步响应一定先被反代掐断。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"

	"github.com/jiyueji/LookSaver/internal/drive"
	"github.com/jiyueji/LookSaver/internal/export"
	"github.com/jiyueji/LookSaver/internal/store"
)

type uploadReq struct {
	DriveID int64  `json:"driveId"`
	Dir     string `json:"dir"`
}

// handleExportUpload 建一个上传任务：校验产物在、网盘账号没失效，然后立刻返回。
func (s *Server) handleExportUpload(w http.ResponseWriter, r *http.Request) {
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
		writeErr(w, r, http.StatusForbidden, "FORBIDDEN", "无权操作该任务")
		return
	}
	if job.Status != "done" {
		writeErr(w, r, http.StatusConflict, "NOT_READY", "导出还没跑完，等它结束再存网盘")
		return
	}
	var payload store.ExportPayload
	_ = json.Unmarshal([]byte(job.Payload), &payload)
	path := s.exportPath(job.ID, payload.Format)
	fi, err := os.Stat(path)
	if err != nil {
		writeErr(w, r, http.StatusNotFound, "FILE_MISSING", "产物文件已被清理，请重新导出")
		return
	}

	var in uploadReq
	if err := decodeJSON(r, &in); err != nil {
		writeErr(w, r, http.StatusBadRequest, "BAD_REQUEST", "请求体格式错误")
		return
	}
	if in.DriveID <= 0 {
		writeErr(w, r, http.StatusBadRequest, "NO_DRIVE", "先选一个网盘账号")
		return
	}
	d, usable, err := s.driveReady(r.Context(), claims.UserID, in.DriveID)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, r, http.StatusBadRequest, "NO_DRIVE", "先绑定一个网盘账号")
		return
	}
	if err != nil {
		writeErr(w, r, http.StatusInternalServerError, "DB_ERROR", "读取网盘账号失败")
		return
	}
	if !usable {
		writeErr(w, r, http.StatusConflict, "COOKIE_EXPIRED", "这个网盘账号的 Cookie 已失效，请重新绑定")
		return
	}

	title := ""
	if ref, err := s.st.GetBookSourceRef(r.Context(), payload.BookSourceID); err == nil {
		title = ref.Title
	}
	// 目录留空就是网盘根目录（主目录）：用户默认想看到文件，而不是我们替他造一层
	// 从没听说过的 LookSaver；要归档就自己写路径。
	in.Dir = cleanDrivePath(in.Dir)
	fileName := exportFileName(title, payload.Format, id)
	jobID, err := s.st.CreateJob(r.Context(), store.JobTypeUpload, claims.UserID, store.UploadPayload{
		ExportJobID: id, DriveID: in.DriveID, Dir: in.Dir,
		Title: title, FileName: fileName,
	})
	if err != nil {
		writeErr(w, r, http.StatusInternalServerError, "DB_ERROR", "创建上传任务失败")
		return
	}

	mime := contentTypeOf(payload.Format)
	s.safeGo("upload", jobID, func() {
		s.runUpload(jobID, claims.UserID, d, in.Dir, path, fileName, mime, fi.Size(), title)
	})

	writeJSON(w, http.StatusAccepted, map[string]any{
		"jobId": jobID, "status": "queued", "fileName": fileName, "fileSize": fi.Size(), "dir": in.Dir,
	})
}

// exportFileName 和下载接口保持同一套命名：用户在网上看到的文件名，
// 跟他在网盘里看到的一致，不必猜哪个才是这本。
func exportFileName(title, format string, jobID int64) string {
	base := export.SafeName(title)
	if strings.TrimSpace(base) == "" {
		base = fmt.Sprintf("book_%d", jobID)
	}
	return base + "." + format
}

// runUpload 是任务主体：拿 cookie → 真传 → 落账。
func (s *Server) runUpload(jobID, userID int64, d store.DriveRow, dir, path, fileName, mime string, size int64, title string) {
	ctx := context.Background()
	_ = s.st.UpdateJob(ctx, jobID, "running", 5, "", "")

	fail := func(code, msg string) {
		slog.Warn("上传失败", "job", jobID, "code", code, "msg", msg)
		_ = s.st.UpdateJob(ctx, jobID, "failed", 0, code, msg)
	}

	cookie, err := drive.Open(s.cfg.Secret, d.CookieEnc)
	if err != nil {
		fail("COOKIE_UNREADABLE", err.Error())
		return
	}
	p, err := drive.New(d.Type, cookie, s.driveOpts())
	if err != nil {
		fail("BAD_DRIVE", err.Error())
		return
	}
	f, err := os.Open(path)
	if err != nil {
		fail("FILE_MISSING", "打不开产物文件："+err.Error())
		return
	}
	defer f.Close()

	// 上传比转存重得多，但仍然走同一账号的 Guard：串行化能避免
	// 「转存和上传同时打同一个 cookie，两边都撞风控」。
	guard := drive.GuardFor(d.ID, 0)
	lastWritten := 0
	var res drive.UploadResult
	err = guard.Do(ctx, func(c context.Context) error {
		var e error
		res, e = p.Upload(c, drive.UploadRequest{
			Name: fileName, Mime: mime, Size: size, Src: f, ToDir: dir,
			Progress: func(percent int) {
				// 每 5% 写一次库：分片回调很密，逐次写会把 SQLite 拖慢
				if percent-lastWritten < 5 && percent < 100 {
					return
				}
				lastWritten = percent
				_ = s.st.UpdateJob(ctx, jobID, "running", 5+percent*9/10, "", "")
			},
		})
		return e
	})
	if err != nil {
		// 与转存同一套判断：单次 401/403 不足以说明 Cookie 失效，先复核账号接口。
		if codeOf(err) == drive.CodeCookieExpired && !s.reallyExpired(ctx, p, d) {
			fail("UPSTREAM_REJECTED", "夸克拒绝了这次上传（"+shortMsg(err.Error())+"），但账号本身仍然可用。过一会儿再点「再上传一次」。")
			return
		}
		fail(codeOf(err), err.Error())
		return
	}

	result := fmt.Sprintf(`{"files":1,"names":%s,"toDir":%s,"driveType":%s,"fileSize":%d,"title":%s,"quick":%t,"fid":%s}`,
		jsonList([]string{res.Name}), jsonStrings(dir), jsonStrings(d.Type), res.Size, jsonStrings(title), res.Quick, jsonStrings(res.FID))
	_ = s.st.UpdateJobResult(ctx, jobID, result)
	_ = s.st.UpdateJob(ctx, jobID, "done", 100, "", "")
	slog.Info("上传完成", "job", jobID, "drive", d.Type, "file", res.Name, "bytes", res.Size, "quick", res.Quick)
}

// handleUploadGet 给上传任务一个查询口，字段和转存对齐，前端不用为类型分叉。
func (s *Server) handleUploadGet(w http.ResponseWriter, r *http.Request) {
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
		writeErr(w, r, http.StatusForbidden, "FORBIDDEN", "无权查看该任务")
		return
	}
	resp := map[string]any{
		"jobId": job.ID, "status": job.Status, "progress": job.Progress,
		"errorCode": job.ErrorCode, "error": job.ErrorMsg,
	}
	if job.Result != "" {
		var stat map[string]any
		if json.Unmarshal([]byte(job.Result), &stat) == nil {
			resp["result"] = stat
		}
	}
	writeJSON(w, http.StatusOK, resp)
}
