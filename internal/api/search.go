package api

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/jiyueji/LookSaver/internal/media"
	"github.com/jiyueji/LookSaver/internal/sharelink"
	"github.com/jiyueji/LookSaver/internal/source/legado"
	"github.com/jiyueji/LookSaver/internal/store"
)

const (
	// 单次搜索最多并行跑多少条源。首屏优先「快」：16 条源、8 并发刚好两轮，
	// 再多对结果增益很小，反而容易让慢源把整页拖到预算上限。
	searchMaxSources = 16
	// deep=1 时的源数量：用户主动要求「再挖深一点」，可以接受更长的等待
	searchDeepSources = 64
	searchWorkers     = 8
	// 单源 5s 没返回就先放弃；正常源通常 1s 内就有响应，慢源留给 deep 模式。
	searchPerSource = 5 * time.Second
	// 12s 是首屏预算：书源两轮 10s，再给频道/盘搜留 2s 收尾。
	// 仍找不到时用户会主动点「搜得更深」，而不是让普通搜索一直转圈。
	searchBudget = 12 * time.Second
)

// bookHit 是聚合后的一本书：同一本书在多个源出现时收拢成一条。
type bookHit struct {
	Key     string      `json:"key"`
	Title   string      `json:"title"`
	Author  string      `json:"author,omitempty"`
	Cover   string      `json:"cover,omitempty"`
	Intro   string      `json:"intro,omitempty"`
	Sources []sourceHit `json:"sources"`

	// 只有来自「网盘分享」类的源才带这两个字段：前端「转存网盘」按钮
	// 就是靠它决定能不能点。书源结果永远没有分享链接，所以按钮是灰的，
	// 而不是点开让用户自己去找链接。
	ShareURL string `json:"shareUrl,omitempty"`
	Passcode string `json:"passcode,omitempty"`
	// ShareOrigin 说明这条分享是手工贴的还是电报抓来的（tg / manual），
	// 找书页「网盘资源」和「电报频道」两个 tab 用它区分。
	ShareOrigin string `json:"shareOrigin,omitempty"`
	// Offers 是同一本书在各个网盘的分享链接（每个平台留一条）。
	// 卡片上只带一条主链接，但用户可能绑的是另一个盘的账号——弹窗里换账号时
	// 按平台自动换链接，比让他自己去分享库翻要合理。
	Offers []ShareOffer `json:"offers,omitempty"`
	// ShareKind 是这条分享自己的类型（book / tv / music …）。
	// 网盘分享没有书源，类型只能来自频道分类；前端据此把它算进
	// 「影视」「音乐」而不是「书籍」——搜「林志炫」把专辑当书就是缺了它。
	ShareKind string `json:"shareKind,omitempty"`
	// ShareSource 是抓这条分享的频道名（不带 @），卡片上写「来自 @xxx」。
	ShareSource string `json:"shareSource,omitempty"`
	// ShareDrives 是这条结果涉及的所有网盘类型（去重，顺序按链接出现先后）。
	// 卡片上要写「夸克 / 115 / 阿里」，只说一句「网盘」等于没说。
	ShareDrives []string `json:"shareDrives,omitempty"`
}

// ShareOffer 是某个网盘上这本书的一条分享链接。
type ShareOffer struct {
	DriveType string `json:"driveType"`
	URL       string `json:"url"`
	Passcode  string `json:"passcode,omitempty"`
	// CanTransfer 表示这个盘接了转存驱动。false 时前端不给「转存」，
	// 改成「复制链接」，用户自己去网盘保存——链接本身仍然有用。
	CanTransfer bool `json:"canTransfer"`
	// Source 是这条链接来自哪个频道（不带 @）；手工导入的为空。
	Source string `json:"source,omitempty"`
}

type sourceHit struct {
	SourceID      int64  `json:"sourceId"` // 阅读入口需要它去取目录
	SourceName    string `json:"sourceName"`
	LatestChapter string `json:"latestChapter,omitempty"`
	BookURL       string `json:"bookUrl,omitempty"`
}

type sourceResult struct {
	id    int64
	name  string
	books []legado.BookItem
	err   error
}

// handleSearch 并发查询多个 L1 书源，边出边推：每有一个源返回就推一次 partial。
// 客户端断开或总预算耗尽都会立刻收尾，不会让请求挂死。
//
// 影音结果也走这条流（事件 media），不再让前端发第二个请求：
// 搜索结果要合成一张列表，两个接口分头回来就得在前端拼，容易一前一后闪两次。
func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) {
	q := sharelink.NormalizeQuery(r.URL.Query().Get("q"))
	if q == "" {
		writeErr(w, r, http.StatusBadRequest, "BAD_REQUEST", "缺少搜索关键词")
		return
	}
	if len([]rune(q)) > 60 {
		q = string([]rune(q)[:60])
	}

	// t 决定这次搜哪条腿：all（默认，书源+分享）、legado（只跑书源）、
	// share（只查网盘分享库，本地索引秒回）、tg（只看电报抓来的分享）。
	// 前端二级 tab 直接用这个参数，避免「只想看网盘」还要等十几个书源超时。
	mode := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("t")))
	if mode == "" {
		mode = "all"
	}
	switch mode {
	case "all", "legado", "share", "tg":
	default:
		writeErr(w, r, http.StatusBadRequest, "BAD_REQUEST", "t 只能是 all / legado / share / tg")
		return
	}

	// strict=1 只留「标题里真有这个词」的结果。
	// 小站常把关键词塞进简介、标签、最新章节名里凑数，搜「三体」能翻出
	// 一堆《重生之我在三体当炮灰》，严格模式就是用来把这批噪声挡掉的。
	strict := false
	switch strings.ToLower(strings.TrimSpace(r.URL.Query().Get("strict"))) {
	case "1", "true", "yes":
		strict = true
	}
	needle := normalizeName(q)
	claims := ClaimsFrom(r.Context())

	// deep=1 是「就是找不到，再多跑一些」：源数翻四倍、预算放宽到 40 秒。
	// 默认不这么干——绝大多数搜索 12 秒内就该出结果，慢反而伤体验。
	deep := false
	switch strings.ToLower(strings.TrimSpace(r.URL.Query().Get("deep"))) {
	case "1", "true", "yes":
		deep = true
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, r, http.StatusInternalServerError, "NO_STREAM", "当前连接不支持流式响应")
		return
	}

	h := w.Header()
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	h.Set("Cache-Control", "no-cache")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no")

	start := time.Now()
	budget := searchBudget
	srcLimit := searchMaxSources
	if deep {
		budget = 40 * time.Second
		srcLimit = searchDeepSources
	}
	ctx, cancel := context.WithTimeout(r.Context(), budget)
	defer cancel()

	var sources []store.SearchSource
	srcPool := 0
	if mode == "all" || mode == "legado" {
		// 每轮把起点往后挪一批，让长尾源也有机会被搜到；
		// 出过结果的源已经在 SQL 排序里靠前，不会被轮转甩掉。
		offset := int(s.searchRotate.Add(int64(srcLimit)) - int64(srcLimit))
		var err error
		sources, srcPool, err = s.st.SearchSources(r.Context(), srcLimit, offset)
		if err != nil {
			writeEvent(w, "partial", map[string]any{"query": q, "stage": "error", "message": "读取书源失败"})
			writeEvent(w, "done", map[string]any{"query": q, "total": 0, "elapsedMs": time.Since(start).Milliseconds()})
			flusher.Flush()
			return
		}
	}

	// 网盘分享库是本地索引，没有网络开销：先查出来，结果可以立刻推给用户。
	var shares []store.ShareLink
	if mode == "all" || mode == "share" || mode == "tg" {
		shares, _ = s.st.SearchShares(r.Context(), q, 20, 0)
		if mode == "tg" {
			kept := shares[:0]
			for _, sl := range shares {
				if sl.Origin == store.OriginTG {
					kept = append(kept, sl)
				}
			}
			shares = kept
		}
	}

	// 电报频道能按关键词现搜（t.me 的 ?q= 是服务端全文搜索，几千条之前的老帖也能命中），
	// 所以「网盘资源」「电报频道」这两个 tab 不靠本地索引也能搜出东西来。
	willTG := (mode == "all" || mode == "tg") && strings.TrimSpace(s.cfg.TGBase) != ""

	// 影音源（CMS / Jellyfin / Subsonic / 音乐接口）跟书源并行跑。
	// 没有启用任何影音源时干脆不发：省一次空转，也让「还差来源」的提示好写。
	mediaCount := 0
	if mode == "all" {
		if list, err := s.media.LoadSources(); err == nil {
			for _, c := range list {
				if c.Enabled {
					mediaCount++
				}
			}
		}
	}

	if len(sources) == 0 && len(shares) == 0 && !willTG && mediaCount == 0 {
		hint := "还没有启用任何来源：去「来源」里导入 Legado 书源 JSON，或在「影视源 / 音乐源」里填一条接口地址。"
		if mode == "share" || mode == "tg" {
			hint = "分享库还是空的：去「分享库」页导入夸克链接，或在「来源」页登记公开电报频道后同步。"
		}
		writeEvent(w, "partial", map[string]any{"query": q, "stage": "no_adapter", "message": hint, "books": []any{}})
		writeEvent(w, "done", map[string]any{"query": q, "total": 0, "elapsedMs": time.Since(start).Milliseconds()})
		flusher.Flush()
		return
	}

	msg := "正在并发查询来源…"
	if willTG {
		msg = "正在并发查询来源，同时在各电报频道里搜索…"
	}
	// 频道数提前给出来，前端才能在搜索过程中就显示「频道 0/5」，
	// 而不是等 done 才突然出现一个数
	tgTotal := 0
	if willTG {
		if chans, err := s.st.EnabledTGChannels(ctx); err == nil {
			tgTotal = len(chans)
		}
	}
	writeEvent(w, "partial", map[string]any{
		"query":        q,
		"stage":        "searching",
		"message":      msg,
		"sources":      len(sources),
		"sourcesTotal": srcPool,
		"deep":         deep,
		"shares":       len(shares),
		"mediaSources": mediaCount,
		"mode":         mode,
		"tg":           willTG,
		"tgTotal":      tgTotal,
	})
	flusher.Flush()

	// 影音那一腿单独一个 goroutine，结果一到就往同一条流里写。
	// 它内部已经有 8 秒单源超时，最多比书源慢一点，不会把整页拖住。
	type mediaDone struct {
		res media.SearchResult
		err error
	}
	var mediaCh chan mediaDone
	mediaSent := false
	if mediaCount > 0 {
		mediaCh = make(chan mediaDone, 1)
		go func() {
			res, err := s.media.Search(ctx, q)
			mediaCh <- mediaDone{res: res, err: err}
		}()
	}

	engine := s.engine()
	results := make(chan sourceResult, len(sources))
	sem := make(chan struct{}, searchWorkers)

	for _, src := range sources {
		src := src
		go func() {
			sem <- struct{}{}
			defer func() { <-sem }()

			parsed, err := legado.ParseEntry(json.RawMessage(src.Config))
			if err != nil {
				results <- sourceResult{id: src.ID, name: src.Name, err: err}
				return
			}
			sctx, scancel := context.WithTimeout(ctx, searchPerSource)
			defer scancel()

			books, err := engine.Search(sctx, &parsed, q, 1)
			results <- sourceResult{id: src.ID, name: src.Name, books: books, err: err}
		}()
	}

	agg := make(map[string]*bookHit, 64)
	order := make([]string, 0, 64)
	// 同一本书在不同源，常出现「一个带作者、一个不填作者」（小站不抓作者字段），
	// 按 title|author 会拆成两张卡。这里按标题记一份卡索引，只有该标题下
	// 确实只有一张卡时才允许「空作者」并进去，避免把同名的不同书混在一起。
	titleKeys := make(map[string][]string, 64)
	// 分享标题通常带「全本+番外」这类后缀、作者也常空着，
	// 所以单独记一份「书名 → 卡 key」，书源结果和频道结果都按书名并进来。
	shareByTitle := make(map[string]string, 64)
	answered := 0
	failed := 0
	logged := 0
	// 本轮真的搜出结果的源 id：结束时写回命中统计
	hitIDs := make([]int64, 0, len(sources))

	// seedShares 把一批分享立成卡。本地索引命中的和「频道里现搜到」的
	// 都走这里：前者先立卡，后者按书名并进已有卡（左能读、右能转）。
	seedShares := func(list []store.ShareLink) []*bookHit {
		if len(list) == 0 {
			return nil
		}
		seed := make([]*bookHit, 0, len(list))
		// 一个帖子里常同时给「百度 | 夸克 | 阿里」三条链接，它们归一化后是同一本书：
		// 卡片只该出现一次，否则前端会重复渲染同一行。
		emitted := make(map[*bookHit]bool, len(list))
		for _, sl := range list {
			// 分享卡也守同一套规则：严格模式下标题不含关键词的直接跳过，
			// 否则书源过滤干净了，网盘那半还是会把噪声带回来。
			if strict && !strings.Contains(normalizeName(sl.Title), needle) {
				continue
			}
			title := normalizeName(sl.Title)
			// 分享自己的类型：没有就按书处理（老数据都是这么来的）。
			kind := store.NormalizeKind(sl.Kind)
			channel := shareChannelOf(sl)
			// 只有「书」才和书源结果按书名合并；音乐/影视分享单独立卡，
			// 否则一首歌会跟同名的小说并成一张卡，点进去既读不了也听不了。
			bookShare := kind == "book"
			key := title + "|" + normalizeName(sl.Author)
			if !bookShare {
				key = "share:" + kind + "|" + key
			}
			// 书源结果先到时已经按书名立了卡：并进去，别再出一张同名的
			if bookShare && title != "" {
				if k, ok := shareByTitle[title]; ok {
					key = k
				} else if ks := titleKeys[title]; len(ks) == 1 {
					key = ks[0]
					shareByTitle[title] = key
				}
			}
			hit, ok := agg[key]
			if !ok {
				hit = &bookHit{Key: key, Title: sl.Title, Author: sl.Author, ShareKind: kind}
				agg[key] = hit
				order = append(order, key)
				if bookShare && title != "" {
					titleKeys[title] = append(titleKeys[title], key)
				}
			}
			// 同一本书在各平台的链接都记下来，弹窗换账号时按平台取用。
			// 不管能不能转存都要收：123、UC、天翼这些存不了，但链接对用户仍然有用。
			// 同一个盘也可能有好几条（不同频道各发过一遍），按 URL 去重而不是按盘去重，
			// 否则用户只看到一条，剩下几条同样有效的链接就被吞了。
			if plat := sharelink.DriveOf(sl.URL); plat != "" {
				dupURL := false
				for _, o := range hit.Offers {
					if o.URL == sl.URL {
						dupURL = true
						break
					}
				}
				if !dupURL {
					hit.Offers = append(hit.Offers, ShareOffer{
						DriveType:   plat,
						URL:         sl.URL,
						Passcode:    sl.Passcode,
						CanTransfer: sharelink.Transferable(plat),
						Source:      channel,
					})
					hasDrive := false
					for _, d := range hit.ShareDrives {
						if d == plat {
							hasDrive = true
							break
						}
					}
					if !hasDrive {
						hit.ShareDrives = append(hit.ShareDrives, plat)
					}
				}
			}
			// 转存实现目前只有夸克：同一本书有多个盘的链接时，优先留夸克那条，
			// 否则用户点「转存」会撞上「暂不支持百度」。
			better := hit.ShareURL == ""
			if !better {
				// 现在能转存的有夸克/百度/115，同一本书多条链接时优先留能转的那条：
				// 留一条阿里云盘链接，用户点「转存」只会撞上「暂不支持」。
				curRank := driveRank(hit.ShareURL)
				newRank := driveRank(sl.URL)
				if newRank > curRank {
					better = true
				}
			}
			if better {
				hit.ShareURL, hit.Passcode = sl.URL, sl.Passcode
				hit.ShareOrigin = sl.Origin
				hit.ShareSource = channel
			}
			if title != "" && bookShare {
				if _, dup := shareByTitle[title]; !dup {
					shareByTitle[title] = key
				}
			}
			dup := false
			for _, ex := range hit.Sources {
				if ex.SourceName == "网盘分享" {
					dup = true
					break
				}
			}
			if !dup {
				hit.Sources = append(hit.Sources, sourceHit{SourceName: "网盘分享"})
			}
			if !emitted[hit] {
				emitted[hit] = true
				seed = append(seed, hit)
			}
		}
		return seed
	}

	if len(shares) > 0 {
		writeEvent(w, "partial", map[string]any{"query": q, "books": seedShares(shares)})
		flusher.Flush()
	}

	// 频道现搜走后台：先让本地索引和书源的结果出去，频道命中晚到再补一批卡。
	// 15s 预算里跑完，超时就只给已经拿到的部分，不拖住整个搜索。
	type tgDone struct {
		links []store.ShareLink
		hits  []tgChannelHit
	}
	var tgCh chan tgDone
	var tgHits []tgChannelHit
	if willTG {
		tgCh = make(chan tgDone, 1)
		go func() {
			links, hits := s.tgSearchShares(ctx, q)
			tgCh <- tgDone{links: links, hits: hits}
		}()
	}

	// 盘搜那一腿：启用盘搜时才有。它跟频道并行，谁先回来谁先出卡。
	type panDone struct {
		links []store.ShareLink
	}
	var panCh chan panDone
	panTried := false
	if pans := s.media.PanSources(); len(pans) > 0 {
		panTried = true
		panCh = make(chan panDone, 1)
		go func() {
			panCh <- panDone{links: s.media.PanSearchShares(ctx, q)}
		}()
	}

	collect := func(res sourceResult) []*bookHit {
		if res.err != nil {
			failed++
			// 失败原因只记前几条，避免刷爆日志
			if logged < 5 {
				logged++
				slog.Debug("书源搜索失败", "source", res.name, "err", res.err)
			}
			return nil
		}
		if len(res.books) == 0 {
			return nil
		}
		answered++
		hitIDs = append(hitIDs, res.id)
		changed := make([]*bookHit, 0, len(res.books))
		for _, b := range res.books {
			// 严格模式：书名里没有这个词的，连卡都不立。
			// 放在最前面判，避免它先跟同名分享卡合并、把别人也带出来。
			if strict && !strings.Contains(normalizeName(b.Name), needle) {
				continue
			}
			key := bookKey(b)
			// 同名的卡如果只有几张，先试着按「作者相同 / 一方没作者」并进去：
			// 小站经常不填作者，会让同一本书拆成两张标题一样的卡。
			// 只有作者都明确且不同时，才各留一张。
			title := normalizeName(b.Name)
			if ks := titleKeys[title]; len(ks) > 0 {
				na := normalizeName(b.Author)
				for _, k := range ks {
					ex := agg[k]
					if ex == nil {
						continue
					}
					ea := normalizeName(ex.Author)
					if ea == "" || na == "" || ea == na {
						key = k
						break
					}
				}
			}
			// 书名能对上分享卡时，并进那张卡：左能读、右能转，一张卡说清楚。
			if sk, ok := shareByTitle[normalizeName(b.Name)]; ok {
				key = sk
			}
			hit, ok := agg[key]
			if !ok {
				hit = &bookHit{
					Key:    key,
					Title:  b.Name,
					Author: b.Author,
					Cover:  b.CoverURL,
					Intro:  b.Intro,
				}
				agg[key] = hit
				order = append(order, key)
				name := normalizeName(b.Name)
				titleKeys[name] = append(titleKeys[name], key)
			}
			if hit.Author == "" {
				hit.Author = b.Author
			}
			if hit.Cover == "" {
				hit.Cover = b.CoverURL
			}
			if hit.Intro == "" {
				hit.Intro = b.Intro
			}
			// 同一源重复出现（同名不同书）只记一次
			dup := false
			for _, ex := range hit.Sources {
				if ex.SourceName == res.name && ex.BookURL == b.BookURL {
					dup = true
					break
				}
			}
			if !dup {
				hit.Sources = append(hit.Sources, sourceHit{
					SourceID:      res.id,
					SourceName:    res.name,
					LatestChapter: b.LatestChapter,
					BookURL:       b.BookURL,
				})
			}
			changed = append(changed, hit)
		}
		return changed
	}

	flushBooks := func(books []*bookHit) {
		if len(books) == 0 {
			return
		}
		writeEvent(w, "partial", map[string]any{"query": q, "books": books})
		writeEvent(w, "source", map[string]any{"query": q, "stage": "answered", "answered": answered, "queue": len(sources)})
		flusher.Flush()
	}

	ticker := time.NewTicker(150 * time.Millisecond)
	defer ticker.Stop()
	// 3 秒还没跑完就主动说一句「还有 N 个源在查」。慢源超时是 5 秒，
	// 不说的话用户看着转圈只能猜是卡住了。
	slowNotified := false

	var pending []*bookHit
	remaining := len(sources)
	panGot := false
	// 盘搜最多多等 6 秒：公开实例常在 2~10 秒回，常见的搜索本身也要三四秒；
	// 它慢的时候宁可这一腿缺席，也不能把整页吊在预算尽头。
	for remaining > 0 || tgCh != nil || mediaCh != nil || (panCh != nil && time.Since(start) < 6*time.Second) {
		select {
		case <-ctx.Done():
			remaining = 0
			tgCh = nil
			panCh = nil
			mediaCh = nil
		case md := <-mediaCh:
			mediaCh = nil
			mediaSent = true
			if md.err != nil {
				writeEvent(w, "media", map[string]any{"error": md.err.Error(), "items": []any{}, "sources": []any{}})
			} else {
				writeEvent(w, "media", md.res)
			}
			flusher.Flush()
		case res := <-results:
			remaining--
			pending = append(pending, collect(res)...)
		case td := <-tgCh:
			// 频道现搜的结果：按书名并进已有卡，或者立一批新卡
			tgCh = nil
			tgHits = td.hits
			pending = append(pending, seedShares(td.links)...)
			// 频道也是源，得让搜索页看得到：查了几个、哪个没命中、哪个连不上
			if len(td.hits) > 0 {
				writeEvent(w, "source", map[string]any{
					"query": q, "stage": "tg", "tgChannels": td.hits,
				})
				flusher.Flush()
			}
		case pd := <-panCh:
			// 盘搜结果：有同名卡就挂上去当「网盘分享」，没有就自己立一张卡
			panCh = nil
			panGot = true
			pending = append(pending, seedShares(pd.links)...)
		case <-ticker.C:
			flushBooks(pending)
			pending = nil
			if !slowNotified && remaining > 0 && time.Since(start) >= 3*time.Second {
				slowNotified = true
				writeEvent(w, "source", map[string]any{
					"query": q, "stage": "slow",
					"answered": answered, "remaining": remaining, "queue": len(sources),
				})
				flusher.Flush()
			}
		}
	}
	flushBooks(pending)

	// 出过结果的源记一笔：下一轮它们会排在前面，命中率低的源自然下沉。
	// 用 Background：请求可能已经结束，但这次统计仍然值得写。
	s.st.RecordSourceHit(context.Background(), hitIDs)

	writeEvent(w, "done", map[string]any{
		"query":        q,
		"total":        len(order),
		"answered":     answered,
		"failed":       failed,
		"sources":      len(sources),
		"sourcesTotal": srcPool,
		"mediaSources": mediaCount,
		// mediaSent=false 说明预算用完了还没等到影音源，前端据此提示「影音没回来」，
		// 而不是把它当成「影音 0 条」。
		"mediaSent": mediaSent,
		// 盘搜这次有没有赶上：它慢的时候这一腿整个缺席，前端要能说一句
		// 「盘搜超时，未纳入」，而不是让用户以为盘搜就这点东西。
		"panTried":    panTried,
		"panTimedOut": panTried && !panGot,
		"mode":        mode,
		"strict":      strict,
		"tgChannels":  tgHits,
		"elapsedMs":   time.Since(start).Milliseconds(),
	})
	flusher.Flush()

	// 搜索结果顺手按账号缓存一份，详情页深链/换设备时能按 key 回查。
	// 写完 done 再异步落库：缓存失败不该影响这次搜索，也不该让用户多等。
	if claims != nil && len(order) > 0 {
		cached := make([]store.CachedSearchBook, 0, len(order))
		for _, key := range order {
			b, ok := agg[key]
			if !ok {
				continue
			}
			raw, err := json.Marshal(b)
			if err != nil {
				continue
			}
			cached = append(cached, store.CachedSearchBook{Key: key, Data: raw})
		}
		if len(cached) > 300 {
			cached = cached[:300]
		}
		if len(cached) > 0 {
			go func() {
				cctx, ccancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer ccancel()
				_ = s.st.CacheSearchBooks(cctx, claims.UserID, cached)
			}()
		}
	}
}

// bookKey 归一化书名 + 作者，用来跨源合并同一本书。
func bookKey(b legado.BookItem) string {
	title := normalizeName(b.Name)
	author := normalizeName(b.Author)
	return title + "|" + author
}

var nameReplacer = strings.NewReplacer(
	"《", "", "》", "", "「", "", "」", "", "【", "", "】", "",
	"（", "", "）", "", "(", "", ")", "", " ", "", "　", "",
	"·", "", "•", "", "-", "", "—", "", "_", "",
)

func normalizeName(s string) string {
	s = strings.TrimSpace(strings.ToLower(s))
	return nameReplacer.Replace(s)
}

// tgNoteChannel 从老数据的 note（形如「TG @BooksRealm #9781」）里抠频道名。
// source 列是后加的，老记录没有这一列，但 note 里一直记着源头。
var tgNoteChannel = regexp.MustCompile(`@([A-Za-z0-9_]{3,64})`)

// shareChannelOf 这条分享来自哪个频道；手工导入的返回空。
func shareChannelOf(sl store.ShareLink) string {
	if s := strings.TrimSpace(sl.Source); s != "" {
		return s
	}
	if sl.Origin == store.OriginTG {
		if m := tgNoteChannel.FindStringSubmatch(sl.Note); m != nil {
			return m[1]
		}
	}
	return ""
}

// driveRank 给分享链接排「能不能转存」的优先级：能转的排前面，转不了的垫底。
// 同一本书在频道里常同时有「百度 | 夸克 | 阿里」，选错一条，用户点「转存」就撞墙。
func driveRank(raw string) int {
	switch sharelink.DriveOf(raw) {
	case "quark":
		return 3
	case "baidu":
		return 2
	case "115":
		return 1
	default:
		return -1
	}
}
