// 抓取与规则执行：把一条 L1 书源的「搜索 → 详情 → 目录 → 正文」四段真正跑起来。
//
// 这一层不落库、不缓存，纯函数式地把 (书源, 输入) 变成结构化结果，
// 方便在并发聚合层里被几十个 goroutine 同时调用。
package legado

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jiyueji/LookSaver/internal/netguard"
	"golang.org/x/net/html/charset"
)

const defaultUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36"

// Engine 持有 HTTP 客户端。并发安全，整个进程共用一个即可。
type Engine struct {
	Client  *http.Client
	UA      string
	MaxBody int64
}

// NewEngine 构造默认引擎：单站 12s 超时、最多读 8MB 响应体。
//
// TLS 校验是关掉的：书源站点大量使用自签或过期证书，Legado 生态里同样不做校验，
// 否则一半的源会直接连不上。这里只读取公开页面，不涉及任何凭据传输。
//
// 不带 SSRF 守卫，只给测试和 CLI 用；服务端一律走 NewEngineWithGuard。
func NewEngine() *Engine {
	return NewEngineWithGuard(nil)
}

// NewEngineWithGuard 造一个带 SSRF 守卫的引擎：书源地址是用户导入的，
// 别人能往源里塞内网地址，拨号前必须拦一遍。guard 为 nil 时等同于 NewEngine。
func NewEngineWithGuard(guard *netguard.Guard) *Engine {
	tr := &http.Transport{
		TLSClientConfig:     &tls.Config{InsecureSkipVerify: true}, //nolint:gosec // 见上
		MaxIdleConns:        128,
		MaxIdleConnsPerHost: 4,
		IdleConnTimeout:     60 * time.Second,
		DisableCompression:  false,
	}
	if guard != nil {
		tr.DialContext = guard.DialContext
	}
	return &Engine{
		Client: &http.Client{
			Timeout:   12 * time.Second,
			Transport: tr,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) >= 5 {
					return fmt.Errorf("重定向次数过多")
				}
				return nil
			},
		},
		UA:      defaultUA,
		MaxBody: 8 << 20,
	}
}

// BookItem 是搜索结果里的一条。
type BookItem struct {
	Name          string `json:"name"`
	Author        string `json:"author,omitempty"`
	Intro         string `json:"intro,omitempty"`
	CoverURL      string `json:"coverUrl,omitempty"`
	BookURL       string `json:"bookUrl"`
	LatestChapter string `json:"latestChapter,omitempty"`
	Kind          string `json:"kind,omitempty"`
	WordCount     string `json:"wordCount,omitempty"`
}

// BookDetail 是书籍详情页解析结果。
type BookDetail struct {
	Name          string
	Author        string
	Intro         string
	CoverURL      string
	Kind          string
	LastChapter   string
	WordCount     string
	TocURL        string
	BookURL       string
	CanRename     bool
	LatestChapter string
}

// Chapter 是目录里的一章。
type Chapter struct {
	Name string
	URL  string
}

// Search 执行一次搜索，page 从 1 开始。返回空切片表示站点正常但没有结果。
func (e *Engine) Search(ctx context.Context, src *Source, keyword string, page int) ([]BookItem, error) {
	keyword = strings.TrimSpace(keyword)
	if keyword == "" {
		return nil, fmt.Errorf("关键词为空")
	}
	rs := src.Rules[GroupSearch]
	listRule := strings.TrimSpace(rs["bookList"])
	if listRule == "" {
		return nil, fmt.Errorf("缺少 ruleSearch.bookList")
	}
	if strings.TrimSpace(src.SearchURL) == "" {
		return nil, fmt.Errorf("没有 searchUrl")
	}
	if page < 1 {
		page = 1
	}

	body, finalURL, err := e.do(ctx, src, src.SearchURL, keyword, page)
	if err != nil {
		return nil, err
	}

	doc := e.jsDoc(ctx, body, src, finalURL, keyword, page)
	return e.ParseSearchDoc(doc, src), nil
}

// jsDoc 把抓到的内容包成能执行 @js:/<js>/{{}} 的文档上下文。
// 脚本里的 java.ajax 复用同一个 Client，所以 SSRF 守卫照样生效。
func (e *Engine) jsDoc(ctx context.Context, body []byte, src *Source, base, keyword string, page int) *Doc {
	runner := &JSRunner{
		Ctx:    ctx,
		Client: e.Client,
		Src:    src,
		Key:    keyword,
		Page:   page,
	}
	return NewDocWithJS(body, base, runner)
}

// ParseSearchDoc 在一篇已解析的搜索页上跑 ruleSearch，返回结构化书目。
// 单独导出是因为单源调试器要在同一个 Doc 上既给原文预览又给解析结果。
func (e *Engine) ParseSearchDoc(doc *Doc, src *Source) []BookItem {
	rs := src.Rules[GroupSearch]
	listRule := strings.TrimSpace(rs["bookList"])
	if listRule == "" {
		return nil
	}
	items := doc.SelectNodes(listRule)
	if len(items) == 0 {
		return nil
	}

	out := make([]BookItem, 0, len(items))
	seen := map[string]struct{}{}
	for _, it := range items {
		name := CollapseSpace(firstOf(doc.EvalOn([]node{it}, rs["name"])))
		if name == "" {
			name = CollapseSpace(firstOf(doc.EvalOn([]node{it}, "@text")))
		}
		if name == "" {
			continue
		}
		bookURL := firstOf(doc.EvalOn([]node{it}, rs["bookUrl"]))
		if bookURL == "" && it.h != nil && it.h.Data == "a" {
			bookURL = attr(it.h, "href")
		}
		bookURL = ResolveURL(doc.Base, bookURL)

		item := BookItem{
			Name:          cleanTitle(name),
			Author:        cleanAuthor(CollapseSpace(firstOf(doc.EvalOn([]node{it}, rs["author"])))),
			Intro:         CollapseSpace(firstOf(doc.EvalOn([]node{it}, rs["intro"]))),
			CoverURL:      ResolveURL(doc.Base, firstOf(doc.EvalOn([]node{it}, rs["coverUrl"]))),
			BookURL:       bookURL,
			LatestChapter: CollapseSpace(firstOf(doc.EvalOn([]node{it}, rs["lastChapter"]))),
			Kind:          CollapseSpace(firstOf(doc.EvalOn([]node{it}, rs["kind"]))),
			WordCount:     CollapseSpace(firstOf(doc.EvalOn([]node{it}, rs["wordCount"]))),
		}
		// 规则写歪的源会把整张卡片的文字当成书名，这类条目直接丢，别污染结果
		if item.Name == "" || looksLikeMetadata(item.Name) {
			continue
		}
		key := item.BookURL
		if key == "" {
			key = item.Name + "|" + item.Author
		}
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, item)
		if len(out) >= 60 {
			break
		}
	}
	return out
}

// BookInfo 抓详情页。tocUrl 缺省时用书名页地址。
func (e *Engine) BookInfo(ctx context.Context, src *Source, bookURL string) (BookDetail, error) {
	rs := src.Rules[GroupBook]
	body, finalURL, err := e.doURL(ctx, src, bookURL)
	if err != nil {
		return BookDetail{}, err
	}
	doc := e.jsDoc(ctx, body, src, finalURL, "", 1)

	d := BookDetail{
		Name:        CollapseSpace(firstOf(doc.Eval(rs["name"]))),
		Author:      cleanAuthor(CollapseSpace(firstOf(doc.Eval(rs["author"])))),
		Intro:       strings.TrimSpace(firstOf(doc.Eval(rs["intro"]))),
		CoverURL:    ResolveURL(finalURL, firstOf(doc.Eval(rs["coverUrl"]))),
		Kind:        CollapseSpace(firstOf(doc.Eval(rs["kind"]))),
		LastChapter: cleanPromo(CollapseSpace(firstOf(doc.Eval(rs["lastChapter"])))),
		WordCount:   CollapseSpace(firstOf(doc.Eval(rs["wordCount"]))),
		TocURL:      ResolveURL(finalURL, firstOf(doc.Eval(rs["tocUrl"]))),
		BookURL:     finalURL,
		CanRename:   true,
	}
	if d.TocURL == "" {
		d.TocURL = finalURL
	}
	return d, nil
}

// cleanPromo 丢掉「橘子小说www.xxx.info」这种把站点广告糊进最新章字段的脏值。
func cleanPromo(s string) string {
	low := strings.ToLower(s)
	if strings.Contains(low, "www.") || strings.Contains(low, "http") || strings.Contains(low, ".com") ||
		strings.Contains(low, ".info") || strings.Contains(low, ".net") || strings.Contains(low, ".org") {
		return ""
	}
	if strings.Contains(s, "请记住本书") || strings.Contains(s, "首发") {
		return ""
	}
	return s
}

const (
	// 目录分页上限。正常站点目录最多十几页，给到 50 页是为了容纳「每页 20 章 × 1000 章」这类极端源。
	maxTocPages = 50
	// 单次目录抓取累计章节上限，纯粹防规则把整站链接当成章节。
	maxTocChapters = 6000
	// 一章正文被拆成多页时最多跟进这么多页。
	maxContentPages = 12
)

// Toc 抓目录。只取章节名与链接，VIP/付费章节保持原样，由上层决定要不要跳过。
//
// 支持三种分页形态，按优先级尝试：
//  1. ruleToc.nextTocUrl —— 常规做法，在当页求值得到下一页地址（可含 {{page}}）
//  2. tocURL 自带 {{page}} —— 地址模板型，页码递增直到某页没有新章节
//  3. 都不满足 —— 只抓一页（老行为）
func (e *Engine) Toc(ctx context.Context, src *Source, tocURL string) ([]Chapter, error) {
	rs := src.Rules[GroupToc]
	listRule := strings.TrimSpace(rs["chapterList"])
	if listRule == "" {
		return nil, fmt.Errorf("缺少 ruleToc.chapterList")
	}
	nextRule := strings.TrimSpace(rs["nextTocUrl"])
	pageTemplate := strings.Contains(tocURL, "{{page}}") && nextRule == ""

	out := make([]Chapter, 0, 64)
	seen := map[string]struct{}{}
	visited := map[string]struct{}{}

	cur := tocURL
	for page := 1; page <= maxTocPages; page++ {
		if cur == "" {
			break
		}
		// 页码模板型每轮地址不变，用「地址#页码」做去重键，否则第一轮就会误判成重复
		visitKey := cur
		if pageTemplate {
			visitKey = cur + "#" + strconv.Itoa(page)
		}
		if _, dup := visited[visitKey]; dup {
			break
		}
		visited[visitKey] = struct{}{}

		body, finalURL, err := e.do(ctx, src, cur, "", page)
		if err != nil {
			// 第一页失败就是整条链路失败；后续页失败只丢这一页，已抓到的仍然返回
			if page == 1 {
				return nil, err
			}
			break
		}
		doc := e.jsDoc(ctx, body, src, finalURL, "", page)

		added := 0
		for _, n := range doc.SelectNodes(listRule) {
			name := CollapseSpace(firstOf(doc.EvalOn([]node{n}, rs["chapterName"])))
			link := ResolveURL(finalURL, firstOf(doc.EvalOn([]node{n}, rs["chapterUrl"])))
			if name == "" {
				name = CollapseSpace(firstOf(doc.EvalOn([]node{n}, "@text")))
			}
			if name == "" {
				continue
			}
			if _, dup := seen[link]; dup && link != "" {
				continue
			}
			if link != "" {
				seen[link] = struct{}{}
			}
			out = append(out, Chapter{Name: name, URL: link})
			added++
		}

		if len(out) >= maxTocChapters {
			break
		}

		// 页码模板型：这一页没有新章节，说明已经翻完了
		if pageTemplate {
			if added == 0 {
				break
			}
			cur = tocURL
			continue
		}

		if nextRule == "" {
			break
		}
		next := strings.TrimSpace(firstOf(doc.Eval(nextRule)))
		if next == "" {
			break
		}
		next = expandVars(next, "", page+1, src.URL)
		next = ResolveURL(finalURL, next)
		if next == "" || next == cur || !isHTTPURL(next) {
			break
		}
		cur = next
	}

	return reorderIfDescending(out), nil
}

// isHTTPURL 挡住 javascript: / mailto: / "#" 这类伪下一页链接，避免无意义重试。
func isHTTPURL(raw string) bool {
	low := strings.ToLower(strings.TrimSpace(raw))
	return strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://")
}

// Content 抓正文，统一成纯文本（保留段落换行）。
// ruleContent.nextContentUrl 存在时按页追加，覆盖「一章被拆成多页」的站点。
func (e *Engine) Content(ctx context.Context, src *Source, chapterURL string) (string, error) {
	rs := src.Rules[GroupContent]
	rule := strings.TrimSpace(rs["content"])
	if rule == "" {
		return "", fmt.Errorf("缺少 ruleContent.content")
	}

	parts := make([]string, 0, 3)
	cur := chapterURL
	visited := map[string]struct{}{}
	nextRule := strings.TrimSpace(rs["nextContentUrl"])

	for page := 1; page <= maxContentPages; page++ {
		if cur == "" {
			break
		}
		if _, dup := visited[cur]; dup {
			break
		}
		visited[cur] = struct{}{}

		body, finalURL, err := e.do(ctx, src, cur, "", page)
		if err != nil {
			if page == 1 {
				return "", err
			}
			break
		}
		doc := e.jsDoc(ctx, body, src, finalURL, "", page)

		raw := strings.Join(doc.Eval(rule), "\n")
		if page == 1 {
			// replaceRegex 是对整段正文的二次清洗（Legado 的独立字段），同样按"删除匹配"处理
			if rr := strings.TrimSpace(rs["replaceRegex"]); rr != "" {
				if re := parseRegex(strings.TrimPrefix(rr, "##")); re != nil {
					raw = re.apply(raw)
				}
			}
		}
		if strings.Contains(raw, "<") {
			raw = TextFromHTML(raw)
		}
		if raw = strings.TrimSpace(raw); raw != "" {
			parts = append(parts, raw)
		}

		if nextRule == "" {
			break
		}
		next := strings.TrimSpace(firstOf(doc.Eval(nextRule)))
		if next == "" {
			break
		}
		next = expandVars(next, "", page+1, src.URL)
		next = ResolveURL(finalURL, next)
		if next == "" || next == cur || !isHTTPURL(next) {
			break
		}
		cur = next
	}

	return strings.TrimSpace(strings.Join(parts, "\n")), nil
}

// ---------- HTTP ----------

func (e *Engine) doURL(ctx context.Context, src *Source, raw string) ([]byte, string, error) {
	return e.do(ctx, src, raw, "", 1)
}

// do 展开 URL 变量、套上源自定义 header、按响应头解码字符集。
func (e *Engine) do(ctx context.Context, src *Source, rule string, keyword string, page int) ([]byte, string, error) {
	req, err := buildRequest(src, rule, keyword, page)
	if err != nil {
		return nil, "", err
	}

	httpReq, err := e.newRequest(ctx, req.method, req.url, req.body, src, keyword, page)
	if err != nil {
		return nil, "", fmt.Errorf("请求构造失败: %w", err)
	}

	resp, err := e.Client.Do(httpReq)
	if err != nil {
		// 不少源把 bookSourceUrl 写成 https，站点其实只监听 80，换协议再试一次
		if strings.Contains(err.Error(), "HTTP response to HTTPS client") && strings.HasPrefix(req.url, "https://") {
			retryURL := "http://" + strings.TrimPrefix(req.url, "https://")
			if retry, rerr := e.newRequest(ctx, req.method, retryURL, req.body, src, keyword, page); rerr == nil {
				if resp2, err2 := e.Client.Do(retry); err2 == nil {
					return e.readBody(resp2)
				}
			}
		}
		return nil, "", fmt.Errorf("请求失败: %w", err)
	}
	return e.readBody(resp)
}

// newRequest 复用建请求 + 套 header 的逻辑，供换协议重试时调用。
func (e *Engine) newRequest(ctx context.Context, method, rawURL, body string, src *Source, keyword string, page int) (*http.Request, error) {
	var bodyReader io.Reader
	if body != "" {
		bodyReader = strings.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, rawURL, bodyReader)
	if err != nil {
		return nil, err
	}
	ua := e.UA
	if ua == "" {
		ua = defaultUA
	}
	for k, v := range src.Header {
		if strings.TrimSpace(k) == "" {
			continue
		}
		req.Header.Set(k, expandVars(v, keyword, page, src.URL))
	}
	if req.Header.Get("User-Agent") == "" {
		req.Header.Set("User-Agent", ua)
	}
	if req.Header.Get("Accept") == "" {
		req.Header.Set("Accept", "text/html,application/xhtml+xml,application/json;q=0.9,*/*;q=0.8")
	}
	if body != "" && req.Header.Get("Content-Type") == "" {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	return req, nil
}

// readBody 按声明字符集解码、限长读取。
func (e *Engine) readBody(resp *http.Response) ([]byte, string, error) {
	defer resp.Body.Close()

	max := e.MaxBody
	if max <= 0 {
		max = 8 << 20
	}
	limited := io.LimitReader(resp.Body, max)
	decoded, err := charset.NewReader(limited, resp.Header.Get("Content-Type"))
	if err != nil {
		decoded = limited
	}
	raw, err := io.ReadAll(decoded)
	if err != nil {
		return nil, "", fmt.Errorf("读取响应失败: %w", err)
	}
	if resp.StatusCode >= 400 {
		return nil, "", fmt.Errorf("站点返回 HTTP %d", resp.StatusCode)
	}
	return raw, resp.Request.URL.String(), nil
}

type httpReqSpec struct {
	method string
	url    string
	body   string
}

// buildRequest 解析 Legado 的 URL 规则：
//
//	/search?q={{key}}&page={{page}}
//	/search,{"method":"POST","body":"keyword={{key}}&page={{page}}"}
func buildRequest(src *Source, rule, keyword string, page int) (httpReqSpec, error) {
	raw := strings.TrimSpace(rule)
	spec := httpReqSpec{method: http.MethodGet}

	// 逗号后面跟 JSON 选项
	if i := strings.Index(raw, ",{"); i > 0 {
		optRaw := raw[i+1:]
		var opt struct {
			Method  string `json:"method"`
			Body    string `json:"body"`
			Charset string `json:"charset"`
		}
		if err := json.Unmarshal([]byte(optRaw), &opt); err == nil {
			raw = raw[:i]
			if strings.EqualFold(opt.Method, "POST") {
				spec.method = http.MethodPost
			}
			spec.body = opt.Body
		}
	}

	raw = expandVars(raw, keyword, page, src.URL)
	spec.body = expandVars(spec.body, keyword, page, src.URL)

	// 相对地址按站点根补全
	if strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "?") {
		raw = ResolveURL(src.URL, raw)
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return spec, fmt.Errorf("searchUrl 不是完整地址: %s", raw)
	}
	spec.url = u.String()
	return spec, nil
}

// expandVars 替换 Legado 的变量占位符。
func expandVars(s, keyword string, page int, baseURL string) string {
	if s == "" {
		return s
	}
	r := strings.NewReplacer(
		"{{key}}", url.QueryEscape(keyword),
		"{{page}}", fmt.Sprint(page),
		"{{baseUrl}}", strings.TrimRight(baseURL, "/"),
	)
	return r.Replace(s)
}

func firstOf(vals []string) string {
	if len(vals) == 0 {
		return ""
	}
	return strings.TrimSpace(vals[0])
}

var (
	seenPrefix = regexp.MustCompile(`^\d+\s*人?\s*看过\s*`)
	bookQuote  = regexp.MustCompile(`^[《「【]|[》」】]$`)
	tailDots   = regexp.MustCompile(`\s*(\.{2,}|…+)\s*$`)
	authorTag  = regexp.MustCompile(`^\s*(作\s*者|著\s*者)\s*[:：]\s*`)
)

// cleanTitle 去掉站点在书名里夹带的噪音：书名号、「N人看过」前缀、结尾省略号。
func cleanTitle(s string) string {
	s = CollapseSpace(s)
	s = seenPrefix.ReplaceAllString(s, "")
	s = strings.TrimSpace(bookQuote.ReplaceAllString(s, ""))
	s = tailDots.ReplaceAllString(s, "")
	return strings.TrimSpace(s)
}

// cleanAuthor 去掉「作者：」这类前缀。
func cleanAuthor(s string) string {
	return strings.TrimSpace(authorTag.ReplaceAllString(CollapseSpace(s), ""))
}

// looksLikeMetadata 识别「书名 + 作者 + 分类 + 来源」糊在一起的脏标题。
func looksLikeMetadata(title string) bool {
	hits := 0
	for _, tag := range []string{"作者:", "作者：", "分类:", "分类：", "来源:", "来源：", "更新:", "更新："} {
		if strings.Contains(title, tag) {
			hits++
		}
	}
	if hits >= 2 {
		return true
	}
	// 纯数字/纯符号的条目也没有意义
	return len([]rune(title)) > 80
}

// TextFromHTML 把一段 HTML 片段转成纯文本，用于 @html 型正文规则。
func TextFromHTML(s string) string {
	doc := NewDoc([]byte(s))
	if doc.root == nil {
		return strings.TrimSpace(s)
	}
	return text(doc.root)
}
