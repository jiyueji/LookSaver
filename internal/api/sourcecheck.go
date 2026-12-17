package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jiyueji/LookSaver/internal/source/legado"
	"github.com/jiyueji/LookSaver/internal/store"
)

// 规则体检的并发参数：这是管理员主动触发的操作，可以比线上搜索更激进一点。
const (
	checkWorkers    = 8
	checkPerSource  = 8 * time.Second
	checkDefaultQ   = "诡秘之主"
	checkDefaultLim = 8
	checkMaxLim     = 20
)

type ruleCheckReq struct {
	Keyword string  `json:"keyword"`
	IDs     []int64 `json:"ids"`
	Limit   int     `json:"limit"`
}

type ruleCheckItem struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	State string `json:"state"` // ok | empty | fail
	Hits  int    `json:"hits"`
	Error string `json:"error,omitempty"`
	MS    int64  `json:"ms"`
	Stage string `json:"stage,omitempty"`
}

// handleSourceCheck 用真实关键词跑一批源，把「能不能搜出书」写进库。
// 一次只跑 limit 条（默认 8），返回 remaining 让前端续跑，避免一个请求卡几十秒。
func (s *Server) handleSourceCheck(w http.ResponseWriter, r *http.Request) {
	var req ruleCheckReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil {
		writeErr(w, r, http.StatusBadRequest, "BAD_REQUEST", "请求体不是合法 JSON")
		return
	}
	keyword := strings.TrimSpace(req.Keyword)
	if keyword == "" {
		keyword = checkDefaultQ
	}
	if len([]rune(keyword)) > 60 {
		keyword = string([]rune(keyword)[:60])
	}
	limit := req.Limit
	if limit <= 0 {
		limit = checkDefaultLim
	}
	if limit > checkMaxLim {
		limit = checkMaxLim
	}

	targets, err := s.st.RuleCheckTargets(r.Context(), req.IDs, limit)
	if err != nil {
		writeErr(w, r, http.StatusInternalServerError, "DB_ERROR", "读取待体检书源失败")
		return
	}

	start := time.Now()
	engine := s.engine()
	results := make([]ruleCheckItem, 0, len(targets))
	checks := make([]store.RuleCheck, 0, len(targets))

	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, checkWorkers)

	for _, t := range targets {
		t := t
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			src, perr := legado.ParseEntry(json.RawMessage(t.Config))
			if perr != nil {
				mu.Lock()
				results = append(results, ruleCheckItem{ID: t.ID, Name: t.Name, State: "fail", Error: perr.Error()})
				checks = append(checks, store.RuleCheck{ID: t.ID, Status: "fail", Error: perr.Error(), Keyword: keyword})
				mu.Unlock()
				return
			}

			ctx, cancel := context.WithTimeout(r.Context(), checkPerSource)
			defer cancel()

			begin := time.Now()
			books, serr := engine.Search(ctx, &src, keyword, 1)
			ms := time.Since(begin).Milliseconds()

			item := ruleCheckItem{ID: t.ID, Name: t.Name, MS: ms, Hits: len(books)}
			check := store.RuleCheck{ID: t.ID, Hits: len(books), Keyword: keyword}
			switch {
			case serr != nil:
				item.State, item.Error, item.Stage = "fail", serr.Error(), "request_error"
				check.Status, check.Error = "fail", serr.Error()
			case len(books) == 0:
				item.State, item.Stage = "empty", "empty"
				check.Status = "empty"
			default:
				item.State, item.Stage = "ok", "ok"
				check.Status = "ok"
			}

			mu.Lock()
			results = append(results, item)
			checks = append(checks, check)
			mu.Unlock()
		}()
	}
	wg.Wait()

	if err := s.st.SaveRuleChecks(r.Context(), checks); err != nil {
		writeErr(w, r, http.StatusInternalServerError, "DB_ERROR", "体检结果写库失败")
		return
	}
	remaining, _ := s.st.RuleCheckRemaining(r.Context())
	stats, _ := s.st.SourceStats(r.Context())

	okCount := 0
	for _, it := range results {
		if it.State == "ok" {
			okCount++
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"keyword":   keyword,
		"checked":   len(results),
		"ok":        okCount,
		"remaining": remaining,
		"elapsedMs": time.Since(start).Milliseconds(),
		"items":     results,
		"stats":     stats,
	})
}

// handleSourceDebug 单源调试：返回请求、响应原文预览、解析结果和卡在哪一步。
func (s *Server) handleSourceDebug(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, r, http.StatusBadRequest, "BAD_REQUEST", "书源 ID 不合法")
		return
	}
	keyword := strings.TrimSpace(r.URL.Query().Get("q"))
	if keyword == "" {
		keyword = checkDefaultQ
	}
	if len([]rune(keyword)) > 60 {
		keyword = string([]rune(keyword)[:60])
	}

	_, _, config, err := s.st.GetSourceConfig(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, r, http.StatusNotFound, "NOT_FOUND", "书源不存在")
		return
	}
	if err != nil {
		writeErr(w, r, http.StatusInternalServerError, "DB_ERROR", "读取书源失败")
		return
	}

	src, perr := legado.ParseEntry(json.RawMessage(config))
	if perr != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"stage": "parse_error",
			"error": perr.Error(),
		})
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()

	trace := s.engine().DebugSearch(ctx, &src, keyword)

	// 调试结果顺手回写到体检字段，省得用户在两个按钮之间来回点
	status := "fail"
	switch trace.Stage {
	case "ok":
		status = "ok"
	case "empty":
		status = "empty"
	}
	_ = s.st.SaveRuleChecks(r.Context(), []store.RuleCheck{{
		ID: id, Status: status, Hits: len(trace.Books), Error: trace.Error, Keyword: keyword,
	}})

	writeJSON(w, http.StatusOK, trace)
}
