package api

// 直播接口：配置、频道列表（带节目单）、播放地址、HLS 代理入口。

import (
	"net/http"
	"strings"
	"time"

	"github.com/jiyueji/LookSaver/internal/media"
)

// GET /api/v1/live/config
func (s *Server) handleLiveConfig(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.media.LoadLiveConfig()
	if err != nil {
		writeErr(w, r, http.StatusInternalServerError, "LIVE_CONFIG", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"enabled":  cfg.Enabled,
		"playlist": cfg.Playlist,
		"epg":      cfg.EPG,
		"path":     s.media.LivePath(),
	})
}

// PUT /api/v1/live/config
func (s *Server) handleLiveConfigSave(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Enabled  bool   `json:"enabled"`
		Playlist string `json:"playlist"`
		EPG      string `json:"epg"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeErr(w, r, http.StatusBadRequest, "BAD_BODY", "请求体格式不对")
		return
	}
	cfg := media.LiveConfig{
		Enabled:  in.Enabled,
		Playlist: strings.TrimSpace(in.Playlist),
		EPG:      strings.TrimSpace(in.EPG),
	}
	if cfg.Enabled && cfg.Playlist == "" {
		writeErr(w, r, http.StatusBadRequest, "NO_PLAYLIST", "开了直播就得填一个播放列表地址")
		return
	}
	if err := s.media.SaveLiveConfig(cfg); err != nil {
		writeErr(w, r, http.StatusInternalServerError, "LIVE_SAVE", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// GET /api/v1/live/recommend —— 内置的公开直播源清单
//
// 只回清单，不替用户连：前端选一条 → PUT config（enabled=true）→ POST refresh。
func (s *Server) handleLiveRecommend(w http.ResponseWriter, r *http.Request) {
	list, err := s.media.RecommendLiveSources()
	if err != nil {
		writeErr(w, r, http.StatusInternalServerError, "LIVE_RECOMMEND", err.Error())
		return
	}
	cfg, _ := s.media.LoadLiveConfig()
	writeJSON(w, http.StatusOK, map[string]any{
		"items":   list,
		"current": cfg.Playlist,
		"path":    s.media.RecommendLivePath(),
		"note":    "这些地址来自公开的 TVBox 多仓与 iptv-org，点一条就会写入你的配置并立即拉取",
	})
}

// GET /api/v1/live/channels —— 频道 + 正在播 / 接下来
func (s *Server) handleLiveChannels(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.media.LoadLiveConfig()
	if err != nil {
		writeErr(w, r, http.StatusInternalServerError, "LIVE_CONFIG", err.Error())
		return
	}
	if !cfg.Enabled {
		writeJSON(w, http.StatusOK, map[string]any{
			"items": []any{}, "enabled": false,
			"hint": "直播没开：点右上角「配置」填一个 M3U 播放列表就能看",
		})
		return
	}
	list, err := s.media.LiveChannels(r.Context())
	if err != nil {
		// 拉不到列表不是接口错：明确告诉前端「为什么空」
		writeJSON(w, http.StatusOK, map[string]any{
			"items": []any{}, "enabled": true, "error": err.Error(),
		})
		return
	}

	// 节目单可有可无：失败就当没节目单，别把频道也一起搞没
	epg, _ := s.media.EPG(r.Context())
	now := time.Now()
	type row struct {
		media.Channel
		EPG *media.ChannelEPG `json:"epg,omitempty"`
	}
	rows := make([]row, 0, len(list))
	for _, c := range list {
		wrapped := row{Channel: c}
		if programs, ok := epg[c.ID]; ok && len(programs) > 0 {
			e := media.NowNext(programs, now)
			wrapped.EPG = &e
		}
		rows = append(rows, wrapped)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items": rows, "enabled": true, "epg": cfg.EPG != "",
	})
}

// POST /api/v1/live/refresh —— 强制重拉列表与节目单
func (s *Server) handleLiveRefresh(w http.ResponseWriter, r *http.Request) {
	n, err := s.media.RefreshLive(r.Context())
	if err != nil {
		writeErr(w, r, http.StatusBadGateway, "LIVE_REFRESH", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "channels": n})
}

// GET /api/v1/live/play?c=<频道URL的base64> —— 换成带签名的本服务地址
func (s *Server) handleLivePlay(w http.ResponseWriter, r *http.Request) {
	upstream, err := media.B64Decode(r.URL.Query().Get("c"))
	if err != nil || upstream == "" {
		writeErr(w, r, http.StatusBadRequest, "BAD_PARAM", "频道地址不对")
		return
	}
	sig, exp := s.media.LiveSignedPath(upstream, 6*time.Hour)
	url := baseURL(r) + "/api/v1/live/hls?c=" + media.B64(upstream) +
		"&exp=" + itoa64(exp) + "&sig=" + sig
	writeJSON(w, http.StatusOK, map[string]any{
		"url":  url,
		"mode": s.media.ProbeMode(r.Context(), "", upstream),
	})
}

// GET /api/v1/live/hls?c=&exp=&sig= —— HLS 代理（和点播共用重写逻辑）
func (s *Server) handleLiveHLS(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	upstream, err := media.B64Decode(q.Get("c"))
	if err != nil || upstream == "" {
		http.Error(w, "参数错误", http.StatusBadRequest)
		return
	}
	exp := int64(atoi(q.Get("exp")))
	if !s.media.VerifyLive(upstream, q.Get("sig"), exp) {
		http.Error(w, "直播链接无效或已过期", http.StatusForbidden)
		return
	}
	s.media.ManifestURL(r.Context(), w, r, upstream, "")
}
