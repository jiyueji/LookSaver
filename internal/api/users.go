package api

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/jiyueji/LookSaver/internal/auth"
)

// 账号管理：改角色、停用、改密、删号。
//
// 之前这些能力只有 CLI 有（`looksaver user passwd`），管理页只能看邀请码。
// 家里几个人共用一台机器时，「帮他改个密码」就很别扭——得爬到服务器上去敲命令。

func (s *Server) handleUserList(w http.ResponseWriter, r *http.Request) {
	users, err := s.st.ListUsers(r.Context())
	if err != nil {
		writeErr(w, r, http.StatusInternalServerError, "DB_ERROR", "读取账号失败")
		return
	}
	out := make([]map[string]any, 0, len(users))
	for _, u := range users {
		out = append(out, map[string]any{
			"id": u.ID, "username": u.Username, "role": u.Role, "status": u.Status,
			"createdAt": u.CreatedAt.Unix(),
			// 今日用量：配额打开后，管理员得能看到谁已经把额度用完了
			"usage": s.dailyUsage(r.Context(), u.ID),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items": out,
		"limits": map[string]int{
			"dailyExport":   s.cfg.DailyExportLimit,
			"dailyTransfer": s.cfg.DailyTransferLimit,
		},
	})
}

func (s *Server) handleUserUpdate(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var in struct {
		Role   *string `json:"role"`
		Status *string `json:"status"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeErr(w, r, http.StatusBadRequest, "BAD_REQUEST", "请求体格式错误")
		return
	}
	if in.Role != nil {
		v := strings.TrimSpace(*in.Role)
		if v != "admin" && v != "user" {
			writeErr(w, r, http.StatusBadRequest, "BAD_REQUEST", "角色只能是 admin 或 user")
			return
		}
		in.Role = &v
	}
	if in.Status != nil {
		v := strings.TrimSpace(*in.Status)
		if v != "active" && v != "disabled" {
			writeErr(w, r, http.StatusBadRequest, "BAD_REQUEST", "状态只能是 active 或 disabled")
			return
		}
		in.Status = &v
	}

	// 别把自己踢出去：唯一的管理员把自己停用或降级后，就没人能进管理页了
	claims := ClaimsFrom(r.Context())
	if claims != nil && claims.UserID == id {
		if (in.Status != nil && *in.Status != "active") || (in.Role != nil && *in.Role != "admin") {
			writeErr(w, r, http.StatusBadRequest, "SELF_LOCK", "不能停用或降级当前登录的账号")
			return
		}
	}

	if err := s.st.UpdateUser(r.Context(), id, in.Role, in.Status); err != nil {
		writeErr(w, r, http.StatusNotFound, "NOT_FOUND", "这个账号不存在")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id})
}

func (s *Server) handleUserResetPassword(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var in struct {
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeErr(w, r, http.StatusBadRequest, "BAD_REQUEST", "请求体格式错误")
		return
	}
	if len(strings.TrimSpace(in.Password)) < 8 {
		writeErr(w, r, http.StatusBadRequest, "BAD_REQUEST", "密码至少 8 位")
		return
	}
	hash, err := auth.HashPassword(in.Password)
	if err != nil {
		writeErr(w, r, http.StatusInternalServerError, "INTERNAL", "生成密码失败")
		return
	}
	if err := s.st.SetPasswordByID(r.Context(), id, hash); err != nil {
		writeErr(w, r, http.StatusNotFound, "NOT_FOUND", "这个账号不存在")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleUserDelete(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	claims := ClaimsFrom(r.Context())
	if claims != nil && claims.UserID == id {
		writeErr(w, r, http.StatusBadRequest, "SELF_LOCK", "不能删掉当前登录的账号")
		return
	}
	if err := s.st.DeleteUser(r.Context(), id); err != nil {
		writeErr(w, r, http.StatusNotFound, "NOT_FOUND", "这个账号不存在")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
