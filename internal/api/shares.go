package api

// 网盘分享库的导入接口。
//
// 自动进料有两条路：Telegram 频道抓取（internal/tgsrc，入口在 tg.go），以及这里
// ——手工把已经拿到的链接贴进来。两条路最后都落到同一张 share_links 表，所以
// 「搜索时和书源并联」那套逻辑不用关心数据从哪来。
//
// 解析规则统一收在 internal/sharelink：导入和抓取共用一套，避免两边对
// 「提取码怎么写」「书名怎么洗」理解不一致。

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/jiyueji/LookSaver/internal/sharelink"
	"github.com/jiyueji/LookSaver/internal/store"
)

const shareImportMax = 5000

type shareIn struct {
	Title    string `json:"title"`
	Name     string `json:"name"`
	Author   string `json:"author"`
	URL      string `json:"url"`
	ShareURL string `json:"shareUrl"`
	Passcode string `json:"passcode"`
	Code     string `json:"code"`
	Size     string `json:"size"`
	Note     string `json:"note"`
	// Kind 让一份清单整体标成影视 / 音乐 / 小说，导进来的条目跟着分类走
	Kind string `json:"kind"`
}

type shareSkip struct {
	Line   int    `json:"line"`
	Reason string `json:"reason"`
	Raw    string `json:"raw"`
}

// parseShareText 把各种贴法都啃下来，并且逐条给出「为什么没收」。
func parseShareText(text string) ([]store.ShareLink, []shareSkip) {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, nil
	}

	// 1) JSON：数组，或 {"items":[...]}
	if strings.HasPrefix(text, "[") || strings.HasPrefix(text, "{") {
		var raw []shareIn
		if strings.HasPrefix(text, "[") {
			if err := json.Unmarshal([]byte(text), &raw); err != nil {
				return nil, []shareSkip{{Line: 0, Reason: "JSON 解析失败：" + err.Error()}}
			}
		} else {
			var wrap struct {
				Items []shareIn `json:"items"`
			}
			if err := json.Unmarshal([]byte(text), &wrap); err != nil {
				return nil, []shareSkip{{Line: 0, Reason: "JSON 解析失败：" + err.Error()}}
			}
			raw = wrap.Items
		}
		out := make([]store.ShareLink, 0, len(raw))
		var skips []shareSkip
		for i, r := range raw {
			u := firstNonEmpty(r.URL, r.ShareURL)
			title := firstNonEmpty(r.Title, r.Name)
			if title == "" {
				title = sharelink.TitleFromURL(u)
			}
			sl, reason := makeShareLink(title, r.Author, u, firstNonEmpty(r.Passcode, r.Code), r.Size, r.Note)
			if reason != "" {
				skips = append(skips, shareSkip{Line: i + 1, Reason: reason, Raw: u})
				continue
			}
			sl.Kind = store.NormalizeKind(r.Kind)
			out = append(out, sl)
		}
		return out, skips
	}

	// 2) 文本行：标题 | 链接 | 提取码
	var out []store.ShareLink
	var skips []shareSkip
	for i, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		link := sharelink.URLRe.FindString(line)
		if link == "" {
			skips = append(skips, shareSkip{Line: i + 1, Reason: "这行里没有能识别的网盘链接（夸克 / 百度 / 115）", Raw: sharelink.Trim(line)})
			continue
		}
		rest := strings.TrimSpace(strings.Replace(line, link, " ", 1))
		title, passcode := sharelink.SplitTitleCode(rest)
		if title == "" {
			title = sharelink.TitleFromURL(link)
		}
		sl, reason := makeShareLink(title, "", link, passcode, "", "")
		if reason != "" {
			skips = append(skips, shareSkip{Line: i + 1, Reason: reason, Raw: sharelink.Trim(line)})
			continue
		}
		out = append(out, sl)
	}
	return out, skips
}

func makeShareLink(title, author, rawURL, passcode, sizeText, note string) (store.ShareLink, string) {
	u := strings.TrimSpace(rawURL)
	if u == "" {
		return store.ShareLink{}, "缺少分享链接"
	}
	parsed, err := url.Parse(u)
	if err != nil || parsed.Host == "" {
		return store.ShareLink{}, "链接格式不对"
	}
	host := strings.ToLower(parsed.Host)
	// 手工导入也是「能收的都收」：认得出网盘就存，存不了转存的照样留着，
	// 卡片上会给链接和提取码，用户自己复制去保存。
	drive := sharelink.DriveOf(u)
	if drive == "" {
		return store.ShareLink{}, "这个链接不像网盘分享：" + host
	}
	if title == "" {
		title = "未命名分享"
	}
	return store.ShareLink{
		Title:     sharelink.Trim(title),
		Author:    sharelink.Trim(author),
		URL:       u,
		Passcode:  strings.TrimSpace(passcode),
		DriveType: drive,
		SizeText:  sharelink.Trim(sizeText),
		Note:      sharelink.Trim(note),
	}, ""
}

func (s *Server) handleShareImport(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Text  string    `json:"text"`
		Items []shareIn `json:"items"`
		// Kind 是整份清单的默认分类（书 / 影视 / 音乐），单条里的 kind 优先
		Kind string `json:"kind"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeErr(w, r, http.StatusBadRequest, "BAD_REQUEST", "请求体格式错误")
		return
	}
	text := in.Text
	if len(in.Items) > 0 {
		b, _ := json.Marshal(in.Items)
		text = string(b)
	}
	items, skips := parseShareText(text)
	defKind := store.NormalizeKind(in.Kind)
	for i := range items {
		if items[i].Kind == "" {
			items[i].Kind = defKind
		}
	}
	if len(items) == 0 && len(skips) == 0 {
		writeErr(w, r, http.StatusBadRequest, "EMPTY", "没有可导入的内容")
		return
	}
	if len(items) > shareImportMax {
		items = items[:shareImportMax]
	}
	n, err := s.st.UpsertShares(r.Context(), items)
	if err != nil {
		writeErr(w, r, http.StatusInternalServerError, "DB_ERROR", "写入分享库失败")
		return
	}
	total, _ := s.st.CountShares(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{
		"imported": n,
		"skipped":  len(skips),
		"errors":   skips,
		"total":    total,
	})
}

func (s *Server) handleShareList(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query().Get("q")
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	rows, err := s.st.ListShares(r.Context(), q, limit, offset)
	if err != nil {
		writeErr(w, r, http.StatusInternalServerError, "DB_ERROR", "读取分享库失败")
		return
	}
	total, _ := s.st.CountSharesByQuery(r.Context(), q)
	out := make([]map[string]any, 0, len(rows))
	for _, it := range rows {
		out = append(out, map[string]any{
			"id": it.ID, "title": it.Title, "author": it.Author, "url": it.URL,
			"passcode": it.Passcode, "driveType": it.DriveType, "size": it.SizeText,
			"note": it.Note, "origin": it.Origin, "kind": it.Kind, "createdAt": it.CreatedAt.Unix(),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items": out, "total": total, "offset": offset, "limit": len(out),
	})
}

// handleShareUpdate 让分享库里的条目能改标题/作者/提取码/备注：
// 抓来的频道消息经常标题是乱的，不能每次都删了重导。
func (s *Server) handleShareUpdate(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var in struct {
		Title    *string `json:"title"`
		Author   *string `json:"author"`
		Passcode *string `json:"passcode"`
		Note     *string `json:"note"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeErr(w, r, http.StatusBadRequest, "BAD_REQUEST", "请求体格式错误")
		return
	}
	// 只传了哪项就改哪项：其余从现值兜底，避免「只改标题」把提取码清空
	cur, ok, err := s.st.GetShare(r.Context(), id)
	if err != nil {
		writeErr(w, r, http.StatusInternalServerError, "DB_ERROR", "读取分享库失败")
		return
	}
	if !ok {
		writeErr(w, r, http.StatusNotFound, "NOT_FOUND", "这条分享不存在")
		return
	}
	title, author, passcode, note := cur.Title, cur.Author, cur.Passcode, cur.Note
	if in.Title != nil {
		title = *in.Title
	}
	if in.Author != nil {
		author = *in.Author
	}
	if in.Passcode != nil {
		passcode = *in.Passcode
	}
	if in.Note != nil {
		note = *in.Note
	}
	if strings.TrimSpace(title) == "" {
		writeErr(w, r, http.StatusBadRequest, "BAD_REQUEST", "标题不能是空的")
		return
	}
	if err := s.st.UpdateShareFields(r.Context(), id, title, author, passcode, note); err != nil {
		writeErr(w, r, http.StatusNotFound, "NOT_FOUND", "这条分享不存在")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id})
}

func (s *Server) handleShareDelete(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err := s.st.DeleteShare(r.Context(), id); err != nil {
		writeErr(w, r, http.StatusNotFound, "NOT_FOUND", "这条分享不存在")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
