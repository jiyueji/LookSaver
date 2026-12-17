package api

// 音仓的「导入外部歌单」。
//
// 只解析清单（网易云歌单详情 / B站收藏夹 / 通用 JSON / 纯文本），不碰任何平台的
// 登录态与取流接口：谁知道你的收藏，不代表要把版权内容一起搬过来。
// 导入后每首歌都是音仓里的一条音乐作品，能听哪首取决于后面接的源。

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/jiyueji/LookSaver/internal/plimport"
	"github.com/jiyueji/LookSaver/internal/store"
)

type playlistImportResp struct {
	PlaylistID int64  `json:"playlistId"`
	Name       string `json:"name"`
	Source     string `json:"source"`
	Imported   int    `json:"imported"`
	Reused     int    `json:"reused"`
	// Merged 表示并进了同名歌单（而不是新建了一个）
	Merged  bool            `json:"merged"`
	Skipped int             `json:"skipped"`
	Errors  []plimport.Skip `json:"errors,omitempty"`
}

func (s *Server) handlePlaylistImport(w http.ResponseWriter, r *http.Request) {
	claims := ClaimsFrom(r.Context())

	var in struct {
		// Text 是整份清单；Items 留了口子给前端自己整理好的数组
		Text   string           `json:"text"`
		Items  []plimport.Track `json:"items"`
		Name   string           `json:"name"`
		Source string           `json:"source"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeErr(w, r, http.StatusBadRequest, "BAD_BODY", "请求体格式不对")
		return
	}

	text := strings.TrimSpace(in.Text)
	if len(in.Items) > 0 {
		b, err := jsonMarshalTracks(in.Items)
		if err != nil {
			writeErr(w, r, http.StatusBadRequest, "BAD_BODY", "曲目列表格式不对")
			return
		}
		text = b
	}
	if text == "" {
		writeErr(w, r, http.StatusBadRequest, "EMPTY", "先贴一份歌单内容进来")
		return
	}

	res, skips, err := plimport.Parse(text)
	if err != nil {
		writeErr(w, r, http.StatusBadRequest, "PARSE_FAILED", err.Error())
		return
	}
	if len(res.Tracks) == 0 {
		writeErr(w, r, http.StatusBadRequest, "EMPTY", "没解析出任何曲目")
		return
	}

	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = strings.TrimSpace(res.Name)
	}
	if name == "" {
		name = "导入歌单 · " + time.Now().Format("01-02 15:04")
	}
	source := firstNonEmptyStr(in.Source, res.Source, "import")

	// 同名歌单已存在就并进去：重复导入同一份清单是常事，不该报错也不该建出两个同名歌单
	var pid int64
	merged := false
	if cur, ok, ferr := s.st.FindPlaylistByName(r.Context(), claims.UserID, name); ferr == nil && ok {
		pid = cur.ID
		merged = true
		name = cur.Name
	} else {
		var cerr error
		pid, cerr = s.st.CreatePlaylist(r.Context(), claims.UserID, name, "imported", source)
		if cerr != nil {
			writeErr(w, r, http.StatusInternalServerError, "DB_ERROR", "建歌单失败")
			return
		}
	}

	out := playlistImportResp{
		PlaylistID: pid,
		Name:       name,
		Source:     source,
		Merged:     merged,
		Errors:     skips,
		Skipped:    len(skips),
	}

	// 并进已有歌单时要接着往后排，别把原来的顺序顶掉
	start := 0
	if merged {
		if exist, err := s.st.ListPlaylistTracks(r.Context(), claims.UserID, pid); err == nil {
			start = len(exist)
		}
	}

	for i, t := range res.Tracks {
		itemID, reused, ierr := s.upsertImportedTrack(r.Context(), claims.UserID, t)
		if ierr != nil {
			out.Skipped++
			out.Errors = append(out.Errors, plimport.Skip{
				Line:   i + 1,
				Reason: "写入失败：" + ierr.Error(),
				Raw:    t.Title,
			})
			continue
		}
		if reused {
			out.Reused++
		} else {
			out.Imported++
		}
		// 保留清单顺序：第 i 首的 idx 就是 start+i+1
		if err := s.st.AddPlaylistTrackAt(r.Context(), claims.UserID, pid, itemID, start+i+1); err != nil {
			out.Skipped++
			out.Errors = append(out.Errors, plimport.Skip{
				Line:   i + 1,
				Reason: "加进歌单失败",
				Raw:    t.Title,
			})
		}
	}

	writeJSON(w, http.StatusOK, out)
}

// upsertImportedTrack 让同一首歌只占一行：幂等键是「歌名 + 歌手」的指纹。
// 已经存在就不新建，只补上这次带来的播放地址（上次没有、这次有的时候）。
func (s *Server) upsertImportedTrack(ctx context.Context, userID int64, t plimport.Track) (int64, bool, error) {
	key := "ext:" + trackFingerprint(t.Title, t.Artist)

	if cur, ok, err := s.st.FindLibraryByKey(ctx, userID, key); err != nil {
		return 0, false, err
	} else if ok {
		if t.URL != "" {
			entries, _ := s.st.ListEntries(ctx, cur.ID)
			if len(entries) == 0 {
				if err := s.st.ReplaceEntries(ctx, cur.ID, []store.LibraryEntry{{
					Idx:       1,
					Title:     t.Title,
					URL:       t.URL,
					Provider:  "import",
					Duration:  t.Duration,
					Available: true,
				}}); err != nil {
					return 0, true, err
				}
				_ = s.st.TouchLibraryItem(ctx, cur.ID)
			}
		}
		return cur.ID, true, nil
	}

	id, err := s.st.CreateLibraryItem(ctx, store.LibraryItem{
		UserID:      userID,
		Kind:        "music",
		SourceKey:   key,
		Title:       t.Title,
		Subtitle:    t.Artist,
		Overview:    t.Album,
		Status:      store.LibWant,
		ScrapeState: store.ScrapeNone,
		TotalUnits:  1,
	})
	if err != nil {
		return 0, false, err
	}
	if t.URL != "" {
		if err := s.st.ReplaceEntries(ctx, id, []store.LibraryEntry{{
			Idx:       1,
			Title:     t.Title,
			URL:       t.URL,
			Provider:  "import",
			Duration:  t.Duration,
			Available: true,
		}}); err != nil {
			return id, false, err
		}
	}
	return id, false, nil
}

// trackFingerprint 把「歌名 + 歌手」揉成一个短指纹，做去重键。
func trackFingerprint(title, artist string) string {
	h := sha1.Sum([]byte(strings.ToLower(strings.TrimSpace(title)) + "|" + strings.ToLower(strings.TrimSpace(artist))))
	return hex.EncodeToString(h[:])[:16]
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// jsonMarshalTracks 只为把前端传来的数组转成解析器认的 JSON。
func jsonMarshalTracks(items []plimport.Track) (string, error) {
	b, err := json.Marshal(items)
	if err != nil {
		return "", err
	}
	return string(b), nil
}
