// Package media 是二期的“影 / 音”聚合层。
//
// 一期的 internal/source/legado 把「书」写死在了 BookItem / Chapter 上；
// 二期不重写引擎，而是把结果抽象成 Item（作品）+ Edition（来源版本）+
// Episode（集 / 曲），让影视源、音乐源、站内网盘分享都作为“另一种来源”接进来。
//
// 约定：
//   - 所有出站请求走 netguard，避免源站配置把服务器打进内网；
//   - 搜索结果在进程内缓存 1 小时，详情 / 播放都从这里取，避免重复打源站；
//   - 播放链接一律由本服务签名后下发，前端不直接接触源站地址。
package media

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jiyueji/LookSaver/internal/pansou"

	"github.com/jiyueji/LookSaver/internal/config"
	"github.com/jiyueji/LookSaver/internal/netguard"
	"github.com/jiyueji/LookSaver/internal/store"
)

// Kind 是作品的类型。综艺、动漫都归在“影视”这一级 tab 下，
// 只有 kind 不同，用卡片上的胶囊区分。
type Kind string

const (
	KindMovie   Kind = "movie"
	KindTV      Kind = "tv"
	KindVariety Kind = "variety"
	KindAnime   Kind = "anime"
	KindMusic   Kind = "music"
)

// IsVideo 判断是否属于“影视”一级 tab。
func (k Kind) IsVideo() bool {
	switch k {
	case KindMovie, KindTV, KindVariety, KindAnime:
		return true
	}
	return false
}

// Carrier 是载体，决定卡片上给什么按钮。
const (
	CarrierLive     = "live"     // 在线看 / 听
	CarrierNetdisk  = "netdisk"  // 可转存
	CarrierDownload = "download" // 可下载
)

// Episode 是一集剧 / 一首歌。
// URL 是上游地址；音乐源这里是 "music:<songID>" 占位，播放在服务端再解析。
type Episode struct {
	Idx      int    `json:"idx"`
	Title    string `json:"title"`
	URL      string `json:"-"`
	Duration int    `json:"duration,omitempty"`
}

// Edition 是同一部作品的一个来源版本。
type Edition struct {
	ID       string    `json:"id"`
	Provider string    `json:"provider"`
	Carrier  string    `json:"carrier"`
	Quality  string    `json:"quality"`
	Note     string    `json:"note,omitempty"`
	Size     int64     `json:"size,omitempty"`
	Episodes []Episode `json:"episodes,omitempty"`
	// ShareURL / ShareCode 只有网盘载体才有
	ShareURL  string `json:"shareUrl,omitempty"`
	ShareCode string `json:"shareCode,omitempty"`
	DriveType string `json:"driveType,omitempty"`
}

// Item 是聚合后的“作品”，一部片子 / 一张专辑 / 一首歌一张卡。
type Item struct {
	ID       string    `json:"id"`
	Kind     Kind      `json:"kind"`
	Title    string    `json:"title"`
	Sub      string    `json:"sub,omitempty"`
	Year     int       `json:"year,omitempty"`
	Rating   float64   `json:"rating,omitempty"`
	Poster   string    `json:"poster,omitempty"`
	Overview string    `json:"overview,omitempty"`
	Editions []Edition `json:"editions"`
}

// Counts 给卡片上的三个胶囊用。
type Counts struct {
	Live     int `json:"live"`
	Netdisk  int `json:"netdisk"`
	Download int `json:"download"`
}

func (it *Item) counts() Counts {
	var c Counts
	for _, e := range it.Editions {
		switch e.Carrier {
		case CarrierLive:
			c.Live++
		case CarrierNetdisk:
			c.Netdisk++
		case CarrierDownload:
			c.Download++
		}
	}
	return c
}

// SourceConfig 是一条“源”。写在 data/media_sources.json 里，改完刷新即生效。
//
//	type: cms      —— 苹果CMS v10（api.php/provide/vod）
//	type: jellyfin —— 自建 Jellyfin / Emby 媒体库（需 Token=API Key）
//	type: subsonic —— 自建 Navidrome / Airsonic / Gonic（需 User + Password）
//	type: music    —— NeteaseCloudMusicApi 兼容接口（自带地址）
//	type: shares   —— 站内分享库（无需 base）
//
// 仓库里不带任何源地址，上面几种都需要用户自己填自己的服务。
type SourceConfig struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	Base     string `json:"base"`
	Referer  string `json:"referer,omitempty"`
	Level    string `json:"level,omitempty"`    // 音乐音质档：standard / exhigh / lossless；subsonic 下当 maxBitRate
	Token    string `json:"token,omitempty"`    // jellyfin/emby 的 API Key
	User     string `json:"user,omitempty"`     // subsonic 用户名
	Password string `json:"password,omitempty"` // subsonic 密码（只存在本机配置文件里）
	// Cookie 只给音乐源用（目前是网易云）：登录后带着它去要直链，
	// 免费曲不变，账号有会员时能多拿到一批可播地址。明文存在本机配置文件里。
	Cookie  string `json:"cookie,omitempty"`
	Enabled bool   `json:"enabled"`
	// From 记「这条是怎么来的」：手动加的、TVBox 导入的、某份订阅同步下来的。
	// 订阅同步只更新 From 对得上的条目，用户自己加的永远不动。
	From string `json:"from,omitempty"`
}

type sourcesFile struct {
	Sources []SourceConfig `json:"sources"`
}

// SourceStatus 回给前端：哪个源超时了、哪个源有结果。
type SourceStatus struct {
	Name string `json:"name"`
	// Type 是这条源的类型（cms / jellyfin / emby / subsonic / music / shares）。
	// 前端在「源」面板里靠它分清这是影视源还是音乐源。
	Type string `json:"type,omitempty"`
	// Base 只带域名：同一采集站常被导入成「量子资源」「量子资源2」两条，
	// 前端按域名归并成一行，状态取最好的那条，免得列表里全是同一个站。
	Base    string `json:"base,omitempty"`
	Enabled bool   `json:"enabled"`
	OK      bool   `json:"ok"`
	Count   int    `json:"count"`
	Error   string `json:"error,omitempty"`
	// Cooling 表示这条源在冷却期里、这次搜索根本没打过去。
	// 单独一个字段，前端才不会把它算成「超时」。
	Cooling bool `json:"cooling,omitempty"`
	// Fails 是连续失败次数：冷却中的源上显示「连续失败 4 次」，比只说超时有用。
	Fails int `json:"fails,omitempty"`
}

// SearchResult 是一次搜索的完整回包。
type SearchResult struct {
	Query     string         `json:"query"`
	ElapsedMs int64          `json:"elapsedMs"`
	Items     []Item         `json:"items"`
	Sources   []SourceStatus `json:"sources"`
}

// SourceHealth 是「来源页」对每条源单独体检的结果。
//
// 跟 SourceStatus 的区别：那个是一次搜索里的顺手统计，
// 这个是主动去源站敲一下门，用来在列表里挂红点 / 绿点。
type SourceHealth struct {
	Name      string `json:"name"`
	Type      string `json:"type"`
	Enabled   bool   `json:"enabled"`
	OK        bool   `json:"ok"`
	Count     int    `json:"count"`
	Error     string `json:"error,omitempty"`
	ElapsedMs int64  `json:"elapsedMs"`
}

// ProbeAll 并发体检所有源：拿一个常见词真搜一次，搜得动就算可用。
//
// 为什么用真搜而不是 ping：影视源、音乐源都只有「搜」这一个入口，
// 首页能打开但搜索接口 500 的站很常见，ping 通了等于没说。
func (e *Engine) ProbeAll(ctx context.Context) ([]SourceHealth, error) {
	return e.probe(ctx, nil)
}

// ProbeSelected 只体检指定的几条源（按名字）。
// 列表里点「测这条」用它：24 条源一起测要等十几秒，单条只该等一两秒。
func (e *Engine) ProbeSelected(ctx context.Context, names []string) ([]SourceHealth, error) {
	return e.probe(ctx, names)
}

// probe 是体检的实现。only 为 nil 表示全部；否则按名字过滤，未知名字直接忽略。
func (e *Engine) probe(ctx context.Context, only []string) ([]SourceHealth, error) {
	cfgs, err := e.LoadSources()
	if err != nil {
		return nil, err
	}
	if len(only) > 0 {
		want := make(map[string]bool, len(only))
		for _, n := range only {
			if n = strings.TrimSpace(n); n != "" {
				want[n] = true
			}
		}
		kept := make([]SourceConfig, 0, len(only))
		for _, c := range cfgs {
			if want[c.Name] {
				kept = append(kept, c)
			}
		}
		cfgs = kept
	}
	out := make([]SourceHealth, len(cfgs))
	var wg sync.WaitGroup
	for i, c := range cfgs {
		out[i] = SourceHealth{Name: c.Name, Type: c.Type, Enabled: c.Enabled}
		if !c.Enabled {
			out[i].Error = "已停用"
			continue
		}
		p, perr := e.buildProvider(c)
		if perr != nil {
			out[i].Error = perr.Error()
			continue
		}
		wg.Add(1)
		go func(i int, c SourceConfig, p provider) {
			defer wg.Done()
			// 体检不用等太久：8 秒还没回来，用户在列表里就是等 8 秒。
			// 盘搜是聚合服务，一次要问几十个上游，实测 8~15 秒，给它 25 秒。
			to := 8 * time.Second
			if c.Type == "pansou" {
				to = 25 * time.Second
			}
			cctx, cancel := context.WithTimeout(ctx, to)
			defer cancel()
			start := time.Now()
			items, serr := p.Search(cctx, probeKeyword)
			out[i].ElapsedMs = time.Since(start).Milliseconds()
			// 手动体检的结果也记进冷却账本：测通了立刻解除冷却，
			// 免得用户在列表里看到「测通了」但搜索还在跳过它。
			e.NoteSourceResult(c.Type, c.Name, serr)
			if serr != nil {
				out[i].Error = humanErr(serr)
				return
			}
			out[i].OK = true
			out[i].Count = len(items)
		}(i, c, p)
	}
	wg.Wait()
	return out, nil
}

// probeKeyword 是体检用的搜索词。挑一个各家站点基本都有的片子，
// 搜得到说明接口活着；搜不到但没报错也算活着（只是没这部片）。
const probeKeyword = "流浪地球"

// Engine 持有缓存与出站客户端。
type Engine struct {
	st     *store.Store
	cfg    *config.Config
	guard  *netguard.Guard
	client *http.Client

	mu    sync.Mutex
	cache map[string]cacheEntry

	// 源冷却记账（见 health.go）：搜索失败两次就停用一段时间
	hmu          sync.Mutex
	health       map[string]healthRecord
	healthLoaded bool

	// 直播频道与节目单的进程内缓存（见 iptv.go）
	lmu  sync.Mutex
	live *liveCache
	epg  *epgCache

	// 盘搜客户端按 base 复用：它自带 5 分钟缓存，搜索页和影库各问一次也只打一次上游
	panMu      sync.Mutex
	panClients map[string]*pansou.Client
	// 盘搜专用的出站客户端：回包头超时放宽到 30 秒（见 NewEngine）
	panHTTP *http.Client
}

type cacheEntry struct {
	item    Item
	expires time.Time
}

var ErrNotFound = errors.New("没有这个作品，可能缓存已过期，请重新搜索")

func NewEngine(cfg *config.Config, st *store.Store, guard *netguard.Guard) *Engine {
	tr := guard.Transport(false, 32)
	// 盘搜是聚合服务：一次请求要挨个问几十个上游，回包常要 8~15 秒。
	// 通用 transport 的 12 秒回包头超时对它太紧，单独放宽，别把别处也带慢。
	panTr := guard.Transport(false, 8)
	panTr.TLSHandshakeTimeout = 10 * time.Second
	panTr.ResponseHeaderTimeout = 30 * time.Second
	return &Engine{
		st:    st,
		cfg:   cfg,
		guard: guard,
		client: &http.Client{
			Transport: tr,
			Timeout:   15 * time.Second,
		},
		panHTTP: &http.Client{
			Transport: panTr,
			Timeout:   32 * time.Second,
		},
		cache: make(map[string]cacheEntry),
	}
}

// panClient 复用同一个 base 的盘搜客户端（带缓存）。
func (e *Engine) panClient(base string) *pansou.Client {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	e.panMu.Lock()
	defer e.panMu.Unlock()
	if e.panClients == nil {
		e.panClients = map[string]*pansou.Client{}
	}
	if c, ok := e.panClients[base]; ok {
		return c
	}
	c := pansou.New(base, e.panHTTP)
	e.panClients[base] = c
	return c
}

// SourcesPath 是源配置的位置，跟数据库放同一个目录，方便备份。
func (e *Engine) SourcesPath() string {
	dir := filepath.Dir(e.cfg.DBPath)
	if dir == "" {
		dir = "."
	}
	return filepath.Join(dir, "media_sources.json")
}

// LoadSources 每次都读盘：用户改完 JSON 不用重启服务。
// 文件不存在时返回空列表，不报错——首次启动就是这种状态。
func (e *Engine) LoadSources() ([]SourceConfig, error) {
	raw, err := os.ReadFile(e.SourcesPath())
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var f sourcesFile
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil, fmt.Errorf("解析 %s 失败: %w", e.SourcesPath(), err)
	}
	out := make([]SourceConfig, 0, len(f.Sources))
	for _, s := range f.Sources {
		if strings.TrimSpace(s.Name) == "" {
			continue
		}
		if s.Type != "shares" && strings.TrimSpace(s.Base) == "" {
			continue
		}
		out = append(out, s)
	}
	return out, nil
}

// ValidateSource 在保存时就把明显填错的地方挡下来。
//
// 这些错以前要等用户搜一次、看到「源无响应」才发现，而且不知道错在哪：
// 最典型的是把采集站后台的完整接口地址（.../api.php/provide/vod）当成站根，
// 还有把 LX Music 的 .js 脚本地址当成音乐接口。
func ValidateSource(s SourceConfig) error {
	name := strings.TrimSpace(s.Name)
	if name == "" {
		return errors.New("源名字不能为空")
	}
	base := strings.TrimSpace(s.Base)
	switch s.Type {
	case "cms":
		if base == "" {
			return fmt.Errorf("%s：地址不能为空", name)
		}
		if err := checkHTTPURL(name, base); err != nil {
			return err
		}
	case "music":
		if base == "" {
			return fmt.Errorf("%s：地址不能为空", name)
		}
		if isMusicScript(base) {
			return fmt.Errorf("%s：%w", name, ErrMusicScript)
		}
		if err := checkHTTPURL(name, base); err != nil {
			return err
		}
	case "jellyfin", "emby":
		if base == "" {
			return fmt.Errorf("%s：地址不能为空", name)
		}
		if strings.TrimSpace(s.Token) == "" {
			return fmt.Errorf("%s：Jellyfin / Emby 需要 API Key", name)
		}
	case "subsonic":
		if base == "" {
			return fmt.Errorf("%s：地址不能为空", name)
		}
		if strings.TrimSpace(s.User) == "" || s.Password == "" {
			return fmt.Errorf("%s：Navidrome / Subsonic 需要用户名和密码", name)
		}
	case "shares":
		// 分享库是从已抓到的分享里出结果，不需要地址
	case "pansou":
		// 盘搜：填一个 PanSou 实例的根地址（内置实例已在页面预填）
		if base == "" {
			return fmt.Errorf("%s：地址不能为空", name)
		}
		if err := checkHTTPURL(name, base); err != nil {
			return err
		}
	default:
		return fmt.Errorf("%s：不认识的类型 %q（cms / music / jellyfin / emby / subsonic / shares / pansou）", name, s.Type)
	}
	return nil
}

func checkHTTPURL(name, base string) error {
	u, err := url.Parse(base)
	if err != nil || u.Host == "" {
		return fmt.Errorf("%s：地址要写完整，带上 http:// 或 https://", name)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("%s：只支持 http / https 地址", name)
	}
	return nil
}

// SaveSources 供设置页写入。enabled 缺省视为 true，避免手写 JSON 时漏字段。
//
// 这里不再做 ValidateSource：校验收在 API 那一层，只针对新加 / 改过的源。
// 否则配置里存着一条历史遗留的坏源（例如早先收下的 LX 脚本），
// 整份覆盖写会被它永久卡住，连删它都删不掉。
func (e *Engine) SaveSources(list []SourceConfig) error {
	f := sourcesFile{Sources: list}
	raw, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(e.SourcesPath()), 0o755); err != nil {
		return err
	}
	return os.WriteFile(e.SourcesPath(), raw, 0o644)
}

// SetSourcesEnabled 按名字批量启停源，返回实际改了几条。
// 搜索页的源状态弹窗用它：连着失败的站当场关掉，不用跳去来源页翻。
func (e *Engine) SetSourcesEnabled(names []string, enabled bool) (int, error) {
	want := make(map[string]bool, len(names))
	for _, n := range names {
		if n = strings.TrimSpace(n); n != "" {
			want[n] = true
		}
	}
	if len(want) == 0 {
		return 0, nil
	}
	cfgs, err := e.LoadSources()
	if err != nil {
		return 0, err
	}
	n := 0
	for i := range cfgs {
		if want[cfgs[i].Name] && cfgs[i].Enabled != enabled {
			cfgs[i].Enabled = enabled
			n++
		}
	}
	if n == 0 {
		return 0, nil
	}
	return n, e.SaveSources(cfgs)
}

// humanErr 把 Go 的网络错误翻成人话。
//
// 搜不到东西时用户最先看到的就是这句话，原文是
// "dial tcp: lookup x.com: no such host" 这种，等于没说。
func humanErr(err error) string {
	if err == nil {
		return ""
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return "域名解析不了（这台电脑找不到这个站，可能已停用或需要代理）"
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) ||
		strings.Contains(err.Error(), "timeout") || strings.Contains(err.Error(), "Client.Timeout") {
		return "超时：源站一直没回应"
	}
	msg := err.Error()
	switch {
	case strings.Contains(msg, "connection refused"),
		strings.Contains(msg, "connectex"),
		strings.Contains(msg, "actively refused"),
		strings.Contains(msg, "A connection attempt failed"):
		return "连不上：端口没开或被防火墙挡了"
	case strings.Contains(msg, "no such host"):
		return "域名解析不了（可能已停用或需要代理）"
	case strings.Contains(msg, "certificate"):
		return "HTTPS 证书不对（源站证书过期或自签）"
	case strings.Contains(msg, "源站返回 404"), strings.Contains(msg, "返回 404"):
		return "接口地址不对（404）：检查 /api.php/provide/vod 有没有拼错，或这个站换了接口"
	case strings.Contains(msg, "返回 403"):
		return "源站拒绝访问（403）：可能挡了非常规请求"
	}
	return msg
}

// provider 是所有源实现的公共接口。
type provider interface {
	Name() string
	Search(ctx context.Context, q string) ([]Item, error)
}

func (e *Engine) buildProvider(s SourceConfig) (provider, error) {
	switch s.Type {
	case "cms":
		return newCMS(s, e.client), nil
	case "jellyfin", "emby":
		return newJellyfin(s, e.client), nil
	case "subsonic":
		return newSubsonic(s, e.client), nil
	case "music":
		return newMusic(s, e.client), nil
	case "shares":
		return newShares(s, e.st), nil
	case "pansou":
		return newPanSou(s, e.panClient(s.Base)), nil
	}
	return nil, fmt.Errorf("未知的源类型 %q", s.Type)
}

// Search 并发打所有源，再按“作品”聚合。
// 单个源失败不影响整体：影视源挂掉是常态，前端会显示“N 个源超时”。
func (e *Engine) Search(ctx context.Context, q string) (SearchResult, error) {
	start := time.Now()
	cfgs, err := e.LoadSources()
	if err != nil {
		return SearchResult{}, err
	}
	q = strings.TrimSpace(q)
	if q == "" {
		return SearchResult{Query: q, Items: []Item{}, Sources: []SourceStatus{}}, nil
	}

	type partial struct {
		idx     int
		items   []Item
		err     error
		srcName string
		srcType string
		srcBase string
		cooling bool
	}
	var ps []partial
	var mu sync.Mutex
	var wg sync.WaitGroup

	for i, c := range cfgs {
		if !c.Enabled {
			continue
		}
		// 冷却中的源直接跳过：它的失败是上一轮已经确认过的，
		// 再打一次只是让整页多等 8 秒。到期的（Until 过了）自然放出去。
		if d, cooling := e.CoolingOf(c.Type, c.Name); cooling {
			ps = append(ps, partial{
				idx: i, srcName: c.Name, srcType: c.Type, srcBase: c.Base, cooling: true,
				err: fmt.Errorf("冷却中：%s后自动重试", humanDuration(d)),
			})
			continue
		}
		p, perr := e.buildProvider(c)
		if perr != nil {
			continue
		}
		wg.Add(1)
		go func(i int, c SourceConfig, p provider) {
			defer wg.Done()
			// 单源 8 秒：采集站经常挂着一半，不能拖累整页
			cctx, cancel := context.WithTimeout(ctx, 8*time.Second)
			defer cancel()
			items, err := p.Search(cctx, q)
			if err == nil {
				// 搜得动就把之前的失败记录清掉
				e.NoteSourceResult(c.Type, c.Name, nil)
			} else {
				e.NoteSourceResult(c.Type, c.Name, err)
			}
			mu.Lock()
			ps = append(ps, partial{idx: i, items: items, err: err, srcName: c.Name, srcType: c.Type, srcBase: c.Base})
			mu.Unlock()
		}(i, c, p)
	}
	wg.Wait()

	// 按配置顺序输出源状态，前端展示更稳定
	sort.Slice(ps, func(i, j int) bool { return ps[i].idx < ps[j].idx })

	result := SearchResult{Query: q, Sources: make([]SourceStatus, 0, len(ps))}
	bucket := map[string]*Item{}
	var order []string
	var pending []Item
	for _, p := range ps {
		st := SourceStatus{
			Name: p.srcName, Type: p.srcType, Base: hostOf(p.srcBase),
			Enabled: true, OK: p.err == nil, Count: len(p.items), Cooling: p.cooling,
			Fails: e.FailsOf(p.srcType, p.srcName),
		}
		if p.err != nil {
			st.Error = humanErr(p.err)
		}
		result.Sources = append(result.Sources, st)
		for _, it := range p.items {
			if it.Kind == "" {
				pending = append(pending, it)
				continue
			}
			key := aggKey(it)
			if cur, ok := bucket[key]; ok {
				cur.Editions = append(cur.Editions, it.Editions...)
				if cur.Poster == "" {
					cur.Poster = it.Poster
				}
				if cur.Overview == "" {
					cur.Overview = it.Overview
				}
				if cur.Rating == 0 {
					cur.Rating = it.Rating
				}
				continue
			}
			cp := it
			cp.Editions = append([]Edition(nil), it.Editions...)
			bucket[key] = &cp
			order = append(order, key)
		}
	}

	// 把不定类型的分享按标题挂到同名作品上（影视 / 综艺 / 音乐都用得上）。
	// 挂不上的直接丢弃：书籍方向的分享由一期找书页负责。
	for _, s := range pending {
		for _, k := range order {
			if titleMatch(s.Title, bucket[k].Title) {
				bucket[k].Editions = append(bucket[k].Editions, s.Editions...)
				break
			}
		}
	}

	result.Items = make([]Item, 0, len(order))
	for _, k := range order {
		it := bucket[k]
		// 同一部片子可能被两个采集站同时命中，标题可能带「HD」「国语」之类后缀，
		// 这里只做一次去重：同 provider + 同清晰度的版本行只留第一条。
		it.Editions = dedupeEditions(it.Editions)
		it.ID = workID(k)
		for ei := range it.Editions {
			it.Editions[ei].ID = fmt.Sprintf("%s.%d", it.ID, ei)
		}
		e.put(*it)
		result.Items = append(result.Items, *it)
	}

	sortItems(result.Items)
	result.ElapsedMs = time.Since(start).Milliseconds()
	return result, nil
}

func dedupeEditions(in []Edition) []Edition {
	seen := map[string]bool{}
	out := in[:0]
	for _, e := range in {
		// 同一个源的多条线路清晰度常常一样，所以要拿首集地址一起做键，
		// 只用 provider+quality 会把整条备线干掉。
		k := e.Provider + "|" + e.Quality
		if e.Carrier == CarrierNetdisk {
			// 网盘线路的关键是链接本身：同一条片子可能有三条夸克分享，
			// 以前按 provider+quality 去重会把后两条吞掉，用户就只剩一个链接。
			k += "|" + e.ShareURL
		} else if len(e.Episodes) > 0 {
			k += "|" + e.Episodes[0].URL
		}
		if k == e.Provider+"|"+e.Quality {
			k += "|" + e.Note
		}
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, e)
	}
	return out
}

// hostOf 从源地址里取域名，给前端「同一站点多条线」归并用。
func hostOf(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		if u2, err2 := url.Parse("http://" + raw); err2 == nil {
			return u2.Hostname()
		}
		return ""
	}
	return u.Hostname()
}

// sortItems：能立刻看的排前面，其次看评分，最后按标题，避免每次顺序抖动。
func sortItems(items []Item) {
	sort.SliceStable(items, func(i, j int) bool {
		ci, cj := items[i].counts(), items[j].counts()
		ai, aj := 0, 0
		if ci.Live > 0 {
			ai = 2
		} else if ci.Netdisk > 0 {
			ai = 1
		}
		if cj.Live > 0 {
			aj = 2
		} else if cj.Netdisk > 0 {
			aj = 1
		}
		if ai != aj {
			return ai > aj
		}
		if items[i].Rating != items[j].Rating {
			return items[i].Rating > items[j].Rating
		}
		return items[i].Title < items[j].Title
	})
}

var nonWord = regexp.MustCompile(`[\s\-_:：·・,，。.、!！?？()（）\[\]【】"'“”‘’/\\|]+`)

// normTitle 去掉标点和空白，用于聚合与匹配。
func normTitle(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = nonWord.ReplaceAllString(s, "")
	return s
}

// aggKey 是聚合键：类型 + 归一标题 + 年份。
// 年份为 0 时不参与，避免同一个作品因为一边没写年份被拆成两条。
func aggKey(it Item) string {
	k := string(it.Kind) + "|" + normTitle(it.Title)
	if it.Year > 0 {
		k += fmt.Sprintf("|%d", it.Year)
	}
	return k
}

func workID(key string) string {
	h := fnv.New64a()
	_, _ = h.Write([]byte(key))
	return base64.RawURLEncoding.EncodeToString(h.Sum(nil)[:9])
}

// Get 从缓存取详情，缓存过期就当作不存在，让前端提示重新搜索。
func (e *Engine) Get(id string) (Item, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	ent, ok := e.cache[id]
	if !ok || time.Now().After(ent.expires) {
		return Item{}, ErrNotFound
	}
	return ent.item, nil
}

func (e *Engine) put(it Item) {
	e.mu.Lock()
	defer e.mu.Unlock()
	// 顺手清掉过期项，缓存规模受“一次搜索的作品数”约束，不会无限涨
	if len(e.cache) > 4096 {
		now := time.Now()
		for k, v := range e.cache {
			if now.After(v.expires) {
				delete(e.cache, k)
			}
		}
	}
	e.cache[it.ID] = cacheEntry{item: it, expires: time.Now().Add(time.Hour)}
}

// ---- 播放链接签名 ----
//
// <video>/<audio> 带不了 Authorization 头，所以播放地址自带签名：
// 签名里绑定了参数与过期时间，泄露一个链接最多也就能看这一个文件，且 2 小时后失效。

func (e *Engine) sign(payload string, exp int64) string {
	mac := hmac.New(sha256.New, []byte(e.cfg.Secret))
	fmt.Fprintf(mac, "%s|%d", payload, exp)
	return hex.EncodeToString(mac.Sum(nil))[:32]
}

// SignPath 生成带 exp/sig 的查询串，供前端拼到播放地址后面。
func (e *Engine) SignPath(payload string, ttl time.Duration) (string, int64) {
	exp := time.Now().Add(ttl).Unix()
	return e.sign(payload, exp), exp
}

// Verify 校验签名。空 secret 时一律拒绝，宁可播不了也别放开。
func (e *Engine) Verify(payload, sig string, exp int64) bool {
	if e.cfg.Secret == "" || sig == "" {
		return false
	}
	if time.Now().Unix() > exp {
		return false
	}
	return hmac.Equal([]byte(e.sign(payload, exp)), []byte(sig))
}

// B64 把上游 URL 放进查询串时用，避免二次转义把地址弄坏。
func B64(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }

func B64Decode(s string) (string, error) {
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// sourceByName 取配置，播放时要用它的 Referer。
func (e *Engine) sourceByName(name string) (SourceConfig, bool) {
	cfgs, err := e.LoadSources()
	if err != nil {
		return SourceConfig{}, false
	}
	for _, c := range cfgs {
		if c.Name == name {
			return c, true
		}
	}
	return SourceConfig{}, false
}

// splits 是采集站 vod_play_url 的固定分隔符。
// 线路之间用 $$$，集之间用 #，集名与地址之间用 $。
func splitPlayList(s string) [][]Episode {
	var out [][]Episode
	for _, line := range strings.Split(s, "$$$") {
		var eps []Episode
		for i, seg := range strings.Split(line, "#") {
			seg = strings.TrimSpace(seg)
			if seg == "" {
				continue
			}
			title, url := seg, ""
			if p := strings.LastIndex(seg, "$"); p >= 0 {
				title, url = seg[:p], seg[p+1:]
			}
			if url == "" {
				continue
			}
			if strings.HasPrefix(url, "http") || strings.HasPrefix(url, "//") {
				if strings.HasPrefix(url, "//") {
					url = "https:" + url
				}
			} else {
				continue
			}
			eps = append(eps, Episode{Idx: i + 1, Title: strings.TrimSpace(title), URL: url})
		}
		if len(eps) > 0 {
			out = append(out, eps)
		}
	}
	return out
}

// guessKind 从采集站的类型名猜 Kind，猜不到就按剧集处理（采集站以剧为主）。
func guessKind(typeName, remarks string) Kind {
	t := typeName + " " + remarks
	switch {
	case strings.Contains(t, "综艺"):
		return KindVariety
	case strings.Contains(t, "动漫") || strings.Contains(t, "动画"):
		return KindAnime
	case strings.Contains(t, "电影") || strings.Contains(t, "片"):
		return KindMovie
	default:
		return KindTV
	}
}

// newHTTPClientFor 给某个源单独造客户端（带 Referer 的请求由调用方设置）。
func newHTTPClientFor(g *netguard.Guard) *http.Client {
	return &http.Client{Transport: g.Transport(false, 16), Timeout: 15 * time.Second}
}
