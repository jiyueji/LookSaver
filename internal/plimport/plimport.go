// Package plimport 解析「外部歌单清单」，把它变成一组曲目。
//
// 为什么只吃「清单」不吃「平台接口」：
//   - 播放地址属于平台版权内容，抓它要逆向私有接口、要 cookie，官方一改版就废，
//     而且把这种逻辑塞进开源仓库是有风险的；
//   - 但「我喜欢哪些歌」是用户自己的数据：网易云歌单详情、B站收藏夹、自己导出的
//     JSON / 文本，都能原样贴进来。导入后这些歌成为音仓里的条目，听哪一首、
//     从哪听（自己的 Navidrome / 网盘 / 音乐源）由后面的链路决定。
//
// 支持四种贴法：
//  1. 网易云歌单详情 JSON：{"playlist":{"name":"…","tracks":[{"name":"…","ar":[{"name":"…"}]}]}}
//     也兼容 {"songs":[…]} / {"result":{"tracks":[…]}}
//  2. B站收藏夹 JSON：{"data":{"info":{"title":"…"},"medias":[{"title":"…","upper":{"name":"…"}}]}}
//  3. 通用 JSON：数组，或 {"tracks":[…]} / {"items":[…]}，字段 title|name、artist|singer、album、duration、url
//  4. 纯文本：一行一首，「歌名 - 歌手」「歌名 | 歌手」「歌名<TAB>歌手」都认，只有歌名也行
package plimport

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Track 是一首待导入的歌。Duration 单位为秒（平台给的毫秒会在这里换算）。
type Track struct {
	Title    string `json:"title"`
	Artist   string `json:"artist,omitempty"`
	Album    string `json:"album,omitempty"`
	Duration int    `json:"duration,omitempty"`
	URL      string `json:"url,omitempty"`
}

// Result 是一次解析的结果。Name 可能为空（纯文本清单没有标题）。
type Result struct {
	Name   string
	Source string // netease / bilibili / json / text
	Tracks []Track
}

// Skip 是一条没能收下的行，带上原因，前端原样展示。
type Skip struct {
	Line   int    `json:"line"`
	Reason string `json:"reason"`
	Raw    string `json:"raw,omitempty"`
}

// MaxTracks 一次导入的上限。再多就不是歌单而是曲库快照了，界面也扛不住。
const MaxTracks = 2000

// Parse 自动判断格式。返回解析结果与「哪些行没收」。
func Parse(text string) (Result, []Skip, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return Result{}, nil, errors.New("内容是空的")
	}
	if strings.HasPrefix(text, "{") || strings.HasPrefix(text, "[") {
		return parseJSON(text)
	}
	return parseText(text)
}

// ---------- JSON ----------

// flexString 既吃字符串也吃 {"name": "…"}：网易云的 album 是对象，通用清单里常是字符串。
type flexString string

func (f *flexString) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) == 0 || string(b) == "null" {
		*f = ""
		return nil
	}
	switch b[0] {
	case '"':
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		*f = flexString(s)
	case '{':
		var o struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal(b, &o); err != nil {
			return err
		}
		*f = flexString(o.Name)
	}
	// 数字、布尔这些当没填，不值得为一份脏 JSON 整份失败
	return nil
}

// flexNum 同理：时长可能是 200、200.0 或 "200"。
type flexNum float64

func (f *flexNum) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) == 0 || string(b) == "null" {
		*f = 0
		return nil
	}
	s := strings.Trim(string(b), `"`)
	if s == "" {
		*f = 0
		return nil
	}
	if v, err := strconv.ParseFloat(s, 64); err == nil {
		*f = flexNum(v)
	}
	return nil
}

// 宽松结构：同一份 JSON 里可能的字段名都列出来，谁有值用谁。
type rawTrack struct {
	// 网易云
	Name string `json:"name"`
	Ar   []struct {
		Name string `json:"name"`
	} `json:"ar"`
	Al flexString `json:"al"`
	Dt int64      `json:"dt"`
	// 网易云旧版 / 通用
	Artists []struct {
		Name string `json:"name"`
	} `json:"artists"`
	Album    flexString `json:"album"`
	Duration flexNum    `json:"duration"`
	// 通用 / B站
	Title  string `json:"title"`
	Artist string `json:"artist"`
	Singer string `json:"singer"`
	Author string `json:"author"`
	Upper  struct {
		Name string `json:"name"`
	} `json:"upper"`
	URL string `json:"url"`
}

type rawList struct {
	// 网易云歌单
	Playlist *struct {
		Name   string     `json:"name"`
		Tracks []rawTrack `json:"tracks"`
	} `json:"playlist"`
	// 网易云搜索 / 部分接口
	Songs  []rawTrack `json:"songs"`
	Result *struct {
		Name   string     `json:"name"`
		Tracks []rawTrack `json:"tracks"`
		Songs  []rawTrack `json:"songs"`
	} `json:"result"`
	// B站收藏夹
	Data *struct {
		Info *struct {
			Title string `json:"title"`
		} `json:"info"`
		Medias []rawTrack `json:"medias"`
		List   []rawTrack `json:"list"`
	} `json:"data"`
	// 通用
	Tracks []rawTrack `json:"tracks"`
	Items  []rawTrack `json:"items"`
	Name   string     `json:"name"`
	Title  string     `json:"title"`
}

func parseJSON(text string) (Result, []Skip, error) {
	var skips []Skip
	res := Result{Source: "json"}

	if strings.HasPrefix(text, "[") {
		var arr []rawTrack
		if err := json.Unmarshal([]byte(text), &arr); err != nil {
			return res, nil, fmt.Errorf("JSON 解析失败：%w", err)
		}
		res.Tracks = convert(arr, &skips)
		res.Source = "json"
		res.Tracks = dedupe(res.Tracks)
		return res, skips, nil
	}

	var l rawList
	if err := json.Unmarshal([]byte(text), &l); err != nil {
		return res, nil, fmt.Errorf("JSON 解析失败：%w", err)
	}

	var raw []rawTrack
	switch {
	case l.Playlist != nil:
		res.Source = "netease"
		res.Name = l.Playlist.Name
		raw = l.Playlist.Tracks
	case l.Result != nil:
		res.Source = "netease"
		res.Name = l.Result.Name
		raw = append(raw, l.Result.Tracks...)
		raw = append(raw, l.Result.Songs...)
	case len(l.Songs) > 0:
		res.Source = "netease"
		raw = l.Songs
	case l.Data != nil:
		res.Source = "bilibili"
		if l.Data.Info != nil {
			res.Name = l.Data.Info.Title
		}
		raw = append(raw, l.Data.Medias...)
		raw = append(raw, l.Data.List...)
	case len(l.Tracks) > 0:
		raw = l.Tracks
	case len(l.Items) > 0:
		raw = l.Items
	default:
		return res, nil, errors.New("这份 JSON 里没找到曲目（认 playlist.tracks / songs / data.medias / tracks / items）")
	}

	res.Name = firstNonEmpty(res.Name, l.Name, l.Title)
	res.Tracks = dedupe(convert(raw, &skips))
	if len(res.Tracks) == 0 {
		return res, skips, errors.New("曲目列表是空的")
	}
	return res, skips, nil
}

func convert(raw []rawTrack, skips *[]Skip) []Track {
	out := make([]Track, 0, len(raw))
	for i, r := range raw {
		title := strings.TrimSpace(firstNonEmpty(r.Name, r.Title))
		if title == "" {
			*skips = append(*skips, Skip{Line: i + 1, Reason: "没有歌名"})
			continue
		}
		t := Track{
			Title:  title,
			Artist: artistOf(r),
			Album:  firstNonEmpty(string(r.Al), string(r.Album)),
			URL:    strings.TrimSpace(r.URL),
		}
		t.Duration = durationOf(r)
		out = append(out, t)
		if len(out) >= MaxTracks {
			break
		}
	}
	return out
}

func artistOf(r rawTrack) string {
	if len(r.Ar) > 0 {
		names := make([]string, 0, len(r.Ar))
		for _, a := range r.Ar {
			if n := strings.TrimSpace(a.Name); n != "" {
				names = append(names, n)
			}
		}
		if len(names) > 0 {
			return strings.Join(names, " / ")
		}
	}
	if len(r.Artists) > 0 {
		names := make([]string, 0, len(r.Artists))
		for _, a := range r.Artists {
			if n := strings.TrimSpace(a.Name); n != "" {
				names = append(names, n)
			}
		}
		if len(names) > 0 {
			return strings.Join(names, " / ")
		}
	}
	return strings.TrimSpace(firstNonEmpty(r.Artist, r.Singer, r.Author, r.Upper.Name))
}

// durationOf 统一成秒：网易云的 dt 是毫秒，B站与通用字段是秒。
func durationOf(r rawTrack) int {
	if r.Dt > 0 {
		return int(r.Dt / 1000)
	}
	if f := float64(r.Duration); f > 0 {
		// 大于 10000 的当毫秒处理（一首歌不会超过 10000 秒）
		if f > 10000 {
			return int(f / 1000)
		}
		return int(f)
	}
	return 0
}

// ---------- 纯文本 ----------

func parseText(text string) (Result, []Skip, error) {
	res := Result{Source: "text"}
	var skips []Skip
	for i, line := range strings.Split(text, "\n") {
		raw := strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if raw == "" || strings.HasPrefix(raw, "#") || strings.HasPrefix(raw, "//") {
			continue
		}
		title, artist := splitLine(raw)
		title = strings.TrimSpace(stripOrderPrefix(title))
		if title == "" {
			skips = append(skips, Skip{Line: i + 1, Reason: "没有歌名", Raw: raw})
			continue
		}
		res.Tracks = append(res.Tracks, Track{Title: title, Artist: strings.TrimSpace(artist)})
		if len(res.Tracks) >= MaxTracks {
			break
		}
	}
	res.Tracks = dedupe(res.Tracks)
	if len(res.Tracks) == 0 {
		return res, skips, errors.New("没读到歌名，一行一首就行")
	}
	return res, skips, nil
}

// splitLine 按优先级找分隔符：制表符 > " | " > " - " > " – " > " — " > 全角破折号
func splitLine(s string) (title, artist string) {
	seps := []string{"\t", " | ", " - ", " – ", " — ", "——", "｜"}
	for _, sep := range seps {
		if i := strings.Index(s, sep); i > 0 {
			return s[:i], s[i+len(sep):]
		}
	}
	return s, ""
}

// stripOrderPrefix 去掉「01.」「1、」「1)」这类序号，它们不是歌名的一部分。
func stripOrderPrefix(s string) string {
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	if i == 0 || i > 3 {
		return s
	}
	rest := strings.TrimLeft(s[i:], " ")
	for _, p := range []string{".", "、", ")", "．"} {
		if strings.HasPrefix(rest, p) {
			return strings.TrimSpace(strings.TrimPrefix(rest, p))
		}
	}
	return s
}

// ---------- 公共 ----------

// dedupe 按「歌名 + 歌手」去重，保留首次出现的顺序。
func dedupe(in []Track) []Track {
	seen := make(map[string]bool, len(in))
	out := in[:0]
	for _, t := range in {
		k := norm(t.Title) + "|" + norm(t.Artist)
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, t)
	}
	return out
}

func norm(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	// 全角空格、书名号这类装饰在比对时没意义
	r := strings.NewReplacer(" ", "", "　", "", "《", "", "》", "", "（", "(", "）", ")", "'", "", "\"", "")
	return r.Replace(s)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
