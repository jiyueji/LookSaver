package api

// Telegram 频道抓取的管理接口。定位：给「网盘分享库」提供自动进料口。
//
// 只登记公开频道名，抓的是 t.me/s/<channel> 预览页，不需要 api_id/api_hash。
// 私密频道抓不到——这一条必须明确告知，不能让用户以为是自己配错了。

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jiyueji/LookSaver/internal/sharelink"
	"github.com/jiyueji/LookSaver/internal/store"
	"github.com/jiyueji/LookSaver/internal/tgsrc"
	"github.com/jiyueji/LookSaver/internal/tgsync"
)

var tgChannelRe = regexp.MustCompile(`^[A-Za-z0-9_]{3,64}$`)

// normalizeChannel 把用户贴进来的各种写法归一成频道名：
// https://t.me/s/xxx、t.me/xxx、@xxx、xxx/ 都认。
func normalizeChannel(raw string) (string, string) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", "频道名为空"
	}
	for _, p := range []string{"https://", "http://"} {
		s = strings.TrimPrefix(s, p)
	}
	for _, p := range []string{"t.me/", "telegram.me/", "telegram.dog/"} {
		if strings.HasPrefix(strings.ToLower(s), p) {
			s = s[len(p):]
			break
		}
	}
	if strings.HasPrefix(strings.ToLower(s), "s/") {
		s = s[2:]
	}
	s = strings.TrimPrefix(s, "@")
	s = strings.Trim(s, "/ ")
	if i := strings.IndexAny(s, "?#"); i >= 0 {
		s = s[:i]
	}
	if strings.HasPrefix(s, "+") || strings.Contains(strings.ToLower(s), "joinchat") {
		return "", "这是邀请链接：网页预览只对公开频道开放，私密群/频道抓不到"
	}
	if !tgChannelRe.MatchString(s) {
		return "", "频道名不对：只能填公开频道的用户名（字母、数字、下划线，3–64 位）"
	}
	return s, ""
}

func (s *Server) tgRunner() (*tgsync.Runner, error) {
	c, err := s.tgHTTPClient()
	if err != nil {
		return nil, err
	}
	return &tgsync.Runner{St: s.st, Client: c, Base: s.cfg.TGBase}, nil
}

// tgHTTPClient 整个进程共用一个 HTTP 客户端。
//
// 代理地址不是建客户端时定死的：tgsrc.ClientFunc 每次建连前会现问一次
// （见 config.ProxyNow），所以用户中途开代理、换端口都不用重启进程。
// 客户端本身复用，连接池才能留住 keep-alive —— 每次同步新建一个客户端，
// 等于每次同步都重新握手，既慢又更容易被 t.me 掐。
func (s *Server) tgHTTPClient() (*http.Client, error) {
	s.tgClientMu.Lock()
	defer s.tgClientMu.Unlock()
	if s.tgClient != nil {
		return s.tgClient, nil
	}
	c, err := tgsrc.ClientFunc(s.cfg.TGProxyNow, 25*time.Second)
	if err != nil {
		return nil, err
	}
	s.tgClient = c
	return c, nil
}

func tgChannelJSON(c store.TGChannel) map[string]any {
	out := map[string]any{
		"id":         c.ID,
		"channel":    c.Channel,
		"note":       c.Note,
		"kind":       store.NormalizeChannelKind(c.Kind),
		"enabled":    c.Enabled,
		"lastPostId": c.LastPostID,
		"lastStatus": c.LastStatus,
		"lastFound":  c.LastFound,
		"createdAt":  c.CreatedAt.Unix(),
	}
	if !c.LastSyncAt.IsZero() {
		out["lastSyncAt"] = c.LastSyncAt.Unix()
	}
	return out
}

func (s *Server) handleTGChannelList(w http.ResponseWriter, r *http.Request) {
	rows, err := s.st.ListTGChannels(r.Context())
	if err != nil {
		writeErr(w, r, http.StatusInternalServerError, "DB_ERROR", "读取频道列表失败")
		return
	}
	items := make([]map[string]any, 0, len(rows))
	for _, c := range rows {
		items = append(items, tgChannelJSON(c))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items": items,
		// 让前端能提示「有没有配代理」，这是墙内失败最常见的原因
		"base":            s.cfg.TGBase,
		"proxyConfigured": strings.TrimSpace(s.cfg.TGProxyNow()) != "",
	})
}

// handleTGDiagnose 一次性回答「现在到底通不通、走的哪个代理」。
//
// 用户看到的同步失败往往只有一句「连不上」，分不清是代理没开、端口不对，
// 还是频道名写错。这里直接拿当前代理去打一次 t.me 首页，把耗时和错误原样带回去。
func (s *Server) handleTGDiagnose(w http.ResponseWriter, r *http.Request) {
	proxy := strings.TrimSpace(s.cfg.TGProxyNow())
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()

	out := map[string]any{
		"base":   s.cfg.TGBase,
		"proxy":  maskProxy(proxy),
		"viaProxy": proxy != "",
	}
	c, err := s.tgHTTPClient()
	if err != nil {
		out["ok"] = false
		out["error"] = err.Error()
		writeJSON(w, http.StatusOK, out)
		return
	}
	base := strings.TrimRight(s.cfg.TGBase, "/")
	if base == "" {
		base = tgsrc.DefaultBase
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/", nil)
	if err != nil {
		out["ok"] = false
		out["error"] = "地址不对"
		writeJSON(w, http.StatusOK, out)
		return
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36")
	start := time.Now()
	resp, err := c.Do(req)
	out["latencyMs"] = time.Since(start).Milliseconds()
	if err != nil {
		out["ok"] = false
		msg := err.Error()
		if ctx.Err() != nil {
			msg = "20 秒内没有响应"
		}
		out["error"] = msg
		if strings.Contains(msg, "proxyconnect") {
			out["hint"] = "代理端口连不上：确认代理软件在运行，端口和填写的一致"
		} else {
			out["hint"] = "直连不通：开代理，或在设置里填代理地址"
		}
		writeJSON(w, http.StatusOK, out)
		return
	}
	defer resp.Body.Close()
	out["ok"] = resp.StatusCode < 400
	out["status"] = resp.StatusCode
	if !out["ok"].(bool) {
		out["hint"] = "t.me 有响应但状态码不是 2xx"
	}
	writeJSON(w, http.StatusOK, out)
}

// maskProxy 藏掉代理地址里的账号密码，日志和页面都不该出现明文。
func maskProxy(p string) string {
	if p == "" {
		return ""
	}
	if i := strings.Index(p, "@"); i >= 0 {
		if j := strings.Index(p, "://"); j >= 0 && j < i {
			return p[:j+3] + "***@" + p[i+1:]
		}
		return "***@" + p[i+1:]
	}
	return p
}

func (s *Server) handleTGChannelAdd(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Channel string `json:"channel"`
		Note    string `json:"note"`
		Kind    string `json:"kind"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeErr(w, r, http.StatusBadRequest, "BAD_REQUEST", "请求体格式错误")
		return
	}
	name, reason := normalizeChannel(in.Channel)
	if name == "" {
		writeErr(w, r, http.StatusBadRequest, "BAD_CHANNEL", reason)
		return
	}
	c, err := s.st.UpsertTGChannel(r.Context(), name, in.Note, store.NormalizeChannelKind(in.Kind))
	if err != nil {
		writeErr(w, r, http.StatusInternalServerError, "DB_ERROR", "保存频道失败")
		return
	}
	// 新建时分类可能直接填成音乐/影视/综合：老数据（同频道抓过的）跟着改一遍，
	// 否则要等下一次全量重抓才生效。综合频道按每条标题重新判断。
	reshaped, _ := s.st.ApplyChannelKind(r.Context(), c.Channel, c.Kind)
	out := tgChannelJSON(c)
	out["retyped"] = reshaped
	writeJSON(w, http.StatusOK, out)
}

// handleTGChannelUpdate 编辑一个已登记的频道：频道名 / 备注 / 分类。
// 分类改了就把这个频道以前抓下来的分享一起改类型——用户改的是「这个频道发什么」，
// 不是「以后发什么」。
func (s *Server) handleTGChannelUpdate(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if id <= 0 {
		writeErr(w, r, http.StatusBadRequest, "BAD_REQUEST", "频道 id 不对")
		return
	}
	old, err := s.st.TGChannelByID(r.Context(), id)
	if err != nil {
		writeErr(w, r, http.StatusNotFound, "NOT_FOUND", "这个频道不在列表里")
		return
	}
	var in struct {
		Channel string `json:"channel"`
		Note    string `json:"note"`
		Kind    string `json:"kind"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeErr(w, r, http.StatusBadRequest, "BAD_REQUEST", "请求体格式错误")
		return
	}
	name := old.Channel
	if strings.TrimSpace(in.Channel) != "" {
		var reason string
		name, reason = normalizeChannel(in.Channel)
		if name == "" {
			writeErr(w, r, http.StatusBadRequest, "BAD_CHANNEL", reason)
			return
		}
	}
	kind := store.NormalizeChannelKind(in.Kind)
	c, err := s.st.UpdateTGChannel(r.Context(), id, name, in.Note, kind)
	if err != nil {
		writeErr(w, r, http.StatusInternalServerError, "DB_ERROR", "保存频道失败")
		return
	}
	// 改了频道名：老链接的 source 还挂在旧名下，这里一并迁过去，
	// 否则「来自 @xxx」会显示成一个已经不存在的频道。
	if name != old.Channel {
		_, _ = s.st.RenameShareSource(r.Context(), old.Channel, name)
	}
	reshaped, _ := s.st.ApplyChannelKind(r.Context(), c.Channel, c.Kind)
	out := tgChannelJSON(c)
	out["retyped"] = reshaped
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleTGChannelDelete(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err := s.st.DeleteTGChannel(r.Context(), id); err != nil {
		writeErr(w, r, http.StatusNotFound, "NOT_FOUND", "这个频道不在列表里")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleTGSync(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	ch, err := s.st.TGChannelByID(r.Context(), id)
	if err != nil {
		writeErr(w, r, http.StatusNotFound, "NOT_FOUND", "这个频道不在列表里")
		return
	}
	pages, _ := strconv.Atoi(r.URL.Query().Get("pages"))
	if pages <= 0 {
		pages = 2
	}
	if pages > 5 {
		pages = 5
	}
	// full=1 忽略游标从头抓：抽取规则修好之后要靠它把老帖子捞回来
	full := r.URL.Query().Get("full") == "1" || r.URL.Query().Get("full") == "true"

	runner, err := s.tgRunner()
	if err != nil {
		writeErr(w, r, http.StatusBadRequest, "PROXY_INVALID", err.Error())
		return
	}
	// 抓外部站点，必须有上限：不能让一个卡住的请求把浏览器挂在那里
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()

	rep, err := runner.Channel(ctx, ch, pages, full)
	if err != nil {
		status, code := tgErrToHTTP(err)
		writeJSON(w, status, map[string]any{
			"error": map[string]any{"code": code, "message": err.Error()},
			"data":  rep,
		})
		return
	}
	writeJSON(w, http.StatusOK, rep)
}

func (s *Server) handleTGSyncAll(w http.ResponseWriter, r *http.Request) {
	pages, _ := strconv.Atoi(r.URL.Query().Get("pages"))
	if pages <= 0 {
		pages = 1
	}
	if pages > 3 {
		pages = 3
	}
	runner, err := s.tgRunner()
	if err != nil {
		writeErr(w, r, http.StatusBadRequest, "PROXY_INVALID", err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 120*time.Second)
	defer cancel()

	reports := runner.All(ctx, pages)
	total := 0
	for _, rep := range reports {
		total += rep.Imported
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": reports, "imported": total})
}

// ---- 频道内关键词搜索（找书页每次搜索都会走这里）----

const (
	// 同一个「频道+关键词」在 TTL 内复用结果：用户连着敲字搜索时，
	// 不该把 t.me 打成限流。
	tgSearchCacheTTL   = 5 * time.Minute
	tgSearchPerChannel = 7 * time.Second
	tgSearchWorkers    = 4
)

type tgCacheItem struct {
	links []store.ShareLink
	at    time.Time
}

// tgChannelHit 是一个频道这轮搜索的结果，给前端「频道 3/5」那块用。
// 以前搜索只统计书源和影音源，频道是隐形的：用户搜不到东西时，
// 根本不知道频道到底查过没有、是没命中还是连不上。
type tgChannelHit struct {
	Channel string `json:"channel"`
	Kind    string `json:"kind"`
	OK      bool   `json:"ok"`
	Found   int    `json:"found"`
	Error   string `json:"error,omitempty"`
	Cached  bool   `json:"cached,omitempty"`
}

// tgCache 是进程内的搜索结果缓存。不落库：它只是「刚搜过这个关键词」的备忘录。
type tgCache struct {
	mu    sync.Mutex
	items map[string]tgCacheItem
}

func newTGCache() *tgCache {
	return &tgCache{items: make(map[string]tgCacheItem, 64)}
}

func (c *tgCache) get(k string) ([]store.ShareLink, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	it, ok := c.items[k]
	if !ok {
		return nil, false
	}
	if time.Since(it.at) > tgSearchCacheTTL {
		delete(c.items, k)
		return nil, false
	}
	return it.links, true
}

func (c *tgCache) put(k string, ls []store.ShareLink) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.items) > 512 { // 没有清理任务，超了就整表丢掉重建，简单
		c.items = make(map[string]tgCacheItem, 64)
	}
	c.items[k] = tgCacheItem{links: ls, at: time.Now()}
}

func tgSearchKey(channel, query string) string {
	return channel + "\x00" + strings.ToLower(strings.TrimSpace(query))
}

// tgSearchShares 在所有已启用频道里按关键词搜一遍，命中的分享入库后返回。
//
// 这是「在频道里搜书」的核心：t.me 的 ?q= 是服务端全文搜索，能命中很久以前的
// 老帖，所以不用先把整个频道抓下来。并发 4 个频道、单个频道 7s 超时，
// 任何一个频道失败都不影响其它频道。
func (s *Server) tgSearchShares(ctx context.Context, query string) ([]store.ShareLink, []tgChannelHit) {
	if s.tgCache == nil || strings.TrimSpace(query) == "" {
		return nil, nil
	}
	runner, err := s.tgRunner()
	if err != nil {
		return nil, nil
	}
	chans, err := s.st.EnabledTGChannels(ctx)
	if err != nil || len(chans) == 0 {
		return nil, nil
	}

	var (
		mu   sync.Mutex
		seen = make(map[string]bool, 32)
		out  = make([]store.ShareLink, 0, 32)
		hits = make([]tgChannelHit, 0, len(chans))
		wg   sync.WaitGroup
	)
	add := func(ls []store.ShareLink) {
		mu.Lock()
		defer mu.Unlock()
		for _, l := range ls {
			if seen[l.URL] {
				continue
			}
			seen[l.URL] = true
			out = append(out, l)
		}
	}
	addHit := func(h tgChannelHit) {
		mu.Lock()
		hits = append(hits, h)
		mu.Unlock()
	}
	sem := make(chan struct{}, tgSearchWorkers)
	for _, ch := range chans {
		ch := ch
		if ls, ok := s.tgCache.get(tgSearchKey(ch.Channel, query)); ok {
			add(ls)
			addHit(tgChannelHit{Channel: ch.Channel, Kind: ch.Kind, OK: true, Found: len(ls), Cached: true})
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				return
			}
			defer func() { <-sem }()
			sctx, cancel := context.WithTimeout(ctx, tgSearchPerChannel)
			defer cancel()
			rep, links, err := runner.SearchChannel(sctx, ch, query, 1)
			if err != nil {
				addHit(tgChannelHit{Channel: ch.Channel, Kind: ch.Kind, Error: tgsync.Friendly(err)})
				return
			}
			if len(links) == 0 {
				addHit(tgChannelHit{Channel: ch.Channel, Kind: ch.Kind, OK: true})
				return
			}
			s.tgCache.put(tgSearchKey(ch.Channel, query), links)
			add(links)
			addHit(tgChannelHit{Channel: ch.Channel, Kind: ch.Kind, OK: true, Found: rep.Found})
		}()
	}
	wg.Wait()
	return out, hits
}

// handleTGSearch 手动在频道里搜一次，返回逐频道结果 + 命中链接。
// 找书页自动走 tgSearchShares，这个接口主要用于排查「那个频道到底有没有这本书」。
func (s *Server) handleTGSearch(w http.ResponseWriter, r *http.Request) {
	q := sharelink.NormalizeQuery(r.URL.Query().Get("q"))
	if q == "" {
		writeErr(w, r, http.StatusBadRequest, "BAD_REQUEST", "缺少搜索关键词")
		return
	}
	if len([]rune(q)) > 60 {
		q = string([]rune(q)[:60])
	}
	pages, _ := strconv.Atoi(r.URL.Query().Get("pages"))
	if pages <= 0 {
		pages = 2
	}
	if pages > 5 {
		pages = 5
	}
	runner, err := s.tgRunner()
	if err != nil {
		writeErr(w, r, http.StatusBadRequest, "PROXY_INVALID", err.Error())
		return
	}
	chans, err := s.st.EnabledTGChannels(r.Context())
	if err != nil {
		writeErr(w, r, http.StatusInternalServerError, "DB_ERROR", "读取频道列表失败")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()

	var (
		mu      sync.Mutex
		wg      sync.WaitGroup
		reports = make([]tgsync.Report, 0, len(chans))
		links   = make([]store.ShareLink, 0, 32)
		seen    = make(map[string]bool, 32)
	)
	sem := make(chan struct{}, tgSearchWorkers)
	for _, ch := range chans {
		ch := ch
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			rep, got, err := runner.SearchChannel(ctx, ch, q, pages)
			if err != nil {
				rep.Errors = append(rep.Errors, tgsync.Friendly(err))
			}
			mu.Lock()
			defer mu.Unlock()
			reports = append(reports, rep)
			for _, l := range got {
				if seen[l.URL] {
					continue
				}
				seen[l.URL] = true
				links = append(links, l)
			}
		}()
	}
	wg.Wait()
	writeJSON(w, http.StatusOK, map[string]any{
		"query": q,
		"items": reports,
		"links": links,
		"found": len(links),
	})
}

// tgErrToHTTP 把「用户能自救」和「得去改配置」的错误分开。
func tgErrToHTTP(err error) (int, string) {
	s := err.Error()
	switch {
	case errors.Is(err, tgsync.ErrBusy):
		return http.StatusConflict, "SYNC_BUSY"
	case errors.Is(err, tgsrc.ErrChannelNotFound):
		return http.StatusNotFound, "CHANNEL_UNAVAILABLE"
	case errors.Is(err, tgsrc.ErrNoPreview):
		return http.StatusBadRequest, "NO_PREVIEW"
	case strings.Contains(s, "连不上"), strings.Contains(s, "timeout"), strings.Contains(s, "proxyconnect"):
		return http.StatusBadGateway, "TG_UNREACHABLE"
	}
	return http.StatusInternalServerError, "SYNC_FAILED"
}
