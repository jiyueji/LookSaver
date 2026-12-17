// Package pansou 是 PanSou（盘搜）公开接口的客户端。
//
// 它跟电报频道是同一类的「网盘资源来源」：给一个关键词，回一批网盘分享链接。
// 区别在于 PanSou 自己已经聚合了几十个 TG 频道和插件，所以这边只要一次 HTTP。
package pansou

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/jiyueji/LookSaver/internal/sharelink"
)

// DefaultBase 是内置的公开实例。用户可以在来源页改成自建地址。
const DefaultBase = "https://so.252035.xyz"

// Item 是一条网盘分享。
type Item struct {
	Title    string
	URL      string
	Passcode string
	Drive    string // quark / baidu / aliyun / 115 …
	Source   string // PanSou 那边记的来源，例如 tg:Quark_Movies
	At       string // 发布时间，原样透传
}

// Client 带一层短缓存：搜索页和影库可能在同一秒各问一次同一个词。
type Client struct {
	base  string
	http  *http.Client
	mu    sync.Mutex
	cache map[string]cacheItem
	ttl   time.Duration
}

type cacheItem struct {
	items []Item
	at    time.Time
}

func New(base string, c *http.Client) *Client {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	if base == "" {
		base = DefaultBase
	}
	if c == nil {
		c = &http.Client{Timeout: 12 * time.Second}
	}
	return &Client{base: base, http: c, cache: map[string]cacheItem{}, ttl: 30 * time.Minute}
}

func (c *Client) Base() string { return c.base }

type apiResp struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    struct {
		Total        int                  `json:"total"`
		MergedByType map[string][]apiLink `json:"merged_by_type"`
	} `json:"data"`
}

type apiLink struct {
	URL      string `json:"url"`
	Password string `json:"password"`
	Note     string `json:"note"`
	Datetime string `json:"datetime"`
	Source   string `json:"source"`
}

// Search 按关键词搜一次。接口是 GET /api/search?kw=…（POST 也支持，GET 更省事）。
//
// 公开实例会对「刚搜过同一个词」的重复请求回 400，也会偶发 502，
// 所以遇到这类状态码隔 0.8 秒重试一次；再不行就把错误交给上层显示。
func (c *Client) Search(ctx context.Context, kw string) ([]Item, error) {
	kw = strings.TrimSpace(kw)
	if kw == "" {
		return nil, nil
	}
	if it, ok := c.cached(kw); ok {
		return it, nil
	}
	items, err := c.fetch(ctx, kw)
	if err != nil && retryable(err) {
		select {
		case <-ctx.Done():
		case <-time.After(800 * time.Millisecond):
			items, err = c.fetch(ctx, kw)
		}
	}
	if err != nil {
		return nil, err
	}
	c.store(kw, items)
	return items, nil
}

// statusErr 带上状态码，重试判断只看它
type statusErr struct {
	code int
	msg  string
}

func (e statusErr) Error() string { return e.msg }

func retryable(err error) bool {
	var se statusErr
	if !errors.As(err, &se) {
		return false
	}
	switch se.code {
	case http.StatusBadRequest, http.StatusTooManyRequests, http.StatusBadGateway,
		http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	}
	return false
}

func (c *Client) fetch(ctx context.Context, kw string) ([]Item, error) {
	u := c.base + "/api/search?kw=" + url.QueryEscape(kw)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	// 公开实例偶尔会 502 / 限流，读一小段就好，别把整页 HTML 灌进日志
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode != http.StatusOK {
		return nil, statusErr{code: resp.StatusCode, msg: fmt.Sprintf("盘搜返回 %d，稍后再试", resp.StatusCode)}
	}
	var parsed apiResp
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("盘搜返回的不是 JSON（%s）", trunc(string(body), 40))
	}
	if parsed.Code != 0 {
		msg := strings.TrimSpace(parsed.Message)
		if msg == "" {
			msg = "未知错误"
		}
		return nil, fmt.Errorf("盘搜报错：%s", msg)
	}

	items := make([]Item, 0, 64)
	seen := make(map[string]bool, 64)
	for drive, links := range parsed.Data.MergedByType {
		for _, l := range links {
			u := strings.TrimSpace(l.URL)
			if u == "" || seen[u] {
				continue
			}
			d := sharelink.DriveOf(u)
			if d == "" {
				// 磁力、ed2k 这些不是网盘，转存和「复制链接+提取码」都用不上
				if strings.HasPrefix(strings.ToLower(u), "magnet:") {
					continue
				}
				d = strings.ToLower(strings.TrimSpace(drive))
			}
			if d == "" || d == "magnet" {
				continue
			}
			seen[u] = true
			items = append(items, Item{
				Title:    titleOf(l.Note),
				URL:      u,
				Passcode: strings.TrimSpace(l.Password),
				Drive:    d,
				Source:   strings.TrimSpace(l.Source),
				At:       l.Datetime,
			})
		}
	}
	return items, nil
}

func (c *Client) cached(kw string) ([]Item, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	it, ok := c.cache[kw]
	if !ok || time.Since(it.at) > c.ttl {
		return nil, false
	}
	return it.items, true
}

func (c *Client) store(kw string, items []Item) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.cache) > 200 {
		c.cache = map[string]cacheItem{}
	}
	c.cache[kw] = cacheItem{items: items, at: time.Now()}
}

// titleOf 把 PanSou 的 note 洗成标题。
// note 常常是「剧名 全12集 4K」这种，也常常是一整段剧情简介，
// 太长的一律截断——标题栏放不下，按标题匹配也匹配不上。
func titleOf(note string) string {
	t := sharelink.CleanTitle(note)
	if t == "" {
		t = trunc(strings.TrimSpace(note), 40)
	}
	if t == "" {
		return "网盘资源"
	}
	return t
}

func trunc(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= n {
		return string(r)
	}
	return strings.TrimSpace(string(r[:n])) + "…"
}

// 影视 / 音乐的特征词。PanSou 不告诉我们资源是什么类型，
// 只能从标题里猜：猜错最多是卡片上的类型标签不准，不影响链接和转存。
// 注意别把「全集 / 完结」算成影视特征：书也是这么写的（全本完结、全集 epub），
// 会把书误判成影视；宁可留给默认的 book。
var (
	videoMarkers = []string{"4k", "2160", "1080", "720", "hdtv", "web-dl", "webrip", "bluray", "蓝光",
		"电影", "剧集", "电视剧", "综艺", "动漫", "动画", "纪录片", "更至",
		"国语", "中字", "s01", "s02", "第一季", "第二季", "第1季", "hdr", "remux"}
	musicMarkers = []string{"专辑", "单曲", "歌曲", "音乐", "无损", "flac", "mp3", "wav", "ape",
		"ost", "原声", "演唱会", "歌单", "hires"}
)

// GuessKind 猜资源类型：返回 tv / music / book。
// 音乐特征先判：「电影原声 4K」这种两边都像，归到音乐更合理。
func GuessKind(title string) string {
	t := strings.ToLower(strings.TrimSpace(title))
	if t == "" {
		return "book"
	}
	for _, m := range musicMarkers {
		if strings.Contains(t, m) {
			return "music"
		}
	}
	for _, m := range videoMarkers {
		if strings.Contains(t, m) {
			return "tv"
		}
	}
	return "book"
}
