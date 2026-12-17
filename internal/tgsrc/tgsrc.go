// Package tgsrc 抓 Telegram 公开频道里流转的网盘分享。
//
// 为什么不接 MTProto：那需要 api_id/api_hash 和登录态，还得多养一个长连接进程，
// 一掉线就得重登，跟「自托管、docker compose up 就能跑」的定位冲突。公开频道的
// 网页预览页（t.me/s/<channel>）本来就把最近的帖子明文渲染出来了，够用且零凭据。
//
// 代价说清楚：只能抓公开频道；单个频道只保留最近若干页；私密群/邀请链接频道抓不到。
package tgsrc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/andybalholm/cascadia"
	"golang.org/x/net/html"

	"github.com/jiyueji/LookSaver/internal/sharelink"
)

// DefaultBase 是频道预览页的根地址；测试和墙内代理场景可以换掉。
const DefaultBase = "https://t.me"

const defaultUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 " +
	"(KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36"

// 单个页面最多读这么多，防止对面返回个巨型页面把内存吃掉
const maxPageBytes = 4 << 20

var (
	ErrChannelNotFound = errors.New("频道不存在或没有公开预览页")
	ErrNoPreview       = errors.New("这个频道看不到公开预览页")
)

// NoPreviewError 表示 /s/ 页面能打开，但拿不到任何带文字的帖子。
//
// 这条错误以前一律说成「私密频道」，其实至少四种情况都会走到这里：
// 频道真是私有的、频道被 Telegram 限制展示、频道里只发图片视频、
// 或者名字写错了拿到的是通用提示页。Notice 存页面上的原文，
// 让用户能从提示里自己判断是哪一种，而不是猜。
type NoPreviewError struct {
	Channel string
	Notice  string
	// Bounced 表示 /s/<name> 被 t.me 302 到了频道主页 —— 这类频道压根没有
	// 网页预览，和「预览页能开但帖子里没文字」是两回事。
	Bounced bool
}

func (e *NoPreviewError) Error() string {
	var b strings.Builder
	b.WriteString("看不到公开预览页")
	if e.Bounced {
		b.WriteString("（/s/ 被跳到频道主页）")
	}
	if e.Notice != "" {
		b.WriteString("（页面提示：" + e.Notice + "）")
	}
	return b.String()
}

// Is 让 errors.Is(err, ErrNoPreview) 继续成立，老的调用方不用改。
func (e *NoPreviewError) Is(target error) bool { return target == ErrNoPreview }

// Post 是频道里的一条消息。
type Post struct {
	Channel string
	ID      int64
	Date    time.Time
	Text    string
	// URLs 是正文里 <a href> 指向的网盘链接，已清洗成 /s/<id> 并抠出提取码。
	//
	// 真实频道几乎都把链接做成「百度 | 夸克 | 阿里」这样的按钮，可见文字里
	// 根本没有 URL，只按 Text 抽会一条都抽不到 —— 这就是「同步显示成功、
	// last_found 却是 0、库里一条没进」的原因。
	URLs []PostLink
	// Files 是帖子带的附件（频道直接上传的 TXT/EPUB/PDF）。
	// 这类帖没有网盘链接，文件名本身就是书名，以前会被当成「空帖」丢掉。
	Files []PostFile
}

// PostFile 是帖子里的一个附件。
type PostFile struct {
	Name string
	Size string
}

// PostLink 是按钮上的一个网盘链接。
type PostLink struct {
	URL      string
	Passcode string
}

// Page 是一页（约 20 条）消息。
type Page struct {
	Channel string
	Title   string
	// Notice 是页面上能看到的提示原文。抓不到帖子时它往往就是原因
	// （「This channel can't be displayed…」「If you have Telegram…」）。
	Notice string
	Posts  []Post
}

// Link 是从帖子里抽出来的一条分享（还没入库）。
type Link struct {
	Title     string
	URL       string
	Passcode  string
	DriveType string
	Note      string
}

// Client 造一个带超时、可选代理的 HTTP 客户端。
// 墙内直连 t.me 会超时，这种情况只能挂代理：LOOKSAVER_TG_PROXY=http://127.0.0.1:7890。
func Client(proxy string, timeout time.Duration) (*http.Client, error) {
	return ClientFunc(func() string { return proxy }, timeout)
}

// ClientFunc 和 Client 一样，但每次建连前现问一次代理地址。
//
// 为什么需要这个：Clash 常常是「先开程序、后开代理」，或者中途重载配置换端口。
// 启动时把代理地址定格下来，用户就会看到「明明浏览器能开 t.me，同步却超时」。
// 代理只影响新连接，这里返回空的地址就是直连。
func ClientFunc(proxy func() string, timeout time.Duration) (*http.Client, error) {
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.ResponseHeaderTimeout = timeout
	tr.TLSHandshakeTimeout = 10 * time.Second
	tr.MaxIdleConns = 32
	tr.MaxIdleConnsPerHost = 8
	tr.IdleConnTimeout = 60 * time.Second
	if proxy != nil {
		tr.Proxy = func(*http.Request) (*url.URL, error) {
			p := strings.TrimSpace(proxy())
			if p == "" {
				return nil, nil
			}
			pu, err := url.Parse(p)
			if err != nil {
				return nil, fmt.Errorf("代理地址不对: %w", err)
			}
			return pu, nil
		}
	}
	return &http.Client{Timeout: timeout, Transport: tr}, nil
}

// FetchPage 拉一页帖子。before > 0 表示「取比这个 id 更早的」，用于往下翻。
//
// 网络抖动会重试：t.me 的预览页偶尔一两次连不上很常见，一次失败就把整条
// 同步判死、还把「上次同步：失败」写到页面上，用户只会以为源坏了。
func FetchPage(ctx context.Context, c *http.Client, base, channel string, before int64) (*Page, error) {
	channel = strings.TrimPrefix(strings.TrimSpace(channel), "@")
	if channel == "" {
		return nil, errors.New("频道名为空")
	}
	if base == "" {
		base = DefaultBase
	}
	u := strings.TrimRight(base, "/") + "/s/" + url.PathEscape(channel)
	if before > 0 {
		u += "?before=" + strconv.FormatInt(before, 10)
	}

	var lastErr error
	for attempt := 1; attempt <= fetchAttempts; attempt++ {
		if attempt > 1 {
			// 300ms / 900ms：给对面一点缓冲，也给自己换个新连接的机会
			wait := time.Duration(300*(1<<(attempt-2))) * time.Millisecond
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(wait):
			}
		}
		p, bounced, err := fetchOnce(ctx, c, u, base, channel)
		if err == nil {
			if len(p.Posts) == 0 {
				// 页面能打开但没帖子：不是网络问题，重试也没用
				return p, &NoPreviewError{Channel: channel, Notice: p.Notice, Bounced: bounced}
			}
			return p, nil
		}
		lastErr = err
		if !retryable(err) {
			return nil, err
		}
	}
	return nil, lastErr
}

const fetchAttempts = 3

// retryable 判断这次失败值不值得再来一次：404 / 没有预览页是结论，
// 连不上、429、5xx 才是抖动。
func retryable(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrChannelNotFound) || errors.Is(err, ErrNoPreview) {
		return false
	}
	var se *statusError
	if errors.As(err, &se) {
		return se.retry
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	return true
}

// statusError 是非 200 的状态码，retry 表示值得再试。
type statusError struct {
	code  int
	retry bool
	what  string
}

func (e *statusError) Error() string { return e.what }

// fetchOnce 发一次请求并解析。bounced 表示 /s/ 被跳到了频道主页。
func fetchOnce(ctx context.Context, c *http.Client, u, base, channel string) (*Page, bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, false, err
	}
	req.Header.Set("User-Agent", defaultUA)
	req.Header.Set("Accept", "text/html,application/xhtml+xml")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.8")

	resp, err := c.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, false, ctx.Err()
		}
		return nil, false, fmt.Errorf("连不上 %s：%w", base, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, false, ErrChannelNotFound
	}
	if resp.StatusCode != http.StatusOK {
		// 429 是限流，5xx 是对面抽风，都值得退避后再试
		retry := resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500
		return nil, false, &statusError{
			code:  resp.StatusCode,
			retry: retry,
			what:  fmt.Sprintf("频道页返回 %d", resp.StatusCode),
		}
	}
	p, err := ParsePage(channel, io.LimitReader(resp.Body, maxPageBytes))
	if err != nil {
		return nil, false, err
	}
	// t.me 对没有网页预览的频道会把 /s/<name> 302 到频道主页 /<name>，
	// http.Client 默认跟随重定向，最终地址是唯一还留着证据的地方。
	bounced := false
	if resp.Request != nil && resp.Request.URL != nil {
		final := strings.TrimRight(resp.Request.URL.Path, "/")
		preview := "/s/" + channel
		bounced = final != preview && !strings.HasPrefix(final, "/s/")
	}
	return p, bounced, nil
}

var (
	selMessage   = cascadia.MustCompile(`.tgme_widget_message`)
	selText      = cascadia.MustCompile(`.tgme_widget_message_text`)
	selTitle     = cascadia.MustCompile(`.tgme_channel_info_header_title`)
	selNotice    = cascadia.MustCompile(`.tgme_page_description, .tgme_page_extra`)
	selTitleTag  = cascadia.MustCompile(`title`)
	selTime      = cascadia.MustCompile(`time`)
	selAnchor    = cascadia.MustCompile(`a`)
	selTimeBlock = cascadia.MustCompile(`.tgme_widget_message_date`)
	selFileTitle = cascadia.MustCompile(`.tgme_widget_message_document_title`)
	selFileSize  = cascadia.MustCompile(`.tgme_widget_message_document_extra`)
)

// ParsePage 拆预览页的 HTML。只认结构，不认样式：t.me 改版最多把选择器换掉，
// 测试里带了一份真实结构的最小样本，改版时这里会先红。
func ParsePage(channel string, r io.Reader) (*Page, error) {
	doc, err := html.Parse(r)
	if err != nil {
		return nil, fmt.Errorf("频道页解析失败: %w", err)
	}
	p := &Page{Channel: channel}
	if n := cascadia.Query(doc, selTitle); n != nil {
		p.Title = strings.TrimSpace(textOf(n))
	}
	// 页面提示：受限/不存在时 t.me 会把原因写在 .tgme_page_description，
	// 再兜一层 <title>（「Telegram: Contact @xxx」），保证诊断信息不为空。
	if n := cascadia.Query(doc, selNotice); n != nil {
		p.Notice = truncate(strings.TrimSpace(textOf(n)), 140)
	}
	if p.Notice == "" {
		if n := cascadia.Query(doc, selTitleTag); n != nil {
			p.Notice = truncate(strings.TrimSpace(textOf(n)), 140)
		}
	}
	for _, m := range cascadia.QueryAll(doc, selMessage) {
		post := Post{Channel: channel}
		// data-post="channel/12345"
		if dp := attr(m, "data-post"); dp != "" {
			if i := strings.LastIndex(dp, "/"); i >= 0 {
				post.ID, _ = strconv.ParseInt(dp[i+1:], 10, 64)
			}
		}
		if n := cascadia.Query(m, selText); n != nil {
			post.Text = strings.TrimSpace(textOf(n))
		}
		// 正文里的 <a href>：链接的真身在这儿，可见文字常常只是「夸克」两个字。
		for _, a := range cascadia.QueryAll(m, selAnchor) {
			href := strings.TrimSpace(attr(a, "href"))
			// 只认得出网盘的链接才收（URLRe 已经是白名单），但不再按「能不能转存」筛：
			// 123、UC、天翼这些存不了，也照样展示，用户自己复制去保存。
			if href == "" || sharelink.DriveOf(href) == "" {
				continue
			}
			u, code := sharelink.Canonical(href)
			if u == "" {
				continue
			}
			post.URLs = append(post.URLs, PostLink{URL: u, Passcode: code})
		}
		if n := cascadia.Query(m, selTime); n != nil {
			if dt := attr(n, "datetime"); dt != "" {
				post.Date, _ = time.Parse(time.RFC3339, dt)
			}
		}
		// 附件：文件名往往就是书名（「诡秘之主 全集.epub」），
		// 纯附件帖以前因为「没链接、没正文」被整条丢掉。
		names := cascadia.QueryAll(m, selFileTitle)
		sizes := cascadia.QueryAll(m, selFileSize)
		for i, n := range names {
			file := PostFile{Name: strings.TrimSpace(textOf(n))}
			if i < len(sizes) {
				file.Size = strings.TrimSpace(textOf(sizes[i]))
			}
			if file.Name != "" {
				post.Files = append(post.Files, file)
			}
		}
		// 服务号消息直接跳过；纯图片帖只要按钮上有网盘链接就不能丢，
		// 只有附件的帖子也要留（文件名就是资源名）
		if post.ID == 0 || (post.Text == "" && len(post.URLs) == 0 && len(post.Files) == 0) {
			continue
		}
		p.Posts = append(p.Posts, post)
	}
	return p, nil
}

// Options 控制抓取范围。
type Options struct {
	Base    string
	Pages   int   // 页数上限，默认 2
	SinceID int64 // 只取 id 更大的帖子（增量同步）
}

// Result 是一次抓取的结果。
type Result struct {
	Channel string
	Title   string
	Pages   int
	Posts   int
	Links   []Link
	MaxID   int64
	Errors  []string
}

// Collect 边翻页边抽链接。
//
// 翻页策略：t.me 支持 ?before=<id> 往更早翻，一页约 20 条。首屏就是最新，
// 所以增量同步只需要判断「这一页最小 id 已经 <= 上次同步到的 id 就停」。
func Collect(ctx context.Context, c *http.Client, channel string, opt Options) (Result, error) {
	res := Result{Channel: strings.TrimPrefix(strings.TrimSpace(channel), "@")}
	if opt.Pages <= 0 {
		opt.Pages = 2
	}
	if opt.Pages > 10 {
		opt.Pages = 10
	}
	seen := make(map[string]bool, 32)
	before := int64(0)
	lastMin := int64(0)

	for page := 1; page <= opt.Pages; page++ {
		p, err := FetchPage(ctx, c, opt.Base, res.Channel, before)
		if err != nil {
			// 第一页就失败说明频道根本抓不到，必须让调用方知道；
			// 往后翻到底（没有更早的帖子）是正常结束，不算错误
			if page == 1 {
				return res, err
			}
			if !errors.Is(err, ErrNoPreview) && !errors.Is(err, ErrChannelNotFound) {
				res.Errors = append(res.Errors, fmt.Sprintf("第 %d 页失败：%v", page, err))
			}
			break
		}
		res.Pages++
		if res.Title == "" {
			res.Title = p.Title
		}
		minID := int64(0)
		for _, post := range p.Posts {
			if post.ID > res.MaxID {
				res.MaxID = post.ID
			}
			if minID == 0 || post.ID < minID {
				minID = post.ID
			}
			if opt.SinceID > 0 && post.ID <= opt.SinceID {
				continue
			}
			res.Posts++
			note := fmt.Sprintf("TG @%s #%d", res.Channel, post.ID)
			// 1) 正文里的裸链接（老形态，仍然有效）
			textHits := sharelink.Extract(post.Text)
			// 帖子里只要有一处抽出书名，就拿来给按钮链接当标题，
			// 这样同一帖的「百度/夸克/阿里」不会各自退化成 link id。
			// 注意：正文常写「百度：https://…」，抽出来的 Title 就是「百度」，
			// 这种网盘名绝不能当书名用，否则整库标题都变成「百度」。
			postTitle := titleFromPostText(post.Text)
			titleHint := ""
			if len(textHits) > 0 && usableTitle(textHits[0].Title) {
				titleHint = textHits[0].Title
			}
			if titleHint == "" {
				titleHint = postTitle
			}
			passHint := ""
			for _, f := range textHits {
				if passHint == "" {
					passHint = f.Passcode
				}
				t := f.Title
				if t == "" || sharelink.IsDriveLabel(t) {
					t = titleHint
				}
				addLink(&res, seen, f.URL, f.Passcode, t, note)
			}
			// 2) 按钮上的 href（真实频道主形态）
			for _, l := range post.URLs {
				code := l.Passcode
				if code == "" {
					code = passHint
				}
				txt := titleHint
				// 附件名比正文猜的书名准得多：「诡秘之主 全集.epub」> 「今日更新」
				if txt == "" && len(post.Files) > 0 {
					txt = fileTitle(post.Files[0].Name)
				}
				addLink(&res, seen, l.URL, code, txt, note)
			}
			// 3) 纯附件帖：没有网盘链接，但资源就在频道里
			if len(post.URLs) == 0 && len(post.Files) > 0 {
				pageURL := fmt.Sprintf("%s/%s/%d", strings.TrimRight(opt.Base, "/"), res.Channel, post.ID)
				if opt.Base == "" {
					pageURL = fmt.Sprintf("%s/%s/%d", DefaultBase, res.Channel, post.ID)
				}
				addAttachment(&res, seen, pageURL, fileTitle(post.Files[0].Name), post.Files[0])
			}
		}
		if minID == 0 {
			break
		}
		if opt.SinceID > 0 && minID <= opt.SinceID {
			break
		}
		// 对面没给更早的帖子（还是这一页），再翻就是死循环
		if minID == lastMin {
			break
		}
		lastMin = minID
		before = minID
	}
	return res, nil
}

// addLink 把一条候选链接清洗后放进结果里，重复的直接吞掉。
// 正文裸链接和按钮 href 走同一条路，避免两套判断各自漂移。
func addLink(res *Result, seen map[string]bool, rawURL, passcode, title, note string) {
	if strings.TrimSpace(rawURL) == "" {
		return
	}
	u, code := sharelink.Canonical(rawURL)
	if u == "" {
		return
	}
	drive := sharelink.DriveOf(u)
	if drive == "" {
		return
	}
	if passcode == "" {
		passcode = code
	}
	if seen[u] {
		return
	}
	seen[u] = true
	if title == "" {
		title = sharelink.TitleFromURL(u)
	}
	res.Links = append(res.Links, Link{
		Title:     title,
		URL:       u,
		Passcode:  passcode,
		DriveType: drive,
		Note:      note,
	})
}

// addAttachment 把「频道直传的附件」记成一条资源。
//
// 它没有网盘链接（转存不了），但书名确实存在——只让它在搜索里出现、
// 点进去跳回原帖，比整条丢掉有用。
func addAttachment(res *Result, seen map[string]bool, pageURL, title string, f PostFile) {
	if title == "" || pageURL == "" || seen[pageURL] {
		return
	}
	seen[pageURL] = true
	note := "频道附件"
	if f.Size != "" {
		note += "：" + f.Size
	}
	res.Links = append(res.Links, Link{
		Title:     title,
		URL:       pageURL,
		DriveType: "tgfile",
		Note:      note,
	})
}

// fileTitle 把附件名洗成书名：「《诡秘之主》全集 精校.epub」→「诡秘之主 全集 精校」。
// 不走 sharelink.CleanTitle：那个函数会剥掉「全集/精校」这类后缀，
// 而附件名里这些词恰恰是有用的版本信息。
func fileTitle(name string) string {
	s := strings.TrimSpace(name)
	if i := strings.LastIndex(s, "."); i > 0 {
		switch strings.ToLower(s[i+1:]) {
		case "epub", "txt", "pdf", "mobi", "azw3", "doc", "docx", "zip", "rar", "7z":
			s = s[:i]
		}
	}
	s = strings.NewReplacer("《", "", "》", "", "【", "", "】", "", "(", "", ")", "", "（", "", "）", "", "[", "", "]", "").Replace(s)
	s = strings.Join(strings.Fields(s), " ")
	return strings.TrimSpace(s)
}

// 频道帖里这些词单独成行时只是「下载入口」的标签，不是书名。
var labelWords = []string{"百度", "夸克", "阿里云盘", "阿里", "115", "迅雷", "网盘",
	"下载", "链接", "提取码", "点击", "复制", "资源", "文档", "合集", "合集下载", "👇", "🔽"}

// usableTitle 判断从正文里抽出来的标题能不能当书名用。
// 「百度」是网盘入口标签，「#杂志」是话题标签，这两种都不能当书名——
// 否则整库标题会退化成「百度」「#杂志」，按书名就再也搜不出来。
func usableTitle(s string) bool {
	t := strings.TrimSpace(s)
	if t == "" || sharelink.IsDriveLabel(t) || strings.HasPrefix(t, "#") {
		return false
	}
	// 一段剧情简介不是书名：影视频道的帖子几乎都带「描述：…」，
	// 拿它当标题，卡片会变成一整段剧情，搜也搜不到。
	if sharelink.IsSynopsis(t) {
		return false
	}
	return true
}

// titleFromPostText 兜底猜书名：频道帖几乎都是「书名 \n 🔽 百度 | 夸克 | 阿里」，
// 逐行跳过纯标签行，取第一行像书名的文字。
func titleFromPostText(text string) string {
	lines := strings.Split(text, "\n")
	// 「名称：xxx」优先：影视频道全靠这个字段，猜出来的永远不如它
	for _, ln := range lines {
		if v, ok := sharelink.LabelValue(strings.TrimSpace(ln)); ok && usableTitle(v) {
			if t := sharelink.CleanTitle(v); t != "" {
				return t
			}
		}
	}
	for _, ln := range lines {
		ln = strings.TrimSpace(ln)
		if ln == "" || isLabelLine(ln) || sharelink.IsDriveLabel(ln) {
			continue
		}
		// 「🏷标签：#心理学 #成长」「📁大小：1.6MB」这类行不是书名
		if strings.HasPrefix(ln, "#") || strings.HasPrefix(ln, "🏷") {
			continue
		}
		if sharelink.IsSynopsis(ln) {
			continue
		}
		if t := sharelink.CleanTitle(ln); t != "" {
			// 描述段落动辄上百字，书名很少超过 40 字；宁可放过，也别把简介当书名
			if len([]rune(t)) <= 40 {
				return t
			}
		}
	}
	return ""
}

func isLabelLine(ln string) bool {
	s := ln
	for _, w := range labelWords {
		s = strings.ReplaceAll(s, w, "")
	}
	s = strings.TrimSpace(strings.Trim(s, " \t-—–|｜·.,，、:：/\\()（）[]【】<>《》"))
	return len([]rune(s)) < 2
}

// truncate 按字符截断，别把多字节的汉字切一半。
func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return strings.TrimSpace(string(r[:n])) + "…"
}

// textOf 把一段 HTML 的正文抽成纯文本，<br> 转成换行。
// 频道的排版几乎全靠 <br>，不转的话「链接」和「提取码」会粘成一行。
func textOf(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(x *html.Node) {
		switch x.Type {
		case html.TextNode:
			b.WriteString(x.Data)
			return
		case html.ElementNode:
			switch x.Data {
			case "br":
				b.WriteString("\n")
				return
			case "script", "style":
				return
			}
		}
		for c := x.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		walk(c)
	}
	return b.String()
}

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}
