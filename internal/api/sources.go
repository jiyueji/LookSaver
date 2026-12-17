package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jiyueji/LookSaver/internal/config"
	"github.com/jiyueji/LookSaver/internal/probe"
	"github.com/jiyueji/LookSaver/internal/source/legado"
	"github.com/jiyueji/LookSaver/internal/store"
)

const (
	maxImportBytes = 64 << 20 // 单次导入上限 64MB，社区合集约 20MB
	maxFetchBytes  = 96 << 20 // 远程拉取上限
	importTimeout  = 90 * time.Second
)

// ruleMeta 存进 sources.rule_meta，列表页不用再解一遍原始 JSON。
type ruleMeta struct {
	Tier      string   `json:"tier"`
	RuleCount int      `json:"ruleCount"`
	JSRules   []string `json:"jsRules,omitempty"`
	Missing   []string `json:"missing,omitempty"`
	Warnings  []string `json:"warnings,omitempty"`
}

type importRequest struct {
	URL  string `json:"url"`
	Data string `json:"data"`
}

type importResponse struct {
	Received  int               `json:"received"`
	Inserted  int               `json:"inserted"`
	Updated   int               `json:"updated"`
	Skipped   int               `json:"skipped"`
	Invalid   []legado.BadEntry `json:"invalid"`
	Truncated bool              `json:"truncated"`
	ElapsedMS int64             `json:"elapsedMs"`
	Stats     store.SourceStats `json:"stats"`
}

// handleSourceImport 支持三种入口：上传文件、贴远程 URL、直接贴 JSON 文本。
func (s *Server) handleSourceImport(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	data, err := s.readImportPayload(w, r)
	if err != nil {
		var apiErr *inputError
		if errors.As(err, &apiErr) {
			writeErr(w, r, apiErr.status, apiErr.code, apiErr.message)
			return
		}
		writeErr(w, r, http.StatusBadRequest, "IMPORT_FAILED", err.Error())
		return
	}

	srcs, bad, err := legado.DecodeAllTolerant(data)
	if err != nil {
		writeErr(w, r, http.StatusBadRequest, "BAD_JSON", err.Error())
		return
	}
	if len(srcs) == 0 {
		writeErr(w, r, http.StatusBadRequest, "EMPTY", "没有解析出任何有效书源")
		return
	}

	inputs := make([]store.SourceInput, 0, len(srcs))
	for _, src := range srcs {
		a := src.Analyze()
		meta, _ := json.Marshal(ruleMeta{
			Tier: a.Tier, RuleCount: a.RuleCount,
			JSRules: a.JSRules, Missing: a.Missing, Warnings: src.Warnings,
		})
		inputs = append(inputs, store.SourceInput{
			Name: src.Name, URL: src.URL, Group: src.Group,
			Tier: a.Tier, Meta: string(meta), Config: string(src.Raw),
			Enabled: src.Enabled, Weight: src.Weight,
		})
	}

	res, err := s.st.UpsertSources(r.Context(), inputs)
	if err != nil {
		slog.Error("导入书源写入失败", "err", err, "count", len(inputs))
		writeErr(w, r, http.StatusInternalServerError, "DB_ERROR", "写入书源失败")
		return
	}
	stats, _ := s.st.SourceStats(r.Context())

	truncated := false
	if len(bad) > 20 {
		bad = bad[:20]
		truncated = true
	}
	writeJSON(w, http.StatusOK, importResponse{
		Received: len(srcs) + len(bad), Inserted: res.Inserted, Updated: res.Updated,
		Skipped: res.Skipped, Invalid: bad, Truncated: truncated,
		ElapsedMS: time.Since(start).Milliseconds(), Stats: stats,
	})
}

type inputError struct {
	status  int
	code    string
	message string
}

func (e *inputError) Error() string { return e.message }

func (s *Server) readImportPayload(w http.ResponseWriter, r *http.Request) ([]byte, error) {
	ct := r.Header.Get("Content-Type")

	if strings.HasPrefix(ct, "multipart/form-data") {
		r.Body = http.MaxBytesReader(w, r.Body, maxImportBytes)
		if err := r.ParseMultipartForm(16 << 20); err != nil {
			return nil, &inputError{http.StatusBadRequest, "FILE_TOO_LARGE", "文件过大或表单解析失败（上限 64MB）"}
		}
		file, _, err := r.FormFile("file")
		if err != nil {
			return nil, &inputError{http.StatusBadRequest, "NO_FILE", "表单里没有 file 字段"}
		}
		defer file.Close()
		return io.ReadAll(io.LimitReader(file, maxImportBytes))
	}

	var in importRequest
	if err := decodeJSON(r, &in); err != nil {
		return nil, &inputError{http.StatusBadRequest, "BAD_REQUEST", "请求体需要 {\"url\": ...} 或 {\"data\": ...}"}
	}
	if strings.TrimSpace(in.Data) != "" {
		return []byte(in.Data), nil
	}
	if strings.TrimSpace(in.URL) != "" {
		return s.fetchRemoteSource(in.URL)
	}
	return nil, &inputError{http.StatusBadRequest, "NO_INPUT", "请提供文件、url 或 data"}
}

// fetchRemoteSource 拉取远程书源。只允许 http/https，并限制体积与耗时。
// 走 s.netGuard 的 Transport：URL 里的域名可能解析到内网，也可能 302 跳到内网，
// 所以拦截放在拨号那一刻，而不是解析 URL 的时候。
func (s *Server) fetchRemoteSource(raw string) ([]byte, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, &inputError{http.StatusBadRequest, "BAD_URL", "只支持 http/https 地址"}
	}

	ctx, cancel := context.WithTimeout(context.Background(), importTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, &inputError{http.StatusBadRequest, "BAD_URL", "地址无法访问"}
	}
	req.Header.Set("User-Agent", "LookSaver/0.1 (+https://github.com/jiyueji/LookSaver)")
	req.Header.Set("Accept", "application/json,*/*")

	client := &http.Client{
		Timeout:   importTimeout,
		Transport: s.netGuard.Transport(false, 4),
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return http.ErrUseLastResponse
			}
			return nil
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, &inputError{http.StatusBadGateway, "FETCH_FAILED", "拉取失败：" + err.Error()}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, &inputError{http.StatusBadGateway, "FETCH_STATUS", fmt.Sprintf("远端返回 %d", resp.StatusCode)}
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxFetchBytes))
	if err != nil {
		return nil, &inputError{http.StatusBadGateway, "FETCH_FAILED", "读取响应失败"}
	}
	if len(body) == 0 {
		return nil, &inputError{http.StatusBadGateway, "EMPTY_REMOTE", "远端返回空内容"}
	}
	return body, nil
}

func (s *Server) handleSourceList(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	page, _ := strconv.Atoi(q.Get("page"))
	size, _ := strconv.Atoi(q.Get("size"))

	rows, total, err := s.st.ListSources(r.Context(), store.SourceFilter{
		Query: q.Get("q"), Tier: q.Get("tier"),
		OnlyEnabled: q.Get("enabled") == "1",
		Page:        page, Size: size,
	})
	if err != nil {
		writeErr(w, r, http.StatusInternalServerError, "DB_ERROR", "读取书源失败")
		return
	}
	if page < 1 {
		page = 1
	}
	if size < 1 || size > 200 {
		size = 50
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items": rows, "total": total, "page": page, "size": size,
	})
}

func (s *Server) handleSourceStats(w http.ResponseWriter, r *http.Request) {
	stats, err := s.st.SourceStats(r.Context())
	if err != nil {
		writeErr(w, r, http.StatusInternalServerError, "DB_ERROR", "统计失败")
		return
	}
	writeJSON(w, http.StatusOK, stats)
}

func (s *Server) handleSourceUpdate(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeErr(w, r, http.StatusBadRequest, "BAD_ID", "书源 id 非法")
		return
	}
	var in struct {
		Enabled *bool `json:"enabled"`
	}
	if err := decodeJSON(r, &in); err != nil || in.Enabled == nil {
		writeErr(w, r, http.StatusBadRequest, "BAD_REQUEST", "需要 {\"enabled\": true|false}")
		return
	}
	if err := s.st.SetSourceEnabled(r.Context(), id, *in.Enabled); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeErr(w, r, http.StatusNotFound, "NOT_FOUND", "书源不存在")
			return
		}
		writeErr(w, r, http.StatusInternalServerError, "DB_ERROR", "更新失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "enabled": *in.Enabled})
}

func (s *Server) handleSourceDelete(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeErr(w, r, http.StatusBadRequest, "BAD_ID", "书源 id 非法")
		return
	}
	if err := s.st.DeleteSource(r.Context(), id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeErr(w, r, http.StatusNotFound, "NOT_FOUND", "书源不存在")
			return
		}
		writeErr(w, r, http.StatusInternalServerError, "DB_ERROR", "删除失败")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type probeResponse struct {
	Probed    int               `json:"probed"`
	Remaining int               `json:"remaining"`
	ElapsedMS int64             `json:"elapsedMs"`
	Stats     store.SourceStats `json:"stats"`
}

// handleSourceProbe 同步探测一批站点的可达性。
// 4000 条全探要几分钟，所以每次限量，前端拿到 remaining 再点下一次。
func (s *Server) handleSourceProbe(w http.ResponseWriter, r *http.Request) {
	var in struct {
		IDs   []int64 `json:"ids"`
		Limit int     `json:"limit"`
	}
	_ = decodeJSON(r, &in) // 允许空 body，表示探测全部启用源
	if in.Limit <= 0 || in.Limit > 500 {
		in.Limit = 200
	}

	targets, err := s.st.ProbeTargets(r.Context(), in.IDs)
	if err != nil {
		writeErr(w, r, http.StatusInternalServerError, "DB_ERROR", "读取待探测书源失败")
		return
	}
	remaining := 0
	if len(targets) > in.Limit {
		remaining = len(targets) - in.Limit
		targets = targets[:in.Limit]
	}

	start := time.Now()
	pt := make([]probe.Target, 0, len(targets))
	for _, t := range targets {
		pt = append(pt, probe.Target{ID: t.ID, URL: t.URL})
	}
	results := probe.RunWithProxy(r.Context(), pt, 12, probe.DefaultTimeout, s.netGuard, config.ProxyNow())

	updates := make([]store.ProbeUpdate, 0, len(results))
	for _, res := range results {
		updates = append(updates, store.ProbeUpdate{
			ID: res.ID, Status: res.Status, LatencyMS: res.LatencyMS, Score: res.Score,
		})
	}
	if err := s.st.SaveProbes(r.Context(), updates); err != nil {
		writeErr(w, r, http.StatusInternalServerError, "DB_ERROR", "保存探测结果失败")
		return
	}

	stats, _ := s.st.SourceStats(r.Context())
	writeJSON(w, http.StatusOK, probeResponse{
		Probed: len(results), Remaining: remaining,
		ElapsedMS: time.Since(start).Milliseconds(), Stats: stats,
	})
}
