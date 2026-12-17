package api

// 源订阅接口：增删改、立刻刷新、暂停 / 继续。
//
// 全部要求管理员：订阅会往 media_sources.json 里写站，和手动加源是同一档权限。

import (
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"strings"

	"github.com/jiyueji/LookSaver/internal/media"
)

// GET /api/v1/media/subscriptions
func (s *Server) handleSubscriptions(w http.ResponseWriter, r *http.Request) {
	list, err := s.media.LoadSubscriptions()
	if err != nil {
		writeErr(w, r, http.StatusInternalServerError, "SUB_LOAD", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items": list,
		"path":  s.media.SubPath(),
		// 允许的刷新间隔给前端画下拉框，别在两边各写一份
		"intervals": []int{1, 3, 7, 14, 30},
	})
}

// POST /api/v1/media/subscriptions —— 新建
func (s *Server) handleSubscriptionCreate(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name         string `json:"name"`
		URL          string `json:"url"`
		Kind         string `json:"kind"`
		IntervalDays int    `json:"intervalDays"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeErr(w, r, http.StatusBadRequest, "BAD_BODY", "请求体格式不对")
		return
	}
	in.URL = strings.TrimSpace(in.URL)
	if in.URL == "" {
		writeErr(w, r, http.StatusBadRequest, "NO_URL", "先把清单地址填上")
		return
	}
	list, err := s.media.LoadSubscriptions()
	if err != nil {
		writeErr(w, r, http.StatusInternalServerError, "SUB_LOAD", err.Error())
		return
	}
	for _, it := range list {
		if strings.EqualFold(it.URL, in.URL) {
			writeErr(w, r, http.StatusConflict, "DUP_URL", "这个地址已经订阅过了")
			return
		}
	}
	sub := media.Subscription{
		ID:           newSubID(),
		Name:         strings.TrimSpace(in.Name),
		URL:          in.URL,
		Kind:         firstNonEmptyStr(in.Kind, "tv"),
		IntervalDays: in.IntervalDays,
		Enabled:      true,
	}
	if sub.Name == "" {
		sub.Name = shortHost(in.URL)
	}
	list = append(list, sub)
	if err := s.media.SaveSubscriptions(list); err != nil {
		writeErr(w, r, http.StatusInternalServerError, "SUB_SAVE", err.Error())
		return
	}
	// 新建之后立刻拉一次：否则用户要等到下一个轮询周期才知道对不对
	got, rerr := s.media.RefreshSubscription(r.Context(), sub.ID)
	resp := map[string]any{"ok": true, "item": got}
	if rerr != nil {
		resp["warning"] = rerr.Error()
	}
	writeJSON(w, http.StatusOK, resp)
}

// PATCH /api/v1/media/subscriptions/{id} —— 改名 / 改间隔 / 启停 / 继续
func (s *Server) handleSubscriptionPatch(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var in struct {
		Name         *string `json:"name"`
		IntervalDays *int    `json:"intervalDays"`
		Enabled      *bool   `json:"enabled"`
		Resume       bool    `json:"resume"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeErr(w, r, http.StatusBadRequest, "BAD_BODY", "请求体格式不对")
		return
	}
	list, err := s.media.LoadSubscriptions()
	if err != nil {
		writeErr(w, r, http.StatusInternalServerError, "SUB_LOAD", err.Error())
		return
	}
	found := false
	for i := range list {
		if list[i].ID != id {
			continue
		}
		found = true
		if in.Name != nil && strings.TrimSpace(*in.Name) != "" {
			list[i].Name = strings.TrimSpace(*in.Name)
		}
		if in.IntervalDays != nil {
			list[i].IntervalDays = *in.IntervalDays
		}
		if in.Enabled != nil {
			list[i].Enabled = *in.Enabled
		}
		if in.Resume {
			// 手动「继续」：清零失败计数，解掉暂停
			list[i].Paused = false
			list[i].Fails = 0
			list[i].LastError = ""
		}
	}
	if !found {
		writeErr(w, r, http.StatusNotFound, "NOT_FOUND", "没有这份订阅")
		return
	}
	if err := s.media.SaveSubscriptions(list); err != nil {
		writeErr(w, r, http.StatusInternalServerError, "SUB_SAVE", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// DELETE /api/v1/media/subscriptions/{id}
// 只删订阅，不删已经同步进来的源——那些源可能已经在用，删了会掉片。
func (s *Server) handleSubscriptionDelete(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	list, err := s.media.LoadSubscriptions()
	if err != nil {
		writeErr(w, r, http.StatusInternalServerError, "SUB_LOAD", err.Error())
		return
	}
	next := make([]media.Subscription, 0, len(list))
	hit := false
	for _, it := range list {
		if it.ID == id {
			hit = true
			continue
		}
		next = append(next, it)
	}
	if !hit {
		writeErr(w, r, http.StatusNotFound, "NOT_FOUND", "没有这份订阅")
		return
	}
	if err := s.media.SaveSubscriptions(next); err != nil {
		writeErr(w, r, http.StatusInternalServerError, "SUB_SAVE", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "keptSources": true})
}

// POST /api/v1/media/subscriptions/{id}/refresh —— 立刻拉一次
func (s *Server) handleSubscriptionRefresh(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sub, err := s.media.RefreshSubscription(r.Context(), id)
	if err != nil {
		// 刷新失败也把最新的状态回给前端，让「失败 3 次暂停」看得见
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "item": sub, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "item": sub})
}

func newSubID() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return "sub_" + hex.EncodeToString(b)
}

// shortHost 从地址里挑一段当默认名字，省得用户还得自己想。
func shortHost(u string) string {
	s := strings.TrimPrefix(strings.TrimPrefix(u, "https://"), "http://")
	if i := strings.IndexAny(s, "/?#"); i > 0 {
		s = s[:i]
	}
	if s == "" {
		return "未命名订阅"
	}
	return s
}
