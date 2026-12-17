package api

// 三期的库接口：书架 / 影库 / 音仓共用一套。
//
// 三条约定：
//   - 所有列表接口都带 counts（各库各有多少），导航上的数字不用再发一轮请求；
//   - 播放地址一律现签、2 小时过期，前端拿到的永远是本服务的地址，不暴露源站；
//   - 入库（ingest）是幂等的，重复点「入库」只会刷新，不会多一张卡。

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/jiyueji/LookSaver/internal/store"
)

// libraryItemBody 是列表里的一张卡。条目只给计数与首个可播下标，
// 详情页才拉全量条目 —— 一个 100 集的剧不该在列表接口里塞 100 行。
type libraryItemBody struct {
	store.LibraryItem
	KindLabel string `json:"kindLabel"`
	PosterURL string `json:"posterUrl,omitempty"`
	// ShareURL 是采集站同时给的网盘分享（有就说明这片子还能转存）
	ShareURL  string `json:"shareUrl,omitempty"`
	ShareCode string `json:"shareCode,omitempty"`
	DriveType string `json:"driveType,omitempty"`
}

// withExtras 把 external_ids 里对前端有用的几项摊平。
func withExtras(it store.LibraryItem) libraryItemBody {
	b := libraryItemBody{LibraryItem: it, KindLabel: kindLabel(it.Kind)}
	if it.ExternalIDs != "" {
		var ext struct {
			ShareURL  string `json:"shareUrl"`
			ShareCode string `json:"shareCode"`
			DriveType string `json:"driveType"`
		}
		if json.Unmarshal([]byte(it.ExternalIDs), &ext) == nil {
			b.ShareURL, b.ShareCode, b.DriveType = ext.ShareURL, ext.ShareCode, ext.DriveType
		}
	}
	return b
}

func (s *Server) handleLibraryList(w http.ResponseWriter, r *http.Request) {
	claims := ClaimsFrom(r.Context())
	q := r.URL.Query()

	var kinds []string
	if raw := strings.TrimSpace(q.Get("kind")); raw != "" {
		for _, k := range strings.Split(raw, ",") {
			if k = strings.TrimSpace(k); k != "" {
				kinds = append(kinds, k)
			}
		}
	}
	items, err := s.st.ListLibrary(r.Context(), claims.UserID, store.LibraryFilter{
		Kinds:  kinds,
		Status: q.Get("status"),
		Query:  q.Get("q"),
		Sort:   q.Get("sort"),
		Limit:  atoi(q.Get("limit")),
		Offset: atoi(q.Get("offset")),
	})
	if err != nil {
		writeErr(w, r, http.StatusInternalServerError, "DB_ERROR", "读取库失败")
		return
	}
	counts, err := s.st.CountLibraryByKind(r.Context(), claims.UserID)
	if err != nil {
		counts = map[string]int{}
	}

	out := make([]libraryItemBody, 0, len(items))
	for _, it := range items {
		out = append(out, withExtras(it))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items":  out,
		"counts": counts,
	})
}

func kindLabel(kind string) string {
	switch kind {
	case "movie":
		return "电影"
	case "tv":
		return "剧集"
	case "variety":
		return "综艺"
	case "anime":
		return "动漫"
	case "music":
		return "音乐"
	}
	return "书籍"
}

func (s *Server) handleLibraryIngest(w http.ResponseWriter, r *http.Request) {
	claims := ClaimsFrom(r.Context())
	var in struct {
		MediaID   string `json:"mediaId"`
		ChannelID int64  `json:"channelId"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeErr(w, r, http.StatusBadRequest, "BAD_BODY", "请求体格式不对")
		return
	}
	res, err := s.lib.Ingest(r.Context(), claims.UserID, in.MediaID, in.ChannelID)
	if err != nil {
		writeErr(w, r, http.StatusBadRequest, "INGEST_FAILED", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"item":    withExtras(res.Item),
		"created": res.Created,
		"entries": res.Entries,
	})
}

func (s *Server) handleLibraryDetail(w http.ResponseWriter, r *http.Request) {
	claims := ClaimsFrom(r.Context())
	id := int64(atoi(r.PathValue("id")))
	it, entries, err := s.lib.Detail(r.Context(), claims.UserID, id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeErr(w, r, http.StatusNotFound, "NOT_FOUND", "库里没有这个作品")
			return
		}
		writeErr(w, r, http.StatusInternalServerError, "DB_ERROR", "读取作品失败")
		return
	}
	// 条目地址不回给前端：那是源站地址，前端只需要能播的那个签名地址
	type entryBody struct {
		Idx       int    `json:"idx"`
		Title     string `json:"title"`
		Provider  string `json:"provider"`
		Quality   string `json:"quality"`
		Duration  int    `json:"duration,omitempty"`
		Available bool   `json:"available"`
	}
	eb := make([]entryBody, 0, len(entries))
	for _, e := range entries {
		eb = append(eb, entryBody{Idx: e.Idx, Title: e.Title, Provider: e.Provider,
			Quality: e.Quality, Duration: e.Duration, Available: e.Available && e.URL != ""})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"item":    withExtras(it),
		"entries": eb,
	})
}

func (s *Server) handleLibraryPatch(w http.ResponseWriter, r *http.Request) {
	claims := ClaimsFrom(r.Context())
	id := int64(atoi(r.PathValue("id")))
	var in struct {
		Title    *string  `json:"title"`
		Subtitle *string  `json:"subtitle"`
		Poster   *string  `json:"poster"`
		Overview *string  `json:"overview"`
		Status   *string  `json:"status"`
		Progress *float64 `json:"progress"`
		Year     *int     `json:"year"`
		// 刮削来的字段也允许手动清掉：用户不认某张海报时得能撤回去
		Rating       *float64 `json:"rating"`
		ScrapeState  *string  `json:"scrapeState"`
		ScrapeSource *string  `json:"scrapeSource"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeErr(w, r, http.StatusBadRequest, "BAD_BODY", "请求体格式不对")
		return
	}
	if in.Status != nil {
		switch *in.Status {
		case store.LibWant, store.LibDoing, store.LibDone:
		default:
			writeErr(w, r, http.StatusBadRequest, "BAD_STATUS", "状态只能是 want / doing / done")
			return
		}
	}
	err := s.st.PatchLibraryItem(r.Context(), claims.UserID, id, store.LibraryPatch{
		Title: in.Title, Subtitle: in.Subtitle, Poster: in.Poster,
		Overview: in.Overview, Status: in.Status, Progress: in.Progress, Year: in.Year,
		Rating: in.Rating, ScrapeState: in.ScrapeState, ScrapeSource: in.ScrapeSource,
	})
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeErr(w, r, http.StatusNotFound, "NOT_FOUND", "库里没有这个作品")
			return
		}
		writeErr(w, r, http.StatusInternalServerError, "DB_ERROR", "更新失败")
		return
	}
	it, _, err := s.lib.Detail(r.Context(), claims.UserID, id)
	if err != nil {
		writeErr(w, r, http.StatusInternalServerError, "DB_ERROR", "读取作品失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"item": withExtras(it)})
}

func (s *Server) handleLibraryDelete(w http.ResponseWriter, r *http.Request) {
	claims := ClaimsFrom(r.Context())
	id := int64(atoi(r.PathValue("id")))
	if err := s.st.DeleteLibraryItem(r.Context(), claims.UserID, id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeErr(w, r, http.StatusNotFound, "NOT_FOUND", "库里没有这个作品")
			return
		}
		writeErr(w, r, http.StatusInternalServerError, "DB_ERROR", "删除失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleLibraryPlay 给某一集发一个可播地址。
func (s *Server) handleLibraryPlay(w http.ResponseWriter, r *http.Request) {
	claims := ClaimsFrom(r.Context())
	id := int64(atoi(r.PathValue("id")))
	idx := atoi(r.URL.Query().Get("idx"))
	t, err := s.lib.PlayTarget(r.Context(), claims.UserID, id, idx, baseURL(r))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeErr(w, r, http.StatusNotFound, "NOT_FOUND", "库里没有这个作品")
			return
		}
		writeErr(w, r, http.StatusBadRequest, "PLAY_FAILED", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, t)
}

// handleLibraryLyric 给库里的音乐条目发歌词。
// 前端拿不到就安静地不显示，所以「没歌词」也当 404 而不是 500。
func (s *Server) handleLibraryLyric(w http.ResponseWriter, r *http.Request) {
	claims := ClaimsFrom(r.Context())
	id := int64(atoi(r.PathValue("id")))
	idx := atoi(r.URL.Query().Get("idx"))
	lrc, tlyric, err := s.lib.Lyric(r.Context(), claims.UserID, id, idx)
	if err != nil {
		writeErr(w, r, http.StatusNotFound, "LYRIC", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"lrc": lrc, "tlyric": tlyric})
}

// handleLibraryStream 验签后转发。签名只绑条目 id，
// 泄露一个链接也只能播那一条，不会连累整个库。
func (s *Server) handleLibraryStream(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	entryID := int64(atoi(q.Get("e")))
	exp := int64(atoi(q.Get("exp")))
	if entryID == 0 {
		http.Error(w, "参数错误", http.StatusBadRequest)
		return
	}
	e, err := s.lib.EntryForStream(r.Context(), entryID, q.Get("sig"), exp)
	if err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	if strings.HasPrefix(e.URL, "music:") {
		// 音乐源的地址是占位，播放时现解析：交给 media 的音源
		direct, err := s.media.ResolveAudio(r.Context(), e.Provider, strings.TrimPrefix(e.URL, "music:"))
		if err != nil {
			http.Error(w, "取音频地址失败："+err.Error(), http.StatusBadGateway)
			return
		}
		s.media.ManifestURL(r.Context(), w, r, direct, e.Provider)
		return
	}
	s.media.ManifestURL(r.Context(), w, r, e.URL, e.Provider)
}

// ---- 歌单 ----

func (s *Server) handlePlaylistList(w http.ResponseWriter, r *http.Request) {
	claims := ClaimsFrom(r.Context())
	list, err := s.st.ListPlaylists(r.Context(), claims.UserID)
	if err != nil {
		writeErr(w, r, http.StatusInternalServerError, "DB_ERROR", "读取歌单失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": list})
}

func (s *Server) handlePlaylistCreate(w http.ResponseWriter, r *http.Request) {
	claims := ClaimsFrom(r.Context())
	var in struct {
		Name string `json:"name"`
		Kind string `json:"kind"`
		Ref  string `json:"externalRef"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeErr(w, r, http.StatusBadRequest, "BAD_BODY", "请求体格式不对")
		return
	}
	id, err := s.st.CreatePlaylist(r.Context(), claims.UserID, in.Name, in.Kind, in.Ref)
	if err != nil {
		writeErr(w, r, http.StatusBadRequest, "PLAYLIST_FAILED", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": id})
}

func (s *Server) handlePlaylistDelete(w http.ResponseWriter, r *http.Request) {
	claims := ClaimsFrom(r.Context())
	id := int64(atoi(r.PathValue("id")))
	if err := s.st.DeletePlaylist(r.Context(), claims.UserID, id); err != nil {
		writeErr(w, r, http.StatusNotFound, "NOT_FOUND", "没有这个歌单")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handlePlaylistTracks(w http.ResponseWriter, r *http.Request) {
	claims := ClaimsFrom(r.Context())
	id := int64(atoi(r.PathValue("id")))
	items, err := s.st.ListPlaylistTracks(r.Context(), claims.UserID, id)
	if err != nil {
		writeErr(w, r, http.StatusInternalServerError, "DB_ERROR", "读取歌单曲目失败")
		return
	}
	out := make([]libraryItemBody, 0, len(items))
	for _, it := range items {
		out = append(out, withExtras(it))
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}

func (s *Server) handlePlaylistAddTrack(w http.ResponseWriter, r *http.Request) {
	claims := ClaimsFrom(r.Context())
	pid := int64(atoi(r.PathValue("id")))
	var in struct {
		ItemID int64 `json:"itemId"`
	}
	if err := decodeJSON(r, &in); err != nil || in.ItemID == 0 {
		writeErr(w, r, http.StatusBadRequest, "BAD_BODY", "缺少作品编号")
		return
	}
	if err := s.st.AddPlaylistTrack(r.Context(), claims.UserID, pid, in.ItemID); err != nil {
		writeErr(w, r, http.StatusNotFound, "NOT_FOUND", "加不进去：歌单或作品不存在")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handlePlaylistRemoveTrack(w http.ResponseWriter, r *http.Request) {
	claims := ClaimsFrom(r.Context())
	pid := int64(atoi(r.PathValue("id")))
	iid := int64(atoi(r.PathValue("itemId")))
	if err := s.st.RemovePlaylistTrack(r.Context(), claims.UserID, pid, iid); err != nil {
		writeErr(w, r, http.StatusNotFound, "NOT_FOUND", "歌单或作品不存在")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// ---- 续播进度 ----
//
// 播放器每 10 秒上报一次，所以这个接口必须便宜：一条 UPDATE，不读整张卡。
// 前端拿到 204 就够，不需要回写任何东西。

func (s *Server) handleLibraryResumeSave(w http.ResponseWriter, r *http.Request) {
	claims := ClaimsFrom(r.Context())
	var in struct {
		MediaID  string `json:"mediaId"`
		Edition  int    `json:"edition"`
		Episode  int    `json:"episode"`
		Seconds  int    `json:"seconds"`
		Duration int    `json:"duration"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeErr(w, r, http.StatusBadRequest, "BAD_BODY", "请求体格式不对")
		return
	}
	if strings.TrimSpace(in.MediaID) == "" {
		writeErr(w, r, http.StatusBadRequest, "BAD_BODY", "缺少作品 ID")
		return
	}
	n, err := s.st.SetResumeByMedia(r.Context(), claims.UserID, in.MediaID, store.ResumeMark{
		Edition: in.Edition, Episode: in.Episode, Seconds: in.Seconds, Duration: in.Duration,
	})
	if err != nil {
		writeErr(w, r, http.StatusInternalServerError, "DB_ERROR", "记录进度失败")
		return
	}
	// stored=false：这部片子不在库里（从搜索结果直接播的），不算错，前端不用提示
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "stored": n > 0})
}

func (s *Server) handleLibraryResumeGet(w http.ResponseWriter, r *http.Request) {
	claims := ClaimsFrom(r.Context())
	mediaID := strings.TrimSpace(r.URL.Query().Get("mediaId"))
	if mediaID == "" {
		writeErr(w, r, http.StatusBadRequest, "BAD_REQUEST", "缺少作品 ID")
		return
	}
	m, id, err := s.st.ResumeByMedia(r.Context(), claims.UserID, mediaID)
	if err != nil {
		writeErr(w, r, http.StatusInternalServerError, "DB_ERROR", "读取进度失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"libraryId": id,
		"edition":   m.Edition,
		"episode":   m.Episode,
		"seconds":   m.Seconds,
		// 秒数为 0 且没有库条目，说明没看过：前端据此决定要不要弹「继续看」
		"watched": m.Seconds > 0 || m.Episode > 0,
	})
}

// ---- 片头 / 片尾跳过 ----
//
// 采集站的片头每部剧都一样，设一次就够。播放器读到之后：
// 起播直接跳到 skip_intro，播放中 remaining < skip_outro 时进下一集。

func (s *Server) handleLibrarySkipSave(w http.ResponseWriter, r *http.Request) {
	claims := ClaimsFrom(r.Context())
	var in struct {
		MediaID string `json:"mediaId"`
		Intro   int    `json:"intro"`
		Outro   int    `json:"outro"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeErr(w, r, http.StatusBadRequest, "BAD_BODY", "请求体格式不对")
		return
	}
	if strings.TrimSpace(in.MediaID) == "" {
		writeErr(w, r, http.StatusBadRequest, "BAD_BODY", "缺少作品 ID")
		return
	}
	n, err := s.st.SetSkipByMedia(r.Context(), claims.UserID, in.MediaID, store.SkipMarks{
		Intro: in.Intro, Outro: in.Outro,
	})
	if err != nil {
		writeErr(w, r, http.StatusInternalServerError, "DB_ERROR", "保存跳过设置失败")
		return
	}
	// stored=false 说明这部片子还没入库：照样返回 ok，前端提示「先入库才会记住」由它自己决定
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "stored": n > 0})
}

func (s *Server) handleLibrarySkipGet(w http.ResponseWriter, r *http.Request) {
	claims := ClaimsFrom(r.Context())
	mediaID := strings.TrimSpace(r.URL.Query().Get("mediaId"))
	if mediaID == "" {
		writeErr(w, r, http.StatusBadRequest, "BAD_REQUEST", "缺少作品 ID")
		return
	}
	m, err := s.st.SkipByMedia(r.Context(), claims.UserID, mediaID)
	if err != nil {
		writeErr(w, r, http.StatusInternalServerError, "DB_ERROR", "读取跳过设置失败")
		return
	}
	writeJSON(w, http.StatusOK, m)
}

// ---- 歌单整理 ----

func (s *Server) handlePlaylistRename(w http.ResponseWriter, r *http.Request) {
	claims := ClaimsFrom(r.Context())
	id := int64(atoi(r.PathValue("id")))
	var in struct {
		Name string `json:"name"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeErr(w, r, http.StatusBadRequest, "BAD_BODY", "请求体格式不对")
		return
	}
	if err := s.st.RenamePlaylist(r.Context(), claims.UserID, id, in.Name); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeErr(w, r, http.StatusNotFound, "NOT_FOUND", "没有这个歌单")
			return
		}
		writeErr(w, r, http.StatusBadRequest, "RENAME_FAILED", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "name": strings.TrimSpace(in.Name)})
}

func (s *Server) handlePlaylistReorder(w http.ResponseWriter, r *http.Request) {
	claims := ClaimsFrom(r.Context())
	id := int64(atoi(r.PathValue("id")))
	var in struct {
		ItemIDs []int64 `json:"itemIds"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeErr(w, r, http.StatusBadRequest, "BAD_BODY", "请求体格式不对")
		return
	}
	if err := s.st.ReorderPlaylist(r.Context(), claims.UserID, id, in.ItemIDs); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeErr(w, r, http.StatusNotFound, "NOT_FOUND", "没有这个歌单")
			return
		}
		writeErr(w, r, http.StatusInternalServerError, "DB_ERROR", "保存排序失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// parseIntList 解析 "1,2,3"，给批量操作留的口子。
func parseIntList(raw string) []int {
	out := []int{}
	for _, part := range strings.Split(raw, ",") {
		if v, err := strconv.Atoi(strings.TrimSpace(part)); err == nil && v > 0 {
			out = append(out, v)
		}
	}
	return out
}
