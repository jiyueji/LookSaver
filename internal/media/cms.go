package media

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// cms 对接苹果CMS v10 的采集接口（MacCMS / 苹果CMS 通用）：
//
//	GET {base}/api.php/provide/vod/?ac=detail&wd=关键词&pg=1
//
// 返回一份 JSON，list 里每条的 vod_play_from / vod_play_url 就是多线路 + 选集。
// 这是国内影视聚合最通用的一种接口形态，几十家站点都是同一套字段。
type cms struct {
	cfg SourceConfig
	c   *http.Client
}

func newCMS(cfg SourceConfig, c *http.Client) *cms { return &cms{cfg: cfg, c: c} }

func (p *cms) Name() string { return p.cfg.Name }

type cmsResp struct {
	Code int       `json:"code"`
	Msg  string    `json:"msg"`
	List []cmsItem `json:"list"`
}

type cmsItem struct {
	ID        flexString
	Name      string
	Pic       string
	Year      flexString
	TypeName  string
	Remarks   string
	Score     flexString
	Actor     string
	Director  string
	Content   string
	PlayFrom  string
	PlayURL   string
	Area      string
	Lang      string
	Total     flexString
	Serial    flexString
	IsEnd     flexString
	Class     string
	ScoreNote string
}

// UnmarshalJSON 逐字段取名，能收的写法都收。
//
// 采集站是各家自己改的 macCMS，同一个字段今天给字符串、明天给数字：
// 红牛把 vod_score_all 写成 9.1（数字），严格按 string 解就会整条列表解析失败，
// 用户看到的是「返回的不是标准采集 JSON」，其实接口好的很。
func (v *cmsItem) UnmarshalJSON(b []byte) error {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	str := func(k string) string {
		r, ok := raw[k]
		if !ok {
			return ""
		}
		s := strings.TrimSpace(string(r))
		if s == "" || s == "null" {
			return ""
		}
		switch s[0] {
		case '"':
			var out string
			if json.Unmarshal(r, &out) == nil {
				return out
			}
			return ""
		case '{', '[':
			return "" // 对象/数组不该出现在这些字段里，直接当空
		}
		return s // 数字、true/false 原样收下
	}
	v.ID = flexString(str("vod_id"))
	v.Name = str("vod_name")
	v.Pic = str("vod_pic")
	v.Year = flexString(str("vod_year"))
	v.TypeName = str("type_name")
	v.Remarks = str("vod_remarks")
	v.Score = flexString(str("vod_score"))
	v.Actor = str("vod_actor")
	v.Director = str("vod_director")
	v.Content = str("vod_content")
	v.PlayFrom = str("vod_play_from")
	v.PlayURL = str("vod_play_url")
	v.Area = str("vod_area")
	v.Lang = str("vod_lang")
	v.Total = flexString(str("vod_total"))
	v.Serial = flexString(str("vod_serial"))
	v.IsEnd = flexString(str("vod_isend"))
	v.Class = str("vod_class")
	v.ScoreNote = str("vod_score_all")
	return nil
}

// flexString 兼容采集站把数字写成 8 / "8" / 8.0 三种情况。
type flexString string

func (f *flexString) UnmarshalJSON(b []byte) error {
	s := strings.Trim(string(b), `"`)
	if s == "null" {
		s = ""
	}
	*f = flexString(s)
	return nil
}

func (f flexString) Int() int {
	v, _ := strconv.Atoi(strings.TrimSpace(string(f)))
	return v
}

func (f flexString) Float() float64 {
	v, _ := strconv.ParseFloat(strings.TrimSpace(string(f)), 64)
	return v
}

var tagRe = regexp.MustCompile(`<[^>]+>`)

func plainText(s string) string {
	s = tagRe.ReplaceAllString(s, "")
	s = html.UnescapeString(s)
	s = strings.ReplaceAll(s, "\u00a0", " ")
	return strings.TrimSpace(s)
}

func truncRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// cmsFeed 把用户填的地址拆成「站根 + vod 后面的额外路径」。
//
// 采集站后台给的是一整条接口地址（http://x.com/api.php/provide/vod，
// 有的还带 /from/lzm3u8 这种播放器过滤），而这里按「站根」拼接口。
// 两种写法都必须能用：只认站根的话，直接粘后台地址就会拼成
// .../api.php/provide/vod/api.php/provide/vod/，永远是 404，
// 用户只看到一句「源无响应」，根本猜不到是自己多粘了一段。
func cmsFeed(raw string) (root, extra string) {
	raw = strings.TrimSpace(raw)
	if i := strings.IndexAny(raw, "?#"); i >= 0 {
		raw = raw[:i]
	}
	raw = strings.TrimRight(raw, "/")
	const marker = "/api.php/provide/vod"
	if i := strings.Index(strings.ToLower(raw), marker); i >= 0 {
		return raw[:i], strings.Trim(raw[i+len(marker):], "/")
	}
	return raw, ""
}

// cmsSearchURL 拼出 ac=detail 的搜索地址。
func cmsSearchURL(base, q string) string {
	root, extra := cmsFeed(base)
	path := "/api.php/provide/vod/"
	if extra != "" {
		path += extra + "/"
	}
	return root + path + "?ac=detail&pg=1&wd=" + url.QueryEscape(q)
}

func (p *cms) Search(ctx context.Context, q string) ([]Item, error) {
	root, _ := cmsFeed(p.cfg.Base)
	u := cmsSearchURL(p.cfg.Base, q)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/124.0 Safari/537.36")
	if p.cfg.Referer != "" {
		req.Header.Set("Referer", p.cfg.Referer)
	} else {
		req.Header.Set("Referer", root+"/")
	}

	resp, err := p.c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("源站返回 %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}

	var r cmsResp
	if err := json.Unmarshal(body, &r); err != nil {
		head := strings.TrimSpace(string(body[:min(len(body), 200)]))
		if strings.HasPrefix(head, "<") {
			return nil, fmt.Errorf("这个地址返回的是网页（HTML），不是采集接口：检查域名和 /api.php/provide/vod 路径")
		}
		return nil, fmt.Errorf("返回的不是标准采集 JSON：%w", err)
	}
	if len(r.List) == 0 {
		return nil, nil
	}

	out := make([]Item, 0, len(r.List))
	for _, v := range r.List {
		if strings.TrimSpace(v.Name) == "" {
			continue
		}
		lines := splitPlayList(v.PlayURL)
		if len(lines) == 0 {
			continue
		}
		froms := strings.Split(v.PlayFrom, "$$$")

		it := Item{
			Kind:     guessKind(v.TypeName, v.Remarks+v.Class),
			Title:    strings.TrimSpace(v.Name),
			Year:     v.Year.Int(),
			Rating:   v.Score.Float(),
			Poster:   strings.TrimSpace(v.Pic),
			Overview: truncRunes(plainText(v.Content), 160),
		}

		// 副标题放导演/主演，卡片上一行就够，详情页再展开
		var bits []string
		if d := strings.TrimSpace(v.Director); d != "" && d != "未知" {
			bits = append(bits, "导演 "+d)
		}
		if a := strings.TrimSpace(v.Actor); a != "" && a != "未知" {
			bits = append(bits, "主演 "+truncRunes(a, 28))
		}
		if len(bits) == 0 {
			if v.Area != "" {
				bits = append(bits, v.Area)
			}
			if v.TypeName != "" {
				bits = append(bits, v.TypeName)
			}
		}
		it.Sub = strings.Join(bits, " · ")

		for i, eps := range lines {
			lineName := fmt.Sprintf("线路 %d", i+1)
			if i < len(froms) {
				if n := strings.TrimSpace(froms[i]); n != "" {
					lineName = n
				}
			}
			quality := qualityOf(v.Remarks)
			it.Editions = append(it.Editions, Edition{
				Provider: p.cfg.Name,
				Carrier:  CarrierLive,
				Quality:  quality,
				Note:     fmt.Sprintf("%s · %s · 共 %d 集", lineName, v.TypeName, len(eps)),
				Episodes: eps,
			})
		}
		out = append(out, it)
	}
	return out, nil
}

var qualityRe = regexp.MustCompile(`(?i)(4k|2160p|1080p|720p|蓝光|hd|超清|高清)`)

// qualityOf 从备注里抠清晰度，抠不到就给“原画”。
func qualityOf(remarks string) string {
	if m := qualityRe.FindString(remarks); m != "" {
		return strings.ToUpper(m)
	}
	return "原画"
}
