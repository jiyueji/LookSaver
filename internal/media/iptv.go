package media

// 直播（IPTV）：读一份 M3U 播放列表 + 一份 XMLTV 节目单。
//
// 为什么放在影音层：播放链路是完全一样的（HLS 代理 + 签名 + 跨域 Referer），
// 单开一套只会有两份要维护的 m3u8 重写逻辑。
//
// 边界：这里只做「播放列表 + 节目单」。
// 内置的推荐源在 recommend_live.go 里，都是公开可访问的 M3U / TXT，
// 而且点一下才启用——不会替用户偷偷连任何地址。

import (
	"bufio"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// LiveConfig 是 data/iptv.json 的内容。
type LiveConfig struct {
	Enabled bool `json:"enabled"`
	// Playlist 是 M3U / M3U8 播放列表地址，也可以直接填 m3u 文本
	Playlist string `json:"playlist"`
	// EPG 是 XMLTV 节目单地址（可选）。没有就只显示频道，不显示节目
	EPG string `json:"epg"`
}

// Channel 是一个频道。ID 用来在节目单里对上号。
type Channel struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Group string `json:"group"`
	Logo  string `json:"logo"`
	URL   string `json:"url"`
}

// Program 是节目单里的一条。
type Program struct {
	Title string `json:"title"`
	Start int64  `json:"start"`
	Stop  int64  `json:"stop"`
}

// ChannelEPG 是一个频道的「正在播 + 接下来」。
type ChannelEPG struct {
	Now      *Program  `json:"now,omitempty"`
	Next     *Program  `json:"next,omitempty"`
	Upcoming []Program `json:"upcoming,omitempty"`
	Progress float64   `json:"progress,omitempty"`
}

type liveCache struct {
	channels []Channel
	at       time.Time
}

const liveTTL = 30 * time.Minute

func (e *Engine) LivePath() string {
	return filepath.Join(filepath.Dir(e.SourcesPath()), "iptv.json")
}

func (e *Engine) LoadLiveConfig() (LiveConfig, error) {
	raw, err := os.ReadFile(e.LivePath())
	if err != nil {
		if os.IsNotExist(err) {
			return LiveConfig{}, nil
		}
		return LiveConfig{}, err
	}
	var c LiveConfig
	if err := json.Unmarshal(raw, &c); err != nil {
		return LiveConfig{}, fmt.Errorf("iptv.json 格式不对：%w", err)
	}
	return c, nil
}

func (e *Engine) SaveLiveConfig(c LiveConfig) error {
	c.Playlist = strings.TrimSpace(c.Playlist)
	c.EPG = strings.TrimSpace(c.EPG)
	raw, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(e.LivePath()), 0o755); err != nil {
		return err
	}
	return os.WriteFile(e.LivePath(), raw, 0o600)
}

// ParseM3U 从 M3U 文本里抠出频道。
// 只认 #EXTINF 里常见的三个属性：tvg-id / tvg-logo / group-title。
func ParseM3U(text string) []Channel {
	out := make([]Channel, 0, 64)
	var cur *Channel
	sc := bufio.NewScanner(strings.NewReader(text))
	sc.Buffer(make([]byte, 0, 64*1024), 4<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "#EXTINF:") {
			c := Channel{}
			meta := line
			if i := strings.Index(line, ","); i >= 0 {
				c.Name = strings.TrimSpace(line[i+1:])
				meta = line[:i]
			}
			c.ID = attrOf(meta, "tvg-id")
			c.Logo = attrOf(meta, "tvg-logo")
			c.Group = attrOf(meta, "group-title")
			if c.ID == "" {
				c.ID = c.Name
			}
			cur = &c
			continue
		}
		if strings.HasPrefix(line, "#") {
			continue
		}
		if cur == nil {
			continue
		}
		cur.URL = line
		if cur.Name == "" {
			cur.Name = clipURL(line)
		}
		out = append(out, *cur)
		cur = nil
	}
	return out
}

// attrOf 从 #EXTINF 的属性段里取 key="value"。
func attrOf(meta, key string) string {
	k := key + `="`
	i := strings.Index(meta, k)
	if i < 0 {
		return ""
	}
	rest := meta[i+len(k):]
	if j := strings.Index(rest, `"`); j >= 0 {
		return rest[:j]
	}
	return ""
}

// maxLiveChannels 是单次解析的上限。
// 有些公开列表有 5000+ 条，全塞给前端光按钮就卡死了，超出部分直接截断。
const maxLiveChannels = 2000

// ParseLivePlaylist 认两种格式，按内容自己判断，不需要用户选：
//   - M3U：以 #EXTM3U 开头，频道信息在 #EXTINF 里
//   - TXT：TVBox 那种「分组名,#genre#」+「频道名,地址」的纯文本
func ParseLivePlaylist(text string) []Channel {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	if strings.Contains(text, "#EXTM3U") || strings.Contains(text, "#EXTINF:") {
		return trimChannels(ParseM3U(text))
	}
	return trimChannels(ParseLiveTXT(text))
}

func trimChannels(list []Channel) []Channel {
	if len(list) > maxLiveChannels {
		return list[:maxLiveChannels]
	}
	return list
}

// ParseLiveTXT 解析 TVBox 的 txt 直播源：
//
//	央视频道,#genre#
//	CCTV-1,http://example.com/cctv1.m3u8
//	CCTV-2,http://a.m3u8#http://b.m3u8
//
// 一个频道多个地址用 # 分隔时只取第一个；名字里带逗号的情况很少，按第一个逗号切。
func ParseLiveTXT(text string) []Channel {
	out := make([]Channel, 0, 64)
	group := ""
	sc := bufio.NewScanner(strings.NewReader(text))
	sc.Buffer(make([]byte, 0, 64*1024), 4<<20)
	for sc.Scan() {
		line := strings.TrimSpace(strings.TrimPrefix(sc.Text(), "\ufeff"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasSuffix(line, ",#genre#") {
			group = strings.TrimSpace(strings.TrimSuffix(line, ",#genre#"))
			continue
		}
		i := strings.Index(line, ",")
		if i <= 0 {
			continue
		}
		name := strings.TrimSpace(line[:i])
		rest := strings.TrimSpace(line[i+1:])
		if name == "" || !strings.HasPrefix(rest, "http") {
			continue
		}
		if j := strings.Index(rest, "#"); j >= 0 {
			rest = strings.TrimSpace(rest[:j])
		}
		if rest == "" {
			continue
		}
		out = append(out, Channel{ID: name, Name: name, Group: group, URL: rest})
	}
	return out
}

// RefreshLive 重新拉播放列表，返回频道数。
func (e *Engine) RefreshLive(ctx context.Context) (int, error) {
	cfg, err := e.LoadLiveConfig()
	if err != nil {
		return 0, err
	}
	if !cfg.Enabled {
		return 0, errors.New("直播还没启用：先在设置里打开并填一个播放列表")
	}
	var text string
	if strings.Contains(cfg.Playlist, "#EXTM3U") || strings.Contains(cfg.Playlist, "#genre#") {
		text = cfg.Playlist
	} else {
		body, err := fetchConfig(ctx, e.client, cfg.Playlist)
		if err != nil {
			return 0, err
		}
		text = string(body)
	}
	chans := ParseLivePlaylist(text)
	if len(chans) == 0 {
		return 0, errors.New("这个列表里没有解析出频道，确认它是 M3U 或「频道名,地址」的 TXT")
	}
	e.lmu.Lock()
	e.live = &liveCache{channels: chans, at: time.Now()}
	e.lmu.Unlock()
	return len(chans), nil
}

// LiveChannels 返回缓存里的频道，缓存过期或为空时自动拉一次。
func (e *Engine) LiveChannels(ctx context.Context) ([]Channel, error) {
	e.lmu.Lock()
	if c := e.live; c != nil && time.Since(c.at) < liveTTL {
		out := c.channels
		e.lmu.Unlock()
		return out, nil
	}
	e.lmu.Unlock()
	if _, err := e.RefreshLive(ctx); err != nil {
		return nil, err
	}
	e.lmu.Lock()
	defer e.lmu.Unlock()
	if e.live == nil {
		return nil, errors.New("没有频道")
	}
	return e.live.channels, nil
}

/* ---------- 节目单（XMLTV） ---------- */

// XMLTV 只取我们要的三样：channel id、programme 的起止时间与标题。
// 整份文件可能几十 MB，所以用流式解码，不整读进内存。
type xmltvProgramme struct {
	Channel string `xml:"channel,attr"`
	Start   string `xml:"start,attr"`
	Stop    string `xml:"stop,attr"`
	Title   string `xml:"title"`
}

type xmltvChannel struct {
	ID          string `xml:"id,attr"`
	DisplayName string `xml:"display-name"`
}

type epgCache struct {
	byChannel map[string][]Program
	at        time.Time
}

const epgTTL = 30 * time.Minute

// EPG 拉节目单并按频道聚合。没有配置 EPG 就返回空 map，不是错误。
func (e *Engine) EPG(ctx context.Context) (map[string][]Program, error) {
	cfg, err := e.LoadLiveConfig()
	if err != nil {
		return nil, err
	}
	if cfg.EPG == "" {
		return map[string][]Program{}, nil
	}
	e.lmu.Lock()
	if c := e.epg; c != nil && time.Since(c.at) < epgTTL {
		out := c.byChannel
		e.lmu.Unlock()
		return out, nil
	}
	e.lmu.Unlock()

	body, err := fetchConfig(ctx, e.client, cfg.EPG)
	if err != nil {
		return nil, err
	}
	out, err := parseXMLTV(body)
	if err != nil {
		return nil, err
	}
	e.lmu.Lock()
	e.epg = &epgCache{byChannel: out, at: time.Now()}
	e.lmu.Unlock()
	return out, nil
}

func parseXMLTV(raw []byte) (map[string][]Program, error) {
	dec := xml.NewDecoder(strings.NewReader(string(raw)))
	out := map[string][]Program{}
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return out, err
		}
		se, ok := tok.(xml.StartElement)
		if !ok || se.Name.Local != "programme" {
			continue
		}
		var p xmltvProgramme
		if err := dec.DecodeElement(&p, &se); err != nil {
			continue
		}
		if p.Channel == "" || p.Title == "" {
			continue
		}
		start, ok1 := parseXMLTVTime(p.Start)
		stop, ok2 := parseXMLTVTime(p.Stop)
		if !ok1 || !ok2 || stop <= start {
			continue
		}
		out[p.Channel] = append(out[p.Channel], Program{Title: p.Title, Start: start, Stop: stop})
	}
	return out, nil
}

// parseXMLTVTime 认 2026-12-11 20:00:00 +0800 这种格式（XMLTV 标准写法）。
func parseXMLTVTime(s string) (int64, bool) {
	s = strings.TrimSpace(s)
	for _, layout := range []string{
		"20060102150405 -0700",
		"20060102150405",
		"2006-01-02 15:04:05 -0700",
		"2006-01-02T15:04:05Z07:00",
	} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.Unix(), true
		}
	}
	return 0, false
}

// NowNext 从节目表里挑出「现在这条 + 下一条」，顺带把接下来几条给前端画节目单。
func NowNext(list []Program, at time.Time) ChannelEPG {
	now := at.Unix()
	var out ChannelEPG
	for i := range list {
		p := list[i]
		if p.Stop > now && len(out.Upcoming) < 6 {
			out.Upcoming = append(out.Upcoming, p)
		}
		if p.Start <= now && now < p.Stop {
			cp := p
			out.Now = &cp
			if p.Stop > p.Start {
				out.Progress = float64(now-p.Start) / float64(p.Stop-p.Start)
			}
			for j := i + 1; j < len(list); j++ {
				if list[j].Start >= p.Start {
					nx := list[j]
					out.Next = &nx
					break
				}
			}
			break
		}
		if p.Start > now && out.Next == nil {
			nx := p
			out.Next = &nx
		}
	}
	return out
}

// clipURL 是频道名兜底用的短地址。tvbox.go 里已经有个同名函数了，这里换个名字。
func clipURL(s string) string {
	if len(s) <= 48 {
		return s
	}
	return s[:45] + "…"
}

// LiveSignedPath 给直播频道的上游地址签个名，前端拿它喂 hls.js。
func (e *Engine) LiveSignedPath(upstream string, ttl time.Duration) (sig string, exp int64) {
	return e.SignPath("live|"+upstream, ttl)
}

// VerifyLive 校验直播签名。
func (e *Engine) VerifyLive(upstream, sig string, exp int64) bool {
	return e.Verify("live|"+upstream, sig, exp)
}
