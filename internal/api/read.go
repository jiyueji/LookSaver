package api

// 阅读链路：目录、正文、书架、进度。
//
// 三个设计取舍：
// 1. **目录和正文都缓存到 SQLite**，按 book_sources 隔离。站点慢/被墙时，已读过的书仍然能读。
// 2. **正文返回纯文本段落**，不把原始 HTML 丢给前端——站点里全是他家广告和推广链接。
// 3. 抓取失败不写缓存，避免把"验证页"固化下来变成永久内容。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jiyueji/LookSaver/internal/source/legado"
	"github.com/jiyueji/LookSaver/internal/store"
)

const (
	tocTimeout     = 30 * time.Second
	chapterTimeout = 20 * time.Second
	maxChapters    = 5000    // 超过这个数几乎必然是规则选到了整页链接
	maxContentSize = 1 << 20 // 单章正文上限 1MB，防止把巨型页面塞进库
)

type tocChapter struct {
	Idx    int    `json:"idx"`
	Title  string `json:"title"`
	Volume string `json:"volume,omitempty"`
}

type tocResponse struct {
	BookSourceID int64        `json:"bookSourceId"`
	BookID       int64        `json:"bookId"`
	Title        string       `json:"title"`
	Author       string       `json:"author,omitempty"`
	Cover        string       `json:"cover,omitempty"`
	Intro        string       `json:"intro,omitempty"`
	Latest       string       `json:"latestChapter,omitempty"`
	Chapters     []tocChapter `json:"chapters"`
	Cached       bool         `json:"cached"`
	// Stale 表示这份目录不是刚抓的，而是「传入的地址已经失效，用历史记录兜底」。
	// 前端据此提示用户「源站地址可能变了」，而不是把这本书当成打不开。
	Stale     bool  `json:"stale,omitempty"`
	ElapsedMS int64 `json:"elapsedMs"`
}

// handleTOC 取目录：默认先看缓存，命中就直出；否则抓详情页 + 目录页并落库。
func (s *Server) handleTOC(w http.ResponseWriter, r *http.Request) {
	sourceID, ok := pathID(w, r)
	if !ok {
		return
	}
	bookURL := strings.TrimSpace(r.URL.Query().Get("url"))
	bsParam, _ := strconv.ParseInt(r.URL.Query().Get("bsid"), 10, 64)
	refresh := r.URL.Query().Get("refresh") == "1"
	start := time.Now()

	// 只给 bsid 也能开：书架里的书不用记着原始地址
	if bookURL == "" && bsParam > 0 {
		ref, err := s.st.GetBookSourceRef(r.Context(), bsParam)
		if err != nil {
			writeErr(w, r, http.StatusNotFound, "NOT_FOUND", "这本书的来源记录不存在")
			return
		}
		bookURL = ref.BookURL
		if !refresh {
			if resp, ok := s.loadCachedTOC(r.Context(), bsParam); ok {
				applyTitleHint(&resp, r)
				resp.ElapsedMS = time.Since(start).Milliseconds()
				writeJSON(w, http.StatusOK, resp)
				return
			}
		}
	}
	if bookURL == "" {
		writeErr(w, r, http.StatusBadRequest, "BAD_REQUEST", "缺少书籍地址 url")
		return
	}

	// 1. 缓存：同一 (源, 书籍地址) 已经有目录就直接用
	if !refresh {
		if bsID, _, err := s.st.LookupBookSource(r.Context(), sourceID, bookURL); err == nil {
			if resp, ok := s.loadCachedTOC(r.Context(), bsID); ok {
				applyTitleHint(&resp, r)
				resp.ElapsedMS = time.Since(start).Milliseconds()
				writeJSON(w, http.StatusOK, resp)
				return
			}
		}
	}

	// 2. 抓取
	name, _, config, err := s.st.GetSourceConfig(r.Context(), sourceID)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, r, http.StatusNotFound, "NOT_FOUND", "书源不存在")
		return
	}
	if err != nil {
		writeErr(w, r, http.StatusInternalServerError, "DB_ERROR", "读取书源失败")
		return
	}
	src, perr := legado.ParseEntry(json.RawMessage(config))
	if perr != nil {
		writeErr(w, r, http.StatusBadRequest, "BAD_SOURCE", "书源配置无法解析："+perr.Error())
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), tocTimeout)
	defer cancel()

	engine := s.engine()
	detail, err := engine.BookInfo(ctx, &src, bookURL)
	if err != nil {
		slog.Debug("取详情失败", "source", name, "url", bookURL, "err", err)
		// 站点换域名 / 书源改站 / 页面改版都会让老地址失效。书架里存的就是当初的地址，
		// 这时候不该把书判死刑：能查到历史记录就直接用上次抓好的目录。
		if resp, ok := s.staleTOC(r.Context(), sourceID, bsParam, bookURL); ok {
			applyTitleHint(&resp, r)
			resp.ElapsedMS = time.Since(start).Milliseconds()
			writeJSON(w, http.StatusOK, resp)
			return
		}
		writeErr(w, r, http.StatusBadGateway, "FETCH_FAILED", "打开书籍页失败："+err.Error())
		return
	}
	chapters, err := engine.Toc(ctx, &src, detail.TocURL)
	if err != nil {
		if resp, ok := s.staleTOC(r.Context(), sourceID, bsParam, bookURL); ok {
			applyTitleHint(&resp, r)
			resp.ElapsedMS = time.Since(start).Milliseconds()
			writeJSON(w, http.StatusOK, resp)
			return
		}
		writeErr(w, r, http.StatusBadGateway, "TOC_FAILED", "读取目录失败："+err.Error())
		return
	}
	if len(chapters) == 0 {
		if resp, ok := s.staleTOC(r.Context(), sourceID, bsParam, bookURL); ok {
			applyTitleHint(&resp, r)
			resp.ElapsedMS = time.Since(start).Milliseconds()
			writeJSON(w, http.StatusOK, resp)
			return
		}
		writeErr(w, r, http.StatusBadGateway, "TOC_EMPTY", "目录是空的，通常是站点改版导致目录规则失配")
		return
	}
	truncated := false
	if len(chapters) > maxChapters {
		chapters = chapters[:maxChapters]
		truncated = true
	}

	title := firstNonEmpty(detail.Name, r.URL.Query().Get("title"), "未命名")
	author := firstNonEmpty(detail.Author, r.URL.Query().Get("author"))

	bsID, bookID, err := s.st.UpsertBookSource(ctx, sourceID, bookURL, title, author,
		detail.CoverURL, detail.Intro, detail.LastChapter, len(chapters))
	if err != nil {
		writeErr(w, r, http.StatusInternalServerError, "DB_ERROR", "写入书籍记录失败")
		return
	}

	rows := make([]store.ChapterRow, 0, len(chapters))
	out := make([]tocChapter, 0, len(chapters))
	for i, ch := range chapters {
		idx := i + 1
		rows = append(rows, store.ChapterRow{Idx: idx, Title: ch.Name, URL: ch.URL})
		out = append(out, tocChapter{Idx: idx, Title: ch.Name})
	}
	if err := s.st.SaveChapters(ctx, bsID, rows); err != nil {
		writeErr(w, r, http.StatusInternalServerError, "DB_ERROR", "写入目录失败")
		return
	}

	resp := tocResponse{
		BookSourceID: bsID,
		BookID:       bookID,
		Title:        title,
		Author:       author,
		Cover:        detail.CoverURL,
		Intro:        detail.Intro,
		Latest:       detail.LastChapter,
		Chapters:     out,
		ElapsedMS:    time.Since(start).Milliseconds(),
	}
	if truncated {
		// 目录过长只取前 N 章，明确告知前端，别让用户以为丢了章节
		w.Header().Set("X-Toc-Truncated", "1")
	}
	writeJSON(w, http.StatusOK, resp)
}

// applyTitleHint 缓存里的书名是建档时抓的，若当时源站详情页规则失配就会留下「未命名」。
// 客户端的 title 参数是用户搜索时看到的名字，比「未命名」可信，用它兜住。
func applyTitleHint(resp *tocResponse, r *http.Request) {
	hint := strings.TrimSpace(r.URL.Query().Get("title"))
	if hint == "" {
		return
	}
	if resp.Title == "" || resp.Title == "未命名" {
		resp.Title = hint
	}
}

// bookErr 带 HTTP 语义。ensureBookRecord 会被「搜索页直接下载」这类新入口复用，
// 调用方需要在写响应前就知道该回 400 还是 502，所以错误里带状态码。
type bookErr struct {
	status int
	code   string
	msg    string
}

func (e *bookErr) Error() string { return e.msg }

func bookErrOf(status int, code, msg string) error {
	return &bookErr{status: status, code: code, msg: msg}
}

// ensureBookRecord 保证 (sourceID, bookURL) 这本书在库里有目录记录，返回可用的 ref。
//
// 阅读页走 handleTOC 时本来就会建档，但从搜索结果直接点「下载」不该强迫用户
// 先打开一次阅读页——这条路径在这里补齐同样的动作：抓详情 → 抓目录 → 落库。
func (s *Server) ensureBookRecord(ctx context.Context, sourceID int64, bookURL, titleHint, authorHint string) (store.BookSourceRef, error) {
	var zero store.BookSourceRef
	bookURL = strings.TrimSpace(bookURL)
	if bookURL == "" {
		return zero, bookErrOf(http.StatusBadRequest, "NO_BOOK_URL", "这条来源没有给出书籍详情页地址")
	}

	// 已经有了就直出：重复抓一遍目录会白白打一次源站。
	// 但库里的书名可能是当年留下的「未命名」，而搜索页这次带了真实书名——
	// 只修占位值，然后把修好的记录读出来返回，别让任务列表继续显示「未命名」。
	if bsID, _, err := s.st.LookupBookSource(ctx, sourceID, bookURL); err == nil && bsID > 0 {
		if ref, err := s.st.GetBookSourceRef(ctx, bsID); err == nil && ref.ChapterCount > 0 {
			if hint := strings.TrimSpace(titleHint); hint != "" && isPlaceholderTitle(ref.Title) {
				if err := s.st.SetBookTitleIfPlaceholder(ctx, bsID, hint); err == nil {
					if fixed, err := s.st.GetBookSourceRef(ctx, bsID); err == nil {
						return fixed, nil
					}
				}
			}
			return ref, nil
		}
	}

	_, _, config, err := s.st.GetSourceConfig(ctx, sourceID)
	if errors.Is(err, store.ErrNotFound) {
		return zero, bookErrOf(http.StatusNotFound, "NOT_FOUND", "书源不存在")
	}
	if err != nil {
		return zero, bookErrOf(http.StatusInternalServerError, "DB_ERROR", "读取书源失败")
	}
	src, perr := legado.ParseEntry(json.RawMessage(config))
	if perr != nil {
		return zero, bookErrOf(http.StatusBadRequest, "BAD_SOURCE", "书源配置无法解析："+perr.Error())
	}

	engine := s.engine()
	detail, err := engine.BookInfo(ctx, &src, bookURL)
	if err != nil {
		return zero, bookErrOf(http.StatusBadGateway, "FETCH_FAILED", "打开书籍页失败："+err.Error())
	}
	chapters, err := engine.Toc(ctx, &src, detail.TocURL)
	if err != nil {
		return zero, bookErrOf(http.StatusBadGateway, "TOC_FAILED", "读取目录失败："+err.Error())
	}
	if len(chapters) == 0 {
		return zero, bookErrOf(http.StatusBadGateway, "TOC_EMPTY", "目录是空的，通常是站点改版导致目录规则失配")
	}
	if len(chapters) > maxChapters {
		chapters = chapters[:maxChapters]
	}

	title := firstNonEmpty(detail.Name, titleHint, "未命名")
	author := firstNonEmpty(detail.Author, authorHint)
	bsID, _, err := s.st.UpsertBookSource(ctx, sourceID, bookURL, title, author,
		detail.CoverURL, detail.Intro, detail.LastChapter, len(chapters))
	if err != nil {
		return zero, bookErrOf(http.StatusInternalServerError, "DB_ERROR", "写入书籍记录失败")
	}

	rows := make([]store.ChapterRow, 0, len(chapters))
	for i, ch := range chapters {
		rows = append(rows, store.ChapterRow{Idx: i + 1, Title: ch.Name, URL: ch.URL})
	}
	if err := s.st.SaveChapters(ctx, bsID, rows); err != nil {
		return zero, bookErrOf(http.StatusInternalServerError, "DB_ERROR", "写入目录失败")
	}
	return s.st.GetBookSourceRef(ctx, bsID)
}

// staleTOC 在「传入地址已经抓不到」时兜底：优先用调用方给的 bsid，
// 否则按 (源, 老地址) 反查历史记录，能查到就把上次抓好的目录直接给出来。
// 只有目录是真的抓不到时才走这里——站点改版、换域名、书源换了站点都会命中。
func (s *Server) staleTOC(ctx context.Context, sourceID, bsID int64, bookURL string) (tocResponse, bool) {
	if bsID <= 0 {
		id, _, err := s.st.LookupBookSource(ctx, sourceID, bookURL)
		if err != nil {
			return tocResponse{}, false
		}
		bsID = id
	}
	resp, ok := s.loadCachedTOC(ctx, bsID)
	if !ok || len(resp.Chapters) == 0 {
		return tocResponse{}, false
	}
	resp.Stale = true
	slog.Info("目录改用历史记录兜底", "bs", bsID, "url", bookURL)
	return resp, true
}

func (s *Server) loadCachedTOC(ctx context.Context, bsID int64) (tocResponse, bool) {
	ref, err := s.st.GetBookSourceRef(ctx, bsID)
	if err != nil {
		return tocResponse{}, false
	}
	rows, err := s.st.ListChapters(ctx, bsID)
	if err != nil || len(rows) == 0 {
		return tocResponse{}, false
	}
	// 老解析器对「章节地址里夹 {$.字段} 占位」的规则给不出地址，缓存下来就是整本空 URL，
	// 正文永远读不出来。超过一半章节没地址就别信这份缓存，让调用方重新抓一次覆盖它。
	empty := 0
	for _, c := range rows {
		if strings.TrimSpace(c.URL) == "" {
			empty++
		}
	}
	if empty*2 > len(rows) {
		return tocResponse{}, false
	}
	out := make([]tocChapter, 0, len(rows))
	for _, c := range rows {
		out = append(out, tocChapter{Idx: c.Idx, Title: c.Title, Volume: c.Volume})
	}
	return tocResponse{
		BookSourceID: bsID,
		BookID:       ref.BookID,
		Title:        ref.Title,
		Author:       ref.Author,
		Cover:        ref.Cover,
		Intro:        ref.Intro,
		Latest:       ref.LatestChapter,
		Chapters:     out,
		Cached:       true,
	}, true
}

type chapterResponse struct {
	BookSourceID int64  `json:"bookSourceId"`
	Idx          int    `json:"idx"`
	RequestedIdx int    `json:"requestedIdx,omitempty"`
	Title        string `json:"title"`
	Content      string `json:"content"`
	Prev         int    `json:"prev"`
	Next         int    `json:"next"`
	Total        int    `json:"total"`
	Cached       bool   `json:"cached"`
	ElapsedMS    int64  `json:"elapsedMs"`
	// 目标章抓不到时自动向后跳，这里把「跳过了哪些章、为什么」带回前端
	// 让阅读器能明说一句，而不是让用户对着空白页猜。
	Skipped []skipNote `json:"skipped,omitempty"`
	Notice  string     `json:"notice,omitempty"`
}

type skipNote struct {
	Idx    int    `json:"idx"`
	Title  string `json:"title"`
	Reason string `json:"reason"`
}

// maxChapterSkip 一章抓不到时最多再往后试几章。
// 实测盗版站的「开头几章缺失」很常见（《诡秘之主》就是第 1–4 章全 404、第 5 章才正常），
// 所以给到 8 章；配合 perChapterTimeout，站点整体超时时也不会真的拖 8 × 8 秒。
const maxChapterSkip = 8

// perChapterTimeout 单次抓取的上限。整章循环共用 chapterTimeout，这里再收一层，
// 保证「前面几章都 404」时还有时间试下一章。
const perChapterTimeout = 8 * time.Second

// handleChapter 取单章正文：缓存优先，未命中才回源抓取。
func (s *Server) handleChapter(w http.ResponseWriter, r *http.Request) {
	sourceID, ok := pathID(w, r)
	if !ok {
		return
	}
	idx, err := strconv.Atoi(r.PathValue("idx"))
	if err != nil || idx <= 0 {
		writeErr(w, r, http.StatusBadRequest, "BAD_REQUEST", "章节序号不合法")
		return
	}
	bsID, _ := strconv.ParseInt(r.URL.Query().Get("bsid"), 10, 64)
	if bsID <= 0 {
		writeErr(w, r, http.StatusBadRequest, "BAD_REQUEST", "缺少 bookSourceId（bsid）")
		return
	}
	refresh := r.URL.Query().Get("refresh") == "1"
	start := time.Now()

	ref, err := s.st.GetBookSourceRef(r.Context(), bsID)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, r, http.StatusNotFound, "NOT_FOUND", "这本书在该源下没有目录记录，请先取目录")
		return
	}
	if err != nil {
		writeErr(w, r, http.StatusInternalServerError, "DB_ERROR", "读取书籍记录失败")
		return
	}
	if ref.SourceID != sourceID {
		writeErr(w, r, http.StatusBadRequest, "BAD_REQUEST", "bookSourceId 与书源不匹配")
		return
	}

	ch, err := s.st.GetChapter(r.Context(), bsID, idx)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, r, http.StatusNotFound, "NOT_FOUND", "章节不存在")
		return
	}
	if err != nil {
		writeErr(w, r, http.StatusInternalServerError, "DB_ERROR", "读取章节失败")
		return
	}

	total := ref.ChapterCount
	resp := chapterResponse{
		BookSourceID: bsID, Idx: idx, Title: ch.Title, Total: total,
		Prev: maxInt(0, idx-1), Next: nextInt(idx, total),
	}

	if !refresh {
		if content, hit, err := s.st.GetChapterContent(r.Context(), bsID, idx); err == nil && hit {
			resp.Content = content
			resp.Cached = true
			resp.ElapsedMS = time.Since(start).Milliseconds()
			writeJSON(w, http.StatusOK, resp)
			return
		}
	}

	_, _, config, err := s.st.GetSourceConfig(r.Context(), sourceID)
	if err != nil {
		writeErr(w, r, http.StatusInternalServerError, "DB_ERROR", "读取书源失败")
		return
	}
	src, perr := legado.ParseEntry(json.RawMessage(config))
	if perr != nil {
		writeErr(w, r, http.StatusBadRequest, "BAD_SOURCE", "书源配置无法解析："+perr.Error())
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), chapterTimeout)
	defer cancel()

	engine := s.engine()

	// 从请求的这一章开始，抓不到就往后再试。几个真实场景：
	// - 首章是「版权声明 / 站点公告」，规则抓回来是空的；
	// - 站点中间漏章，URL 直接 404；
	// - 换源缝合前，某些章节地址已经失效。
	// 全部失败时把每一章的原因带出去，别只报一句「抓取失败」。
	var skipped []skipNote
	lastCode, lastMsg := "EMPTY_CONTENT", "正文是空的，可能是站点改版或规则失配"
	content := ""
	actualIdx := idx
	actualTitle := ch.Title
	got := false

	for attempt := 0; attempt < maxChapterSkip; attempt++ {
		try := idx + attempt
		if total > 0 && try > total {
			break
		}
		target, err := s.st.GetChapter(r.Context(), bsID, try)
		if errors.Is(err, store.ErrNotFound) {
			break
		}
		if err != nil {
			writeErr(w, r, http.StatusInternalServerError, "DB_ERROR", "读取章节失败")
			return
		}
		if ctx.Err() != nil {
			break
		}

		chCtx, chCancel := context.WithTimeout(ctx, perChapterTimeout)
		text, cerr := engine.Content(chCtx, &src, target.URL)
		chCancel()
		if chCtx.Err() != nil && ctx.Err() != nil {
			// 总预算用尽，后面的章也不必再试
			break
		}

		if cerr == nil {
			text = cleanContent(text)
			if text != "" {
				content, actualIdx, actualTitle, got = text, try, target.Title, true
				break
			}
			cerr = nil
			lastCode, lastMsg = "EMPTY_CONTENT", "正文是空的，可能是站点改版或规则失配"
			skipped = append(skipped, skipNote{Idx: try, Title: target.Title, Reason: "正文为空"})
			continue
		}

		lastCode = "FETCH_FAILED"
		lastMsg = "抓取正文失败：" + cerr.Error()
		skipped = append(skipped, skipNote{Idx: try, Title: target.Title, Reason: cerr.Error()})
	}

	if !got {
		// 把尝试过的章节串成一句，用户能立刻判断是「站点漏章」还是「整本源都坏了」
		msg := lastMsg
		if len(skipped) > 1 {
			parts := make([]string, 0, len(skipped))
			for _, s := range skipped {
				parts = append(parts, fmt.Sprintf("第 %d 章 %s", s.Idx, s.Reason))
			}
			msg = "连续 " + strconv.Itoa(len(skipped)) + " 章都抓不到（" + strings.Join(parts, "；") + "）"
		}
		writeErr(w, r, http.StatusBadGateway, lastCode, msg)
		return
	}

	if len(content) > maxContentSize {
		content = content[:maxContentSize]
		// 别把 UTF-8 字符切一半
		for len(content) > 0 && !utf8.ValidString(content) {
			content = content[:len(content)-1]
		}
	}
	if err := s.st.SaveChapterContent(r.Context(), bsID, actualIdx, content); err != nil {
		slog.Warn("正文缓存写入失败", "bsid", bsID, "idx", actualIdx, "err", err)
	}

	resp.Content = content
	resp.Idx = actualIdx
	resp.Title = actualTitle
	resp.Prev = maxInt(0, actualIdx-1)
	resp.Next = nextInt(actualIdx, total)
	if actualIdx != idx {
		resp.RequestedIdx = idx
		resp.Skipped = skipped
		resp.Notice = buildSkipNotice(idx, actualIdx, skipped)
	}
	resp.ElapsedMS = time.Since(start).Milliseconds()
	writeJSON(w, http.StatusOK, resp)
}

// buildSkipNotice 拼一句人话，前端直接展示在阅读器顶部。
func buildSkipNotice(from, to int, skipped []skipNote) string {
	if len(skipped) == 0 {
		return fmt.Sprintf("第 %d 章没有内容，已跳到第 %d 章。", from, to)
	}
	if len(skipped) == 1 {
		return fmt.Sprintf("第 %d 章抓不到（%s），已跳到第 %d 章。", skipped[0].Idx, skipped[0].Reason, to)
	}
	first, last := skipped[0].Idx, skipped[len(skipped)-1].Idx
	return fmt.Sprintf("第 %d–%d 章连续抓不到，已跳到第 %d 章。", first, last, to)
}

// cleanContent 把正文规整成可直接渲染的段落：多空行压成两行，去首尾空白。
func cleanContent(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	blank := 0
	for _, ln := range lines {
		ln = strings.TrimSpace(ln)
		if ln == "" {
			blank++
			if blank > 1 {
				continue
			}
		} else {
			blank = 0
		}
		out = append(out, ln)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

type shelfAddReq struct {
	BookSourceID int64 `json:"bookSourceId"`
}

// handleShelfAdd 把一本书加入书架。书本身由 /toc 建档，这里只建书架关系。
func (s *Server) handleShelfAdd(w http.ResponseWriter, r *http.Request) {
	claims := ClaimsFrom(r.Context())
	var req shelfAddReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil || req.BookSourceID <= 0 {
		writeErr(w, r, http.StatusBadRequest, "BAD_REQUEST", "缺少 bookSourceId")
		return
	}
	ref, err := s.st.GetBookSourceRef(r.Context(), req.BookSourceID)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, r, http.StatusNotFound, "NOT_FOUND", "书籍记录不存在，请先取目录")
		return
	}
	if err != nil {
		writeErr(w, r, http.StatusInternalServerError, "DB_ERROR", "读取书籍失败")
		return
	}
	if err := s.st.AddShelf(r.Context(), claims.UserID, ref.BookID); err != nil {
		writeErr(w, r, http.StatusInternalServerError, "DB_ERROR", "加入书架失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"bookId": ref.BookID, "title": ref.Title})
}

func (s *Server) handleShelfList(w http.ResponseWriter, r *http.Request) {
	claims := ClaimsFrom(r.Context())
	items, err := s.st.ListShelf(r.Context(), claims.UserID)
	if err != nil {
		writeErr(w, r, http.StatusInternalServerError, "DB_ERROR", "读取书架失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
}

func (s *Server) handleShelfRemove(w http.ResponseWriter, r *http.Request) {
	claims := ClaimsFrom(r.Context())
	bookID, err := strconv.ParseInt(r.PathValue("bookId"), 10, 64)
	if err != nil || bookID <= 0 {
		writeErr(w, r, http.StatusBadRequest, "BAD_REQUEST", "书籍 ID 不合法")
		return
	}
	if err := s.st.RemoveShelf(r.Context(), claims.UserID, bookID); err != nil {
		writeErr(w, r, http.StatusInternalServerError, "DB_ERROR", "移出书架失败")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleProgressGet(w http.ResponseWriter, r *http.Request) {
	claims := ClaimsFrom(r.Context())
	bookID, err := strconv.ParseInt(r.PathValue("bookId"), 10, 64)
	if err != nil || bookID <= 0 {
		writeErr(w, r, http.StatusBadRequest, "BAD_REQUEST", "书籍 ID 不合法")
		return
	}
	bsID, idx, pct, err := s.st.GetProgress(r.Context(), claims.UserID, bookID)
	if err != nil {
		writeErr(w, r, http.StatusInternalServerError, "DB_ERROR", "读取进度失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"bookSourceId": bsID, "chapterIdx": idx, "scrollPct": pct})
}

type progressReq struct {
	BookSourceID int64   `json:"bookSourceId"`
	ChapterIdx   int     `json:"chapterIdx"`
	ScrollPct    float64 `json:"scrollPct"`
}

func (s *Server) handleProgressPut(w http.ResponseWriter, r *http.Request) {
	claims := ClaimsFrom(r.Context())
	bookID, err := strconv.ParseInt(r.PathValue("bookId"), 10, 64)
	if err != nil || bookID <= 0 {
		writeErr(w, r, http.StatusBadRequest, "BAD_REQUEST", "书籍 ID 不合法")
		return
	}
	var req progressReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil {
		writeErr(w, r, http.StatusBadRequest, "BAD_REQUEST", "请求体不是合法 JSON")
		return
	}
	if err := s.st.SaveProgress(r.Context(), claims.UserID, bookID, req.BookSourceID, req.ChapterIdx, req.ScrollPct); err != nil {
		writeErr(w, r, http.StatusInternalServerError, "DB_ERROR", "保存进度失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, r, http.StatusBadRequest, "BAD_REQUEST", "ID 不合法")
		return 0, false
	}
	return id, true
}

// isPlaceholderTitle 判断书名是否只是占位值，这种值值得被更可信的来源覆盖。
func isPlaceholderTitle(title string) bool {
	t := strings.TrimSpace(title)
	return t == "" || t == "未命名"
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// nextInt 返回下一章序号；已经是最后一章时返回 0（前端据此禁用按钮）。
func nextInt(idx, total int) int {
	if total > 0 && idx >= total {
		return 0
	}
	return idx + 1
}
