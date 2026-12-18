package api

// 邀请码注册：把「注册」从一刀切的全开/全关，改成管理员可控的两档。
//
//   LOOKSAVER_ALLOW_REGISTER=true  → 谁都能注册（公网慎用）
//   否则                            → 必须有未用过的邀请码
//
// 两条路都进 handleRegister，前端只要问一次 /api/v1/auth/register/mode
// 就知道该不该画那个「邀请码」输入框。

import (
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jiyueji/LookSaver/internal/auth"
	"github.com/jiyueji/LookSaver/internal/store"
)

type registerInput struct {
	Username string `json:"username"`
	Password string `json:"password"`
	Invite   string `json:"invite"`
}

// validUsername 只放字母数字和 _ -：用户名会出现在 URL 参数、日志、导出文件名里，
// 允许中文和空格只会给自己找麻烦。
func validUsername(s string) bool {
	if len(s) < 3 || len(s) > 24 {
		return false
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-':
		default:
			return false
		}
	}
	return true
}

func (s *Server) needInvite() bool { return !s.cfg.AllowRegister }

// handleRegisterMode 给登录页用：注册开没开、要不要码。不需要鉴权。
func (s *Server) handleRegisterMode(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"allowRegister": s.cfg.AllowRegister,
		"needInvite":    s.needInvite(),
		"inviteOnly":    s.needInvite(),
	})
}

func (s *Server) handleRegister(w http.ResponseWriter, r *http.Request) {
	var in registerInput
	if err := decodeJSON(r, &in); err != nil {
		writeErr(w, r, http.StatusBadRequest, "BAD_REQUEST", "请求体格式错误")
		return
	}
	// 注册也要哈希一次密码，跟登录共用同一个 IP 限流窗口
	ip := s.clientIP(r.RemoteAddr, r.Header.Get("X-Forwarded-For"))
	if !s.loginIP.allow("reg:"+ip, time.Now()) {
		writeErr(w, r, http.StatusTooManyRequests, "TOO_MANY_ATTEMPTS", "注册尝试太频繁，等一分钟再试")
		return
	}
	in.Username = strings.TrimSpace(in.Username)
	if !validUsername(in.Username) {
		writeErr(w, r, http.StatusBadRequest, "WEAK_INPUT", "用户名为 3–24 位字母、数字、下划线或连字符")
		return
	}
	if len(in.Password) < 8 {
		writeErr(w, r, http.StatusBadRequest, "WEAK_INPUT", "密码至少 8 位")
		return
	}
	if s.needInvite() && strings.TrimSpace(in.Invite) == "" {
		writeErr(w, r, http.StatusForbidden, "INVITE_REQUIRED", "注册需要邀请码，向管理员要一个")
		return
	}

	hash, err := auth.HashPassword(in.Password)
	if err != nil {
		writeErr(w, r, http.StatusInternalServerError, "HASH_FAILED", "密码处理失败")
		return
	}

	var u *store.User
	if s.needInvite() {
		u, err = s.st.RegisterWithInvite(r.Context(), in.Username, hash, in.Invite)
	} else {
		u, err = s.st.CreateUser(r.Context(), in.Username, hash, "user")
	}
	switch {
	case errors.Is(err, store.ErrUserExists):
		writeErr(w, r, http.StatusConflict, "USER_EXISTS", "用户名已被占用")
		return
	case errors.Is(err, store.ErrInviteInvalid):
		writeErr(w, r, http.StatusForbidden, "INVITE_INVALID", "邀请码无效、已被使用或已过期")
		return
	case err != nil:
		writeErr(w, r, http.StatusInternalServerError, "DB_ERROR", "创建账号失败")
		return
	}
	s.issue(w, r, u.ID, u.Username, u.Role, u.TokenVer)
}

// ---- 管理端 ----

type inviteCreateInput struct {
	Count        int `json:"count"`        // 一次生成几个，1–20，默认 1
	ExpiresHours int `json:"expiresHours"` // 0 或省略表示永久
}

type inviteView struct {
	ID        int64  `json:"id"`
	Code      string `json:"code"`
	CreatedAt int64  `json:"createdAt"`
	ExpiresAt int64  `json:"expiresAt,omitempty"`
	UsedBy    int64  `json:"usedBy,omitempty"`
}

func toInviteView(iv store.Invite) inviteView {
	v := inviteView{ID: iv.ID, Code: iv.Code, CreatedAt: iv.CreatedAt.Unix(), UsedBy: iv.UsedBy}
	if !iv.ExpiresAt.IsZero() {
		// ExpiresAt 是「有效期起点」之外的东西，直接给 Unix 秒，前端自己格式化
		v.ExpiresAt = iv.ExpiresAt.Unix()
	}
	return v
}

func (s *Server) handleInviteCreate(w http.ResponseWriter, r *http.Request) {
	var in inviteCreateInput
	// 允许空 body：默认生成 1 个永久码（decodeJSON 遇到空 body 返回 io.EOF）
	if err := decodeJSON(r, &in); err != nil && !errors.Is(err, io.EOF) {
		writeErr(w, r, http.StatusBadRequest, "BAD_REQUEST", "请求体格式错误")
		return
	}
	if in.Count <= 0 {
		in.Count = 1
	}
	if in.Count > 20 {
		writeErr(w, r, http.StatusBadRequest, "TOO_MANY", "一次最多生成 20 个")
		return
	}
	var exp time.Time
	if in.ExpiresHours > 0 {
		exp = time.Now().Add(time.Duration(in.ExpiresHours) * time.Hour)
	}
	createdBy := int64(0)
	if c := ClaimsFrom(r.Context()); c != nil {
		createdBy = c.UserID
	}
	// 每个码单独插：中途失败时前面已经生成的仍然可用，不算白做。
	out := make([]inviteView, 0, in.Count)
	for i := 0; i < in.Count; i++ {
		iv, err := s.st.CreateInvite(r.Context(), createdBy, exp)
		if err != nil {
			writeErr(w, r, http.StatusInternalServerError, "DB_ERROR", "生成邀请码失败")
			return
		}
		out = append(out, toInviteView(iv))
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}

func (s *Server) handleInviteList(w http.ResponseWriter, r *http.Request) {
	list, err := s.st.ListInvites(r.Context(), 100)
	if err != nil {
		writeErr(w, r, http.StatusInternalServerError, "DB_ERROR", "读取邀请码失败")
		return
	}
	items := make([]inviteView, 0, len(list))
	unused := 0
	for _, iv := range list {
		if iv.UsedBy == 0 {
			unused++
		}
		items = append(items, toInviteView(iv))
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "unused": unused})
}

func (s *Server) handleInviteDelete(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeErr(w, r, http.StatusBadRequest, "BAD_REQUEST", "id 不对")
		return
	}
	if err := s.st.DeleteInvite(r.Context(), id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeErr(w, r, http.StatusNotFound, "NOT_FOUND", "这个码不存在，或已经被用掉（用掉的码保留作记录）")
			return
		}
		writeErr(w, r, http.StatusInternalServerError, "DB_ERROR", "删除失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
