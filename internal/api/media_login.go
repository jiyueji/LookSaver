package api

// 音乐源的登录态：扫码拿 Cookie、手动填 Cookie。
//
// 只服务网易云这一家（其它音乐源要么是自建服务自己管登录，要么用 token）。

import (
	"net/http"
	"strings"

	"github.com/jiyueji/LookSaver/internal/media"
)

// handleMediaSourceQRNew 要一张新的登录二维码。
func (s *Server) handleMediaSourceQRNew(w http.ResponseWriter, r *http.Request) {
	q, err := s.media.NeteaseQRNew(r.Context())
	if err != nil {
		writeErr(w, r, http.StatusBadGateway, "MEDIA_QR_NEW", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, q)
}

// handleMediaSourceQRCheck 前端每两秒问一次扫没扫。
func (s *Server) handleMediaSourceQRCheck(w http.ResponseWriter, r *http.Request) {
	st, err := s.media.NeteaseQRCheck(r.Context(), r.URL.Query().Get("key"))
	if err != nil {
		writeErr(w, r, http.StatusBadGateway, "MEDIA_QR_CHECK", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, st)
}

// handleMediaSourceCookie 把 Cookie 写进指定音乐源；源不存在就顺手建一条。
//
// 传空 cookie 等于退出登录（清掉登录态），前端也用它做「清除」。
func (s *Server) handleMediaSourceCookie(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name   string `json:"name"`
		Base   string `json:"base"`
		Cookie string `json:"cookie"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, r, http.StatusBadRequest, "BAD_BODY", "请求体格式不对")
		return
	}
	ck := strings.TrimSpace(body.Cookie)
	ck = strings.ReplaceAll(ck, "\r", "")
	ck = strings.ReplaceAll(ck, "\n", "")
	// 用户直接粘贴整段浏览器 Cookie 也没问题，这里只挡「明显不是 Cookie」的输入
	if ck != "" && !strings.Contains(ck, "=") {
		writeErr(w, r, http.StatusBadRequest, "BAD_COOKIE", "这段内容不像 Cookie：应该长这样 MUSIC_U=xxxx; __csrf=yyyy")
		return
	}

	list, err := s.media.LoadSources()
	if err != nil {
		writeErr(w, r, http.StatusInternalServerError, "MEDIA_SOURCES_LOAD", err.Error())
		return
	}

	base := strings.TrimRight(strings.TrimSpace(body.Base), "/")
	target := -1
	for i, src := range list {
		if src.Type != "music" {
			continue
		}
		if base != "" && strings.TrimRight(strings.TrimSpace(src.Base), "/") == base {
			target = i
			break
		}
		if base == "" && body.Name != "" && src.Name == body.Name {
			target = i
			break
		}
	}
	if target < 0 {
		if ck == "" {
			writeErr(w, r, http.StatusNotFound, "MEDIA_SOURCE_MISSING", "没有这条音乐源，先把源加上再填 Cookie")
			return
		}
		name := strings.TrimSpace(body.Name)
		if name == "" {
			name = "网易云音乐"
		}
		if base == "" {
			base = "https://music.163.com"
		}
		list = append(list, media.SourceConfig{
			Name: name, Type: "music", Base: base,
			Level: "exhigh", Enabled: true, Cookie: ck, From: "manual",
		})
		target = len(list) - 1
	} else {
		list[target].Cookie = ck
		if !list[target].Enabled && ck != "" {
			list[target].Enabled = true
		}
	}

	if err := s.media.SaveSources(list); err != nil {
		writeErr(w, r, http.StatusInternalServerError, "MEDIA_SOURCES_SAVE", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"name":      list[target].Name,
		"hasCookie": ck != "",
	})
}
