package api

// 发现页：默认端豆瓣的榜单（不用任何配置），配了 TMDB key 也能切回 TMDB。
//
// 这里刻意「失败不报错」：豆瓣偶尔限流、TMDB 可能没配 key，
// 这些都不是故障，前端拿到一个空列表 + 一句人话就行，不要一进首页就弹红字。

import (
	"net/http"
	"strings"
)

// GET /api/v1/discover?kind=all|movie|tv&page=1
func (s *Server) handleDiscover(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	kind := strings.TrimSpace(q.Get("kind"))
	page := atoi(q.Get("page"))
	if page < 1 {
		page = 1
	}
	items, cached, err := s.scrape.Discover(r.Context(), kind, page)
	if err != nil {
		cfg, _ := s.scrape.LoadConfig()
		src := strings.TrimSpace(cfg.DiscoverSource)
		if src == "" {
			src = "douban"
		}
		hint := "豆瓣这会儿没返回（可能限流了），过一会儿点「重试」就行"
		if src == "tmdb" {
			hint = "设置 → 刮削 里填一个 TMDB key，或者把发现页的数据源切回豆瓣"
		}
		if src == "off" {
			hint = "发现页被关掉了：设置 → 刮削 → 发现页数据源 里改回豆瓣"
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"items":  []any{},
			"ready":  false,
			"source": src,
			"hint":   hint,
			"error":  err.Error(),
		})
		return
	}
	cfg, _ := s.scrape.LoadConfig()
	src := strings.TrimSpace(cfg.DiscoverSource)
	if src == "" {
		src = "douban"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items":  items,
		"ready":  true,
		"cached": cached,
		"source": src,
		"kind":   kind,
		"page":   page,
	})
}