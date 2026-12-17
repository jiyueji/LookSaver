package api

// 影库刮削接口：填 key、看候选、按候选写回条目、批量补齐待刮削的片子。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"

	"github.com/jiyueji/LookSaver/internal/scrape"
	"github.com/jiyueji/LookSaver/internal/store"
)

// GET /api/v1/scrape/config
func (s *Server) handleScrapeConfig(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.scrape.LoadConfig()
	if err != nil {
		writeErr(w, r, http.StatusInternalServerError, "SCRAPE_CONFIG", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"enabled": cfg.Enabled,
		// key 只回「有没有」和末四位，不把整串还给浏览器
		"hasKey":  strings.TrimSpace(cfg.TMDBKey) != "",
		"keyTail": tail(cfg.TMDBKey, 4),
		"lang":    cfg.Lang,
		"base":    cfg.Base,
		// 发现页走豆瓣（不用 key），刮削才需要 TMDB
		"discoverSource": firstNonEmptyStr(cfg.DiscoverSource, "douban"),
		"path":           s.scrape.Path(),
		"ready":          cfg.Enabled && strings.TrimSpace(cfg.TMDBKey) != "",
	})
}

// PUT /api/v1/scrape/config —— 管理员整份覆盖。
func (s *Server) handleScrapeConfigSave(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Enabled bool   `json:"enabled"`
		Key     string `json:"key"`
		Lang    string `json:"lang"`
		Base    string `json:"base"`
		// DiscoverSource 只影响发现页；空 = 不改（沿用原来的，默认 douban）
		DiscoverSource string `json:"discoverSource"`
		// ClearKey 用来真的把 key 删掉；不传就是「保留原来的」
		ClearKey bool `json:"clearKey"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeErr(w, r, http.StatusBadRequest, "BAD_BODY", "请求体格式不对")
		return
	}
	cur, err := s.scrape.LoadConfig()
	if err != nil {
		writeErr(w, r, http.StatusInternalServerError, "SCRAPE_CONFIG", err.Error())
		return
	}
	key := strings.TrimSpace(in.Key)
	if in.ClearKey {
		key = ""
	} else if key == "" {
		key = cur.TMDBKey // 页面上留空 = 不改
	}
	if in.Enabled && key == "" {
		writeErr(w, r, http.StatusBadRequest, "NO_KEY", "还没填 key，开了也用不了")
		return
	}
	cfg := scrape.Config{
		Enabled:        in.Enabled,
		TMDBKey:        key,
		Lang:           firstNonEmptyStr(in.Lang, cur.Lang, "zh-CN"),
		Base:           strings.TrimSpace(in.Base),
		DiscoverSource: firstNonEmptyStr(in.DiscoverSource, cur.DiscoverSource, "douban"),
	}
	if cfg.DiscoverSource != "tmdb" && cfg.DiscoverSource != "off" {
		cfg.DiscoverSource = "douban"
	}
	if err := s.scrape.SaveConfig(cfg); err != nil {
		writeErr(w, r, http.StatusInternalServerError, "SCRAPE_SAVE", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "ready": cfg.Enabled && cfg.TMDBKey != "", "keyTail": tail(cfg.TMDBKey, 4),
	})
}

// GET /api/v1/library/{id}/scrape/candidates?q=&year=
func (s *Server) handleScrapeCandidates(w http.ResponseWriter, r *http.Request) {
	claims := ClaimsFrom(r.Context())
	id := int64(atoi(r.PathValue("id")))
	item, err := s.st.GetLibraryItem(r.Context(), claims.UserID, id)
	if err != nil {
		writeErr(w, r, http.StatusNotFound, "NOT_FOUND", "库里没有这个条目")
		return
	}
	if !store.IsVideoKind(item.Kind) {
		writeErr(w, r, http.StatusBadRequest, "NOT_VIDEO", "只有影视条目能刮削")
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		q = item.Title
	}
	list, err := s.scrape.Search(r.Context(), item.Kind, q, atoi(r.URL.Query().Get("year")))
	if err != nil {
		writeErr(w, r, scrapeErrStatus(err), "SCRAPE_SEARCH", err.Error())
		return
	}
	// 顺手把「这条能不能自动定下来」也告诉前端，省得它自己再算一遍
	_, auto := scrape.Best(list, q, item.Year)
	writeJSON(w, http.StatusOK, map[string]any{
		"query": q,
		"items": list,
		"auto":  auto,
		"total": len(list),
	})
}

// POST /api/v1/library/{id}/scrape
// 请求体空着 = 自动匹配（够像才写）；给 tmdbId = 按用户挑的那条写。
func (s *Server) handleScrapeApply(w http.ResponseWriter, r *http.Request) {
	claims := ClaimsFrom(r.Context())
	id := int64(atoi(r.PathValue("id")))
	var in struct {
		TMDBID    int    `json:"tmdbId"`
		MediaType string `json:"mediaType"`
		Query     string `json:"query"`
		Year      int    `json:"year"`
		// Force 表示「就算不确定也用第一条」
		Force bool `json:"force"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeErr(w, r, http.StatusBadRequest, "BAD_BODY", "请求体格式不对")
		return
	}
	item, err := s.st.GetLibraryItem(r.Context(), claims.UserID, id)
	if err != nil {
		writeErr(w, r, http.StatusNotFound, "NOT_FOUND", "库里没有这个条目")
		return
	}
	if !store.IsVideoKind(item.Kind) {
		writeErr(w, r, http.StatusBadRequest, "NOT_VIDEO", "只有影视条目能刮削")
		return
	}

	mediaType := strings.TrimSpace(in.MediaType)
	tmdbID := in.TMDBID

	if tmdbID == 0 {
		q := firstNonEmptyStr(in.Query, item.Title)
		year := in.Year
		if year == 0 {
			year = item.Year
		}
		list, serr := s.scrape.Search(r.Context(), item.Kind, q, year)
		if serr != nil {
			writeErr(w, r, scrapeErrStatus(serr), "SCRAPE_SEARCH", serr.Error())
			return
		}
		c, ok := scrape.Best(list, q, year)
		if !ok && in.Force && len(list) > 0 {
			c, ok = list[0], true
		}
		if !ok {
			// 没能确定：标成待人工匹配，把候选交给前端让用户挑
			state := store.ScrapePending
			_ = s.st.PatchLibraryItem(r.Context(), claims.UserID, id, store.LibraryPatch{ScrapeState: &state})
			writeJSON(w, http.StatusOK, map[string]any{
				"applied":    false,
				"reason":     "没有把握匹配，挑一条下面的候选",
				"candidates": list,
			})
			return
		}
		tmdbID, mediaType = c.ID, c.MediaType
	}
	if mediaType == "" {
		mediaType = "movie"
	}

	d, derr := s.scrape.Detail(r.Context(), mediaType, tmdbID)
	if derr != nil {
		writeErr(w, r, scrapeErrStatus(derr), "SCRAPE_DETAIL", derr.Error())
		return
	}
	if err := s.applyScraped(r.Context(), claims.UserID, id, d); err != nil {
		writeErr(w, r, http.StatusInternalServerError, "DB_ERROR", "写入失败")
		return
	}
	cur, _ := s.st.GetLibraryItem(r.Context(), claims.UserID, id)
	writeJSON(w, http.StatusOK, map[string]any{"applied": true, "item": withExtras(cur), "detail": d})
}

// applyScraped 把 TMDB 的字段写回条目。
// 标题不动：采集站上的剧名常带「国语版」这种后缀，用户是照着它搜进来的。
func (s *Server) applyScraped(ctx context.Context, userID, id int64, d scrape.Detail) error {
	p := store.LibraryPatch{}
	if d.Poster != "" {
		p.Poster = &d.Poster
	}
	if d.Overview != "" {
		ov := d.Overview
		p.Overview = &ov
	}
	if d.Rating > 0 {
		r := d.Rating
		p.Rating = &r
	}
	if d.Year > 0 && d.Year != 0 {
		y := d.Year
		p.Year = &y
	}
	// 副标题放「类型 · 季数」，详情页那一行正好有地方
	bits := make([]string, 0, 2)
	if d.Genres != "" {
		bits = append(bits, d.Genres)
	}
	if d.MediaType == "tv" && d.Seasons > 0 {
		bits = append(bits, fmt.Sprintf("%d 季", d.Seasons))
	}
	if len(bits) > 0 {
		sub := strings.Join(bits, " · ")
		p.Subtitle = &sub
	}
	state := store.ScrapeOK
	p.ScrapeState = &state
	src := "tmdb:" + d.MediaType + ":" + itoa64(int64(d.ID))
	p.ScrapeSource = &src
	ext, _ := json.Marshal(map[string]any{"tmdbId": d.ID, "mediaType": d.MediaType})
	extStr := string(ext)
	p.ExternalIDs = &extStr
	return s.st.PatchLibraryItem(ctx, userID, id, p)
}

// POST /api/v1/library/scrape/batch —— 把影库里还没刮到的补齐。
// 并发 4 条就够了：TMDB 每条约 200ms，再多只是把对方的限流惹毛。
func (s *Server) handleScrapeBatch(w http.ResponseWriter, r *http.Request) {
	claims := ClaimsFrom(r.Context())
	var in struct {
		Limit int  `json:"limit"`
		Redo  bool `json:"redo"` // true = 连刮过的也重刮
	}
	if err := decodeJSON(r, &in); err != nil {
		writeErr(w, r, http.StatusBadRequest, "BAD_BODY", "请求体格式不对")
		return
	}
	if _, ok := s.scrape.Ready(); !ok {
		writeErr(w, r, http.StatusBadRequest, "NOT_CONFIGURED", scrape.ErrNotConfigured.Error())
		return
	}
	if in.Limit <= 0 || in.Limit > 60 {
		in.Limit = 20
	}

	items, err := s.st.ListLibrary(r.Context(), claims.UserID, store.LibraryFilter{
		Kinds: []string{"movie", "tv", "variety", "anime"},
		Limit: 500,
	})
	if err != nil {
		writeErr(w, r, http.StatusInternalServerError, "DB_ERROR", "读取影库失败")
		return
	}
	todo := make([]store.LibraryItem, 0, len(items))
	for _, it := range items {
		if !in.Redo && it.ScrapeState == store.ScrapeOK {
			continue
		}
		// 手动匹配过的不要被批量覆盖，那是用户自己挑的
		if strings.Contains(it.ScrapeSource, ":manual") && !in.Redo {
			continue
		}
		todo = append(todo, it)
		if len(todo) >= in.Limit {
			break
		}
	}

	type result struct {
		Title string `json:"title"`
		OK    bool   `json:"ok"`
		Note  string `json:"note,omitempty"`
	}
	results := make([]result, len(todo))
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup

	for i, it := range todo {
		wg.Add(1)
		go func(i int, it store.LibraryItem) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			list, serr := s.scrape.Search(r.Context(), it.Kind, it.Title, it.Year)
			if serr != nil {
				results[i] = result{Title: it.Title, Note: serr.Error()}
				return
			}
			c, ok := scrape.Best(list, it.Title, it.Year)
			if !ok {
				state := store.ScrapePending
				_ = s.st.PatchLibraryItem(r.Context(), claims.UserID, it.ID, store.LibraryPatch{ScrapeState: &state})
				results[i] = result{Title: it.Title, Note: "没找到够像的，留给你手动挑"}
				return
			}
			d, derr := s.scrape.Detail(r.Context(), c.MediaType, c.ID)
			if derr != nil {
				results[i] = result{Title: it.Title, Note: derr.Error()}
				return
			}
			if err := s.applyScraped(r.Context(), claims.UserID, it.ID, d); err != nil {
				results[i] = result{Title: it.Title, Note: "写入失败"}
				return
			}
			results[i] = result{Title: it.Title, OK: true}
		}(i, it)
	}
	wg.Wait()

	done, failed, pending := 0, 0, 0
	for _, r0 := range results {
		switch {
		case r0.OK:
			done++
		case r0.Note != "":
			failed++
		}
		if !r0.OK {
			pending++
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"total": len(todo), "done": done, "pending": pending,
		"results": results,
	})
}

func scrapeErrStatus(err error) int {
	if errors.Is(err, scrape.ErrNotConfigured) {
		return http.StatusBadRequest
	}
	return http.StatusBadGateway
}

func tail(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return ""
	}
	return s[len(s)-n:]
}

func itoa64(v int64) string { return fmt.Sprintf("%d", v) }
