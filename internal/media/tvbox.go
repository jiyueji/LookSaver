package media

// 导入 TVBox / 影视仓 配置。
//
// 背景：这类配置不是「一个接口地址」，而是一份 JSON，里面列着几十个站点
// （`{"sites":[{"name":"xx","api":"http://.../api.php/provide/vod","type":0}]}`），
// 多仓配置还只有一层仓库地址（`{"urls":[{"name":"xx仓","url":"https://.../tvbox.json"}]}`）。
// 直接粘到「加一条地址」里必然失败——它不是接口，是一份清单。
//
// 这里做的事：把清单读出来，挑出其中「苹果 CMS 采集接口」的那部分，
// 变成一条条独立的影视源，交给用户勾选后再保存。
//
// 不强求支持全部类型：TVBox 的 type 3（jar/spider，csp_ 开头）要跑别人的
// 安卓 APP 里的 jar，type 4 是外部播放器别名，这两种这里一律跳过并计数说明。
// 也不下载任何 jar、不执行任何脚本。

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// TVBoxSite 是从配置里挑出来的一个可用站点。
type TVBoxSite struct {
	Name string `json:"name"`
	Base string `json:"base"`
	// From 是它来自哪个仓（多仓配置才有），前端拿来分组显示。
	From string `json:"from,omitempty"`
}

// TVBoxImport 是导入结果：能用的站点 + 读了几份配置 + 跳过了多少条。
type TVBoxImport struct {
	Sites   []TVBoxSite `json:"sites"`
	Configs int         `json:"configs"`
	Skipped int         `json:"skipped"`
	// Warehouses 是「仓」的个数：多仓配置只有一层链接，站点要从子配置里取。
	Warehouses int      `json:"warehouses"`
	Notes      []string `json:"notes,omitempty"`
}

// 单份配置最多读多大、最多套几层仓、最多收多少站点。
// 这类文件一般几十 KB，给宽一点也不会出事；嵌套是防止有人写环。
const (
	tvboxMaxBytes    = 4 << 20
	tvboxMaxDepth    = 2
	tvboxMaxConfigs  = 12
	tvboxMaxSites    = 80
	tvboxFetchBudget = 45 * time.Second
)

// tvboxDoc 兼顾三种形状：多仓（urls）、单仓（sites）、裸数组（已是一条条源）。
type tvboxDoc struct {
	Sites []tvboxSite `json:"sites"`
	Urls  []tvboxURL  `json:"urls"`
}

type tvboxSite struct {
	Key  string     `json:"key"`
	Name string     `json:"name"`
	Type flexString `json:"type"`
	API  flexString `json:"api"`
}

type tvboxURL struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

// ImportTVBox 接受「一个地址」或「直接粘进来的 JSON 文本」。
//
// 地址可以是 GitHub / GitLab 的普通页面地址，会换成 raw 地址再取；
// 多仓配置会往下再读一层，名字前面带上仓名，方便认出来源。
func (e *Engine) ImportTVBox(ctx context.Context, src string) (TVBoxImport, error) {
	out := TVBoxImport{}
	src = strings.TrimSpace(src)
	if src == "" {
		return out, fmt.Errorf("先粘一个配置地址，或把 JSON 直接贴进来")
	}

	ctx, cancel := context.WithTimeout(ctx, tvboxFetchBudget)
	defer cancel()

	seen := map[string]bool{}
	bases := map[string]bool{}

	if looksLikeJSON(src) {
		out.Configs = 1
		parseTVBoxDoc(ctx, e.client, []byte(src), "", 0, &out, seen, bases)
	} else {
		u := normalizeConfigURL(src)
		if u == "" {
			return out, fmt.Errorf("这个地址读不出来，检查一下有没有多余的空格")
		}
		if err := walkTVBox(ctx, e.client, u, "", 0, &out, seen, bases); err != nil && len(out.Sites) == 0 {
			return out, err
		}
	}

	if len(out.Sites) == 0 {
		if len(out.Notes) > 0 {
			return out, fmt.Errorf("%s", out.Notes[0])
		}
		return out, fmt.Errorf("这份配置里没有能直接用的苹果 CMS 采集接口")
	}
	return out, nil
}

// walkTVBox 读一份地址，是仓就往下走，是站点就收下。
func walkTVBox(ctx context.Context, c *http.Client, raw, from string, depth int, out *TVBoxImport,
	seen, bases map[string]bool) error {
	if depth > tvboxMaxDepth || out.Configs >= tvboxMaxConfigs {
		return nil
	}
	if seen[raw] {
		return nil
	}
	seen[raw] = true

	body, err := fetchConfig(ctx, c, raw)
	if err != nil {
		out.Notes = append(out.Notes, fmt.Sprintf("%s 取不回来：%s", shortURL(raw), shortErr(err)))
		return err
	}
	out.Configs++
	parseTVBoxDoc(ctx, c, body, from, depth, out, seen, bases)
	return nil
}

// parseTVBoxDoc 解析一份配置，遇到多仓就递归。
func parseTVBoxDoc(ctx context.Context, c *http.Client, body []byte, from string, depth int,
	out *TVBoxImport, seen, bases map[string]bool) {
	var doc tvboxDoc
	if err := json.Unmarshal(body, &doc); err != nil {
		// 也可能是裸数组：[{"name":"x","api":"http://..."}]
		var arr []tvboxSite
		if err2 := json.Unmarshal(body, &arr); err2 == nil {
			for _, s := range arr {
				addTVBoxSite(out, s.Name, string(s.API), s.Type.Int(), from, bases)
			}
			return
		}
		out.Notes = append(out.Notes, fmt.Sprintf("%s 不是 TVBox 配置（读不出 JSON）", shortURL(from)))
		return
	}

	for _, w := range doc.Urls {
		u := strings.TrimSpace(w.URL)
		if u == "" {
			continue
		}
		out.Warehouses++
		if !strings.Contains(u, "://") {
			u = "https://" + strings.TrimLeft(u, "/")
		}
		if depth >= tvboxMaxDepth || out.Configs >= tvboxMaxConfigs {
			out.Notes = append(out.Notes, "仓库嵌套太深，剩下的没有继续展开")
			break
		}
		label := strings.TrimSpace(w.Name)
		next := label
		if from != "" && label != "" {
			next = from + " / " + label
		}
		// 子仓读失败不影响已经收到的站点
		_ = walkTVBox(ctx, c, normalizeConfigURL(u), next, depth+1, out, seen, bases)
	}

	for _, s := range doc.Sites {
		addTVBoxSite(out, s.Name, string(s.API), s.Type.Int(), from, bases)
	}
}

// addTVBoxSite 决定这条站点收不收。
func addTVBoxSite(out *TVBoxImport, name, api string, typ int, from string, bases map[string]bool) {
	api = strings.TrimSpace(api)
	name = strings.TrimSpace(name)
	if api == "" {
		return
	}
	// csp_xxx 是 jar/spider 里的类名，不是地址
	if strings.HasPrefix(api, "csp_") || strings.HasSuffix(strings.ToLower(api), ".js") ||
		strings.HasSuffix(strings.ToLower(api), ".jar") || strings.HasSuffix(strings.ToLower(api), ".py") {
		out.Skipped++
		return
	}
	// type 3 = 自写源（jar），type 4 = 外部播放器别名，都不是接口
	if typ == 3 || typ == 4 {
		out.Skipped++
		return
	}
	low := strings.ToLower(api)
	if !strings.HasPrefix(low, "http://") && !strings.HasPrefix(low, "https://") {
		out.Skipped++
		return
	}
	base := cleanAPIBase(api)
	if base == "" {
		out.Skipped++
		return
	}
	if bases[base] {
		out.Skipped++
		return
	}
	if len(out.Sites) >= tvboxMaxSites {
		out.Skipped++
		return
	}
	if name == "" {
		if u, err := url.Parse(base); err == nil {
			name = suggestName(u.Host)
		} else {
			name = base
		}
	}
	bases[base] = true
	out.Sites = append(out.Sites, TVBoxSite{Name: name, Base: base, From: from})
}

// cleanAPIBase 去掉查询串和末尾斜杠。
// 采集接口常带 ?ac=detail 之类的后缀，存下来会让拼出来的搜索地址变形。
func cleanAPIBase(api string) string {
	api = strings.TrimSpace(api)
	if i := strings.IndexAny(api, "?#"); i >= 0 {
		api = api[:i]
	}
	return strings.TrimRight(api, "/")
}

// normalizeConfigURL 把能认出来的「网页地址」换成能直接取到文件的地址。
//
//   - github.com/u/r/blob/main/x.json → raw.githubusercontent.com/u/r/main/x.json
//   - github.com/u/r → 先试仓库里几个常见文件名
//   - gitlab.com/u/r/-/blob/main/x.json → …/-/raw/main/x.json
//
// 其余地址原样返回。
func normalizeConfigURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + strings.TrimLeft(raw, "/")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return ""
	}
	host := strings.ToLower(u.Host)
	host = strings.TrimPrefix(host, "www.")

	switch host {
	case "github.com":
		parts := strings.Split(strings.Trim(u.Path, "/"), "/")
		if len(parts) < 2 {
			return raw
		}
		owner, repo := parts[0], parts[1]
		// /blob/<branch>/<path>
		if len(parts) >= 5 && parts[2] == "blob" {
			p := strings.Join(parts[4:], "/")
			return "https://raw.githubusercontent.com/" + owner + "/" + repo + "/" + parts[3] + "/" + p
		}
		// /tree/<branch>/<path> 也当成目录，交给常见文件名去猜
		if len(parts) >= 5 && parts[2] == "tree" {
			p := strings.Join(parts[4:], "/")
			return "https://raw.githubusercontent.com/" + owner + "/" + repo + "/" + parts[3] + "/" + p + "/tvbox.json"
		}
		// 仓库首页：常见文件名挨个试（第一条 404 会很快返回，不会拖时间）
		return "https://raw.githubusercontent.com/" + owner + "/" + repo + "/main/" + defaultConfigName
	case "gitlab.com":
		if strings.Contains(u.Path, "/-/blob/") {
			return strings.Replace(raw, "/-/blob/", "/-/raw/", 1)
		}
		return raw
	}
	return raw
}

// defaultConfigName 是仓库首页时优先试的文件名。影视仓那份多仓配置就叫这个。
const defaultConfigName = "tvboxmuti.json"

// configFallbacks 是仓库首页猜不到时接着试的名字。
var configFallbacks = []string{"tvbox.json", "config.json", "api.json", "TVBox.json"}

// 取配置失败时换这几个加速前缀再试一次。
//
// raw.githubusercontent.com 在国内时通时不通（今天能读、明天就 timeout），
// 用户不该为此自己去翻代理。这些是公开的 GitHub 反代，只做原样转发；
// 服务挂了就当没有，直接报原始错误。
var rawMirrors = []string{
	"https://gh-proxy.com/",
	"https://ghproxy.net/",
}

// fetchConfig 取配置文本：单次 8 秒、最大 4MB、302 自动跟。
//
// 仓库首页的地址会猜几个常见文件名（tvboxmuti.json 优先），
// GitHub 直连失败再过一遍镜像。整体时长由上层 ctx 兜着。
func fetchConfig(ctx context.Context, c *http.Client, raw string) ([]byte, error) {
	if c == nil {
		c = http.DefaultClient
	}
	urls := []string{raw}
	// 只有「猜文件名」得到的地址才需要换名字重试；
	// 别把用户明确给的 a.json 自动改成 tvbox.json。
	if strings.HasSuffix(raw, "/"+defaultConfigName) {
		dir := raw[:strings.LastIndex(raw, "/")+1]
		for _, f := range configFallbacks {
			urls = append(urls, dir+f)
		}
	}

	var firstErr error
	for _, u := range urls {
		b, err := fetchConfigOnce(ctx, c, u)
		if err == nil {
			return b, nil
		}
		if firstErr == nil {
			firstErr = err
		}
		if ctx.Err() != nil {
			break
		}
	}

	// GitHub 直连失败：过一遍镜像。镜像也失败就把最初的错误抛回去（更准确）。
	if strings.Contains(raw, "raw.githubusercontent.com") && ctx.Err() == nil {
		for _, m := range rawMirrors {
			if b, e2 := fetchConfigOnce(ctx, c, m+raw); e2 == nil {
				return b, nil
			}
			if ctx.Err() != nil {
				break
			}
		}
	}
	if firstErr == nil {
		firstErr = fmt.Errorf("取不回来")
	}
	return nil, firstErr
}

func fetchConfigOnce(ctx context.Context, c *http.Client, raw string) ([]byte, error) {
	cctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodGet, raw, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; LookSaver/1.0)")
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("源站返回 %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, tvboxMaxBytes))
	if err != nil {
		return nil, err
	}
	return body, nil
}

func looksLikeJSON(s string) bool {
	t := strings.TrimSpace(s)
	return strings.HasPrefix(t, "{") || strings.HasPrefix(t, "[")
}

func shortURL(s string) string {
	if len(s) > 60 {
		return s[:57] + "…"
	}
	return s
}

func shortErr(err error) string {
	if err == nil {
		return ""
	}
	return humanErr(err)
}
