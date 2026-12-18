package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/jiyueji/LookSaver/internal/store"
)

// handleSearchBook 给 /book/:key 深链回查最近一次搜索缓存。
// key 由标题/作者归一化而来，不含用户数据，但查询仍按当前账号收口。
func (s *Server) handleSearchBook(w http.ResponseWriter, r *http.Request) {
	claims := ClaimsFrom(r.Context())
	key := strings.TrimSpace(r.URL.Query().Get("key"))
	if key == "" {
		writeErr(w, r, http.StatusBadRequest, "BAD_REQUEST", "缺少书籍 key")
		return
	}
	raw, err := s.st.GetSearchBook(r.Context(), claims.UserID, key)
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeErr(w, r, http.StatusNotFound, "NOT_FOUND", "这本书不在最近搜索结果里，请重新搜索")
		return
	case err != nil:
		writeErr(w, r, http.StatusInternalServerError, "DB_ERROR", "读取书籍详情失败")
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "private, max-age=300")
	_, _ = w.Write(raw)
}
