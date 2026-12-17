package media

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// music 对接 NeteaseCloudMusicApi（社区维护的那套 HTTP 服务）的通用字段。
// 自己搭一份 `NeteaseCloudMusicApi` 或任何兼容实现，把 base 填进来即可。
//
//	GET {base}/search?keywords=晴天&type=1&limit=20
//	GET {base}/song/url/v1?id=186016&level=exhigh
//
// 搜索结果只给元信息，真正的播放直链等到点“播放”时再解析：
// 直链有时效（通常几十分钟），提前取会全部失效。
type music struct {
	cfg SourceConfig
	c   *http.Client
}

func newMusic(cfg SourceConfig, c *http.Client) *music { return &music{cfg: cfg, c: c} }

func (p *music) Name() string { return p.cfg.Name }

type musicSearchResp struct {
	Result struct {
		Songs []struct {
			ID      flexString `json:"id"`
			Name    string     `json:"name"`
			Artists []struct {
				Name string `json:"name"`
			} `json:"artists"`
			Album struct {
				ID     flexString `json:"id"`
				Name   string     `json:"name"`
				PicURL string     `json:"picUrl"`
			} `json:"album"`
			Duration int      `json:"duration"`
			Alias    []string `json:"alias"`
		} `json:"songs"`
		SongCount int `json:"songCount"`
	} `json:"result"`
	Code int    `json:"code"`
	Msg  string `json:"msg"`
}

// ErrMusicScript 是「填了一个 LX Music 之类的自定义源脚本」时给的提示。
//
// 那类源（github 上那些 /xxx/latest.js）是跑在 LX 客户端里的 JS 插件，
// 不是 HTTP 接口：它靠客户端注入的歌单、搜索、解密能力干活，本身没有
// 「/search?keywords=」这种入口。粘进这里必然搜不到东西。
var ErrMusicScript = errors.New(
	"这是一个 LX Music 的自定义源脚本（.js），不是 HTTP 接口：它只能在 LX 客户端里跑，本程序没法执行。音乐源请填 NeteaseCloudMusicApi 兼容接口的根地址，或改用 Navidrome（类型选 Subsonic）",
)

// 判一下用户填的是不是脚本地址，好早点给出人话，而不是等一个 JSON 解析失败
func isMusicScript(base string) bool {
	b := strings.ToLower(strings.TrimSpace(base))
	if i := strings.IndexAny(b, "?#"); i >= 0 {
		b = b[:i]
	}
	return strings.HasSuffix(b, ".js")
}

func (p *music) base(q string) string {
	return strings.TrimRight(p.cfg.Base, "/") + q
}

func (p *music) get(ctx context.Context, u string, dst any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 LookSaver/2.0")
	if ck := strings.TrimSpace(p.cfg.Cookie); ck != "" {
		// 登录态是拿到会员曲直链的前提，抓搜索接口时带上也无害
		req.Header.Set("Cookie", ck)
	}
	if neteaseWeb(p.cfg.Base) {
		req.Header.Set("Referer", "https://music.163.com/")
	}
	resp, err := p.c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("音乐接口返回 %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	if err := json.Unmarshal(body, dst); err != nil {
		head := strings.TrimSpace(string(body[:min(len(body), 240)]))
		switch {
		case strings.HasPrefix(head, "<"):
			return fmt.Errorf("这个地址返回的是网页（HTML），不是接口：检查是不是填成了站点首页")
		case strings.Contains(head, "function") || strings.Contains(head, "lx."):
			return ErrMusicScript
		}
		return fmt.Errorf("返回的不是音乐接口的 JSON：%w", err)
	}
	return nil
}

// neteaseWeb 判断这条源是不是「网易云官网直连」模式。
//
// 用户随手粘一个 https://music.163.com 就能搜、能听，不用先自己部署
// NeteaseCloudMusicApi；只有需要更高音质或登录态时才需要自建。
func neteaseWeb(base string) bool {
	return strings.Contains(strings.ToLower(base), "music.163.com")
}

func (p *music) Search(ctx context.Context, q string) ([]Item, error) {
	if isMusicScript(p.cfg.Base) {
		return nil, ErrMusicScript
	}
	var r musicSearchResp
	u := p.base("/search?type=1&limit=20&keywords=" + url.QueryEscape(q))
	if neteaseWeb(p.cfg.Base) {
		// 官网老接口：/api/search/get?s=...&type=1&limit=20
		u = p.base("/api/search/get?type=1&limit=20&s=" + url.QueryEscape(q))
	}
	if err := p.get(ctx, u, &r); err != nil {
		return nil, err
	}
	if len(r.Result.Songs) == 0 {
		return nil, nil
	}

	out := make([]Item, 0, len(r.Result.Songs))
	for _, s := range r.Result.Songs {
		if strings.TrimSpace(s.Name) == "" {
			continue
		}
		var artists []string
		for _, a := range s.Artists {
			if strings.TrimSpace(a.Name) != "" {
				artists = append(artists, a.Name)
			}
		}
		sub := strings.Join(artists, " / ")
		if s.Album.Name != "" {
			sub = strings.TrimSpace(sub + " · 《" + s.Album.Name + "》")
		}
		title := s.Name
		if len(s.Alias) > 0 && s.Alias[0] != "" {
			title = s.Name + "（" + s.Alias[0] + "）"
		}

		it := Item{
			Kind:   KindMusic,
			Title:  title,
			Sub:    sub,
			Poster: s.Album.PicURL,
			Editions: []Edition{{
				Provider: p.cfg.Name,
				Carrier:  CarrierLive,
				Quality:  qualityLabel(p.cfg.Level),
				Note:     "在线听 · " + strings.Join(artists, " / "),
				Size:     0,
				Episodes: []Episode{{
					Idx:      1,
					Title:    s.Name,
					URL:      "music:" + string(s.ID),
					Duration: s.Duration / 1000,
				}},
			}},
		}
		out = append(out, it)
	}
	return out, nil
}

func qualityLabel(level string) string {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "lossless", "hires":
		return "FLAC"
	case "exhigh":
		return "320k"
	case "higher":
		return "192k"
	case "standard":
		return "128k"
	}
	return "320k"
}

type songURLResp struct {
	Data []struct {
		ID   flexString `json:"id"`
		URL  string     `json:"url"`
		BR   int        `json:"br"`
		Size int        `json:"size"`
		Code int        `json:"code"`
	} `json:"data"`
	Code int `json:"code"`
}

// resolve 把 songID 换成真实播放直链。直链有时效，所以只在播放那一刻调用。
func (p *music) resolve(ctx context.Context, songID string) (string, int, error) {
	// 官网模式不用再问一次接口：/song/media/outer/url 会 302 到 mp3，
	// 302 交给取流那一层跟随，免得这里先把整首歌拉下来。
	if neteaseWeb(p.cfg.Base) {
		out := strings.TrimRight(p.cfg.Base, "/") + "/song/media/outer/url?id=" + url.QueryEscape(songID) + ".mp3"
		return out, 320000, nil
	}
	level := p.cfg.Level
	if level == "" {
		level = "exhigh"
	}
	var r songURLResp
	u := p.base("/song/url/v1?level=" + url.QueryEscape(level) + "&id=" + url.QueryEscape(songID))
	if err := p.get(ctx, u, &r); err != nil {
		return "", 0, err
	}
	if len(r.Data) == 0 || r.Data[0].URL == "" {
		return "", 0, fmt.Errorf("这首歌没有可播放的直链（可能是会员曲或无版权）")
	}
	return r.Data[0].URL, r.Data[0].BR, nil
}

// ResolveAudio 是给 API 层用的：按源名找到配置，再解析出直链。
func (e *Engine) ResolveAudio(ctx context.Context, providerName, songID string) (string, error) {
	cfg, ok := e.sourceByName(providerName)
	if !ok {
		return "", fmt.Errorf("找不到音乐源 %q", providerName)
	}
	p := newMusic(cfg, e.client)
	u, _, err := p.resolve(ctx, songID)
	return u, err
}

/* ---------- 歌词 ---------- */

type lyricResp struct {
	Lrc struct {
		Lyric string `json:"lyric"`
	} `json:"lrc"`
	Tlyric struct {
		Lyric string `json:"lyric"`
	} `json:"tlyric"`
}

// Lyric 取一首歌的 LRC。官网和兼容接口的路径不一样，返回的 JSON 形状倒是同一个。
func (p *music) Lyric(ctx context.Context, songID string) (string, string, error) {
	if isMusicScript(p.cfg.Base) {
		return "", "", ErrMusicScript
	}
	var u string
	if neteaseWeb(p.cfg.Base) {
		u = p.base("/api/song/lyric?id=" + url.QueryEscape(songID) + "&lv=1&kv=1&tv=-1")
	} else {
		u = p.base("/lyric?id=" + url.QueryEscape(songID))
	}
	var r lyricResp
	if err := p.get(ctx, u, &r); err != nil {
		return "", "", err
	}
	if strings.TrimSpace(r.Lrc.Lyric) == "" {
		return "", "", fmt.Errorf("这首歌没有歌词")
	}
	return r.Lrc.Lyric, r.Tlyric.Lyric, nil
}

// Lyric 按作品 + 线路 + 集号取歌词。只有音乐有；非音乐直接说清楚，
// 免得前端拿到空字符串还得猜。
func (e *Engine) Lyric(ctx context.Context, itemID string, edition, ep int) (string, string, error) {
	it, err := e.Get(itemID)
	if err != nil {
		return "", "", err
	}
	if it.Kind != KindMusic {
		return "", "", fmt.Errorf("只有音乐作品有歌词")
	}
	if len(it.Editions) == 0 {
		return "", "", fmt.Errorf("这个作品没有可播线路")
	}
	// 前端拿不到确切线路时给 0；越界就退回第一条，别让歌词因此取不到
	if edition < 0 || edition >= len(it.Editions) {
		edition = 0
	}
	// 同一个歌名的几条线路常常指向不同版本（原唱 / 翻唱），只有部分有歌词。
	// 先试当前线路，取不到再顺着其它线路找一遍，够三次就停——
	// 别为了歌词把每个源都打一遍。
	try := make([]int, 0, len(it.Editions))
	try = append(try, edition)
	for i := range it.Editions {
		if i != edition {
			try = append(try, i)
		}
	}
	if len(try) > 3 {
		try = try[:3]
	}
	var lastErr error
	for _, ei := range try {
		ed := it.Editions[ei]
		if len(ed.Episodes) == 0 {
			continue
		}
		target := ed.Episodes[0]
		for _, x := range ed.Episodes {
			if x.Idx == ep {
				target = x
				break
			}
		}
		songID := strings.TrimPrefix(strings.TrimSpace(target.URL), "music:")
		if songID == "" {
			continue
		}
		lrc, tl, err := e.LyricBySong(ctx, ed.Provider, songID)
		if err == nil {
			return lrc, tl, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("这首歌没有歌词")
	}
	return "", "", lastErr
}

// LyricBySong 是给库内条目准备的入口：库里存的地址本来就是 music:<songID>，
// 不用为了拿一句歌词再把作品缓存翻一遍。
func (e *Engine) LyricBySong(ctx context.Context, providerName, songID string) (string, string, error) {
	songID = strings.TrimPrefix(strings.TrimSpace(songID), "music:")
	if songID == "" {
		return "", "", fmt.Errorf("这条曲目没有歌曲 id")
	}
	cfg, ok := e.sourceByName(providerName)
	if !ok {
		return "", "", fmt.Errorf("找不到音乐源 %q", providerName)
	}
	p := newMusic(cfg, e.client)
	p.cfg.Cookie = cfg.Cookie
	return p.Lyric(ctx, songID)
}

func atoiSafe(s string) int {
	v, _ := strconv.Atoi(strings.TrimSpace(s))
	return v
}
