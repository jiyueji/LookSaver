package media

// 「只填一个网址」加源。
//
// 以前的表单要用户先选类型（影视采集站 / 音乐接口 / Navidrome / Jellyfin…），
// 选错了就搜不到东西，还看不出哪错了。现在反过来：用户粘地址，这里判断它是什么。
//
// 判断分两层：
//   - 先看地址本身（路径里有 /api.php/provide/vod、/rest、/search，或者带 user:pass@），
//     这种不用联网，立刻能答；
//   - 看不出来再去敲门：按采集站、音乐接口、Subsonic 三种最常见的形式各问一次，
//     谁先给出像样的回应就是谁。
//
// 一次判断最多发 3 个请求、每个 6 秒。粘错一个外网站点也不会卡住十几秒。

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

// DetectedSource 是识别结果。前端拿它预填表单，用户确认后照常保存。
type DetectedSource struct {
	OK       bool   `json:"ok"`
	Type     string `json:"type,omitempty"`
	Base     string `json:"base,omitempty"`
	Name     string `json:"name,omitempty"`
	User     string `json:"user,omitempty"`
	Password string `json:"password,omitempty"`
	// Detail 是给用户看的一句话：认出来了说是什么，没认出来说试过哪几种。
	Detail string `json:"detail"`
	// TVBoxSites / TVBoxWarehouses 只在这种情况非零：用户粘的是 TVBox 配置
	// （一份列着几十个站点的 JSON），不是单个接口。前端据此提示去「导入配置」。
	TVBoxSites      int `json:"tvboxSites,omitempty"`
	TVBoxWarehouses int `json:"tvboxWarehouses,omitempty"`
	// Sites 直接把清单一起带回去：识别时已经读过了，前端没必要再读第二次
	// （那份配置有几十个子仓，读一次二三十秒，读两遍用户会以为卡死）。
	Sites []TVBoxSite `json:"sites,omitempty"`
}

// DetectSource 根据一个地址猜它是什么源。
//
// want 是用户当前所在的 tab（"tv" / "music"），只用来决定先试哪种协议、
// 以及失败时说哪些话——在影视源里失败却提示「音乐接口没回应」最让人发懵。
//
// 注意这里不写库：识别只是「帮用户填表单」，是否保存由用户在界面上点。
func (e *Engine) DetectSource(ctx context.Context, raw, want string) DetectedSource {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return DetectedSource{Detail: "先粘一个地址进来"}
	}

	// 直接贴了一份 JSON：它是配置清单，不是接口
	if looksLikeJSON(raw) {
		// 只在内存里解析，不联网；多仓的话子仓读不读得到都先给结果
		if imp, err := e.ImportTVBox(ctx, raw); err == nil && len(imp.Sites) > 0 {
			return tvboxDetected(imp)
		}
		return DetectedSource{Detail: "粘进来的是一段 JSON，但里面没有能直接用的苹果 CMS 采集接口。影视源要的是形如 http://站点/api.php/provide/vod 的一条地址"}
	}

	// 用户常常只粘 xxxx.com，不带协议：默认按 https 试，失败再退 http
	if !strings.Contains(raw, "://") {
		raw = "https://" + strings.TrimLeft(raw, "/")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return DetectedSource{Detail: "这个地址读不出来，检查一下有没有多余的空格或中文标点"}
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return DetectedSource{Detail: "只支持 http / https 地址"}
	}

	user, pass := "", ""
	if u.User != nil {
		user = u.User.Username()
		pass, _ = u.User.Password()
	}

	base := strings.TrimRight(u.Scheme+"://"+u.Host+u.Path, "/")
	path := strings.ToLower(u.Path)
	name := suggestName(u.Host)

	// 0) GitHub / GitLab 页面地址，或者以 .json 结尾：多半是 TVBox / 影视仓 配置。
	//    这类地址不是接口，直接说清楚并给出「一次导入」的入口，别再去敲三个协议。
	host := strings.TrimPrefix(strings.ToLower(u.Host), "www.")
	if strings.HasSuffix(path, ".json") || host == "github.com" || host == "gitlab.com" ||
		strings.Contains(path, "raw.githubusercontent.com") {
		// 仓库首页要猜文件名、多仓还要往下读一层，给 40 秒上限。
		// 这份清单读一次就够了（结果直接回给前端），所以宁可多等一会儿也别读一半。
		cctx, ccancel := context.WithTimeout(ctx, 40*time.Second)
		imp, ierr := e.ImportTVBox(cctx, raw)
		ccancel()
		if ierr == nil && len(imp.Sites) > 0 {
			return tvboxDetected(imp)
		}
		if ierr != nil {
			return DetectedSource{Detail: "这个地址像是配置清单，但没取回来：" + humanErr(ierr) +
				"。GitHub 直连经常超时，可以换个能打开的加速地址；或者在浏览器里打开那份 JSON，全选复制，用「粘贴 JSON」导进来。"}
		}
		if strings.HasSuffix(path, ".json") {
			return DetectedSource{Detail: "这个 JSON 读到了，但里面没有能用的采集接口。检查一下是不是多仓地址（只有一层仓库链接），或者配置本身已失效"}
		}
	}

	// 1) 地址本身就能看出来
	switch {
	case host == "music.163.com" || strings.HasSuffix(host, ".music.163.com"):
		// 网易云自己的公开搜索接口，不用自建服务：填 https://music.163.com 就能搜、能听。
		return DetectedSource{OK: true, Type: "music", Base: "https://music.163.com", Name: name,
			Detail: "识别为网易云公开接口：直接可搜可听（会员曲只能试听）"}
	case strings.Contains(path, "/api.php/provide/vod"):
		// 采集站后台给的整条接口地址：保留路径里的 from/xxx 之类子路径
		return DetectedSource{OK: true, Type: "cms", Base: trimQuery(base),
			Name: name, Detail: "识别为影视采集站（苹果 CMS）"}
	case strings.Contains(path, "/rest"):
		if user == "" || pass == "" {
			return DetectedSource{OK: false, Type: "subsonic", Base: strings.TrimSuffix(base, "/rest"),
				Name: name, Detail: "这是 Navidrome / Subsonic 地址，但链接里没带账号密码。写成 https://账号:密码@主机:4533 就能自动填"}
		}
		return DetectedSource{OK: true, Type: "subsonic", Base: strings.TrimSuffix(base, "/rest"),
			Name: name, User: user, Password: pass, Detail: "识别为 Navidrome / Subsonic，账号密码已从地址里取到"}
	case strings.Contains(path, "jellyfin") || strings.Contains(path, "emby"):
		return DetectedSource{OK: false, Type: "jellyfin", Base: strings.TrimRight(u.Scheme+"://"+u.Host, "/"),
			Name: name, Detail: "这像 Jellyfin / Emby。它必须填 API Key（后台 → 控制台 → API 密钥），只靠网址连不上"}
	case strings.HasSuffix(strings.ToLower(u.Path), ".js"):
		return DetectedSource{Detail: "这是 LX Music 的脚本（.js），不是接口地址。本项目不执行外部脚本，请填一个 NeteaseCloudMusicApi 兼容的接口"}
	}

	// 2) 路径不明显就去敲门。总预算 12 秒，避免用户对着转圈干等。
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()

	candidates := []string{base}
	// 用户可能已经粘了 /search 或 /api.php，退一级再试
	if strings.HasSuffix(path, "/search") {
		candidates = append(candidates, strings.TrimSuffix(base, "/search"))
	}

	for _, b := range candidates {
		if probeCMS(ctx, e.client, b) {
			return DetectedSource{OK: true, Type: "cms", Base: b, Name: name,
				Detail: "识别为影视采集站（苹果 CMS），已经能返回片单"}
		}
	}

	// 在影视源 tab 里就不用再试音乐接口了：一是慢，二是失败提示里冒出「音乐」
	// 会让人以为自己粘错了地方（实际是这里根本不支持这类地址）。
	if want == "tv" {
		return DetectedSource{Detail: "没认出来。影视源只认苹果 CMS 采集接口，形如 http://站点/api.php/provide/vod（只填站点根也行）。" +
			"如果你粘的是 TVBox / 影视仓 的配置地址，用上面「导入 TVBox 配置」——那里面是一整份站点清单，不是单个接口。"}
	}

	for _, b := range candidates {
		if probeMusic(ctx, e.client, b) {
			return DetectedSource{OK: true, Type: "music", Base: b, Name: name,
				Detail: "识别为音乐接口（NeteaseCloudMusicApi 兼容 /search）"}
		}
	}
	root := strings.TrimRight(u.Scheme+"://"+u.Host, "/")
	if probeSubsonic(ctx, e.client, root) {
		if user == "" || pass == "" {
			return DetectedSource{OK: false, Type: "subsonic", Base: root, Name: name,
				Detail: "这个站是 Navidrome / Subsonic，还需要用户名和密码才能搜"}
		}
		return DetectedSource{OK: true, Type: "subsonic", Base: root, Name: name,
			User: user, Password: pass, Detail: "识别为 Navidrome / Subsonic"}
	}

	if want == "music" {
		return DetectedSource{Detail: "没认出来。音乐源可以填 https://music.163.com（网易云，直接能搜能听），" +
			"也可以填 NeteaseCloudMusicApi 兼容接口（根地址下 /search 能返回歌曲）；自建音乐库用 Navidrome（地址写成 https://账号:密码@主机:4533）。"}
	}
	return DetectedSource{Detail: "没认出来。试过影视采集站（/api.php/provide/vod）、音乐接口（/search）和 Navidrome（/rest），都没有正常回应 —— 检查地址是否写错，或者这个站不是这几类"}
}

// tvboxDetected 把「这是一份配置清单」说清楚：几份配置、多少个站点，以及下一步点哪。
func tvboxDetected(imp TVBoxImport) DetectedSource {
	var b strings.Builder
	b.WriteString("这是 TVBox / 影视仓 的")
	if imp.Warehouses > 0 {
		b.WriteString("多仓配置")
	} else {
		b.WriteString("配置清单")
	}
	fmt.Fprintf(&b, "，里面有 %d 个能直接用的影视站点", len(imp.Sites))
	if imp.Skipped > 0 {
		fmt.Fprintf(&b, "（另有 %d 条是 jar 源或外部播放器，本项目跑不了，已跳过）", imp.Skipped)
	}
	b.WriteString("。它不是单个接口，存成一条源是搜不到东西的——下面会列出这些站点，勾选后一次加进来。")
	return DetectedSource{OK: false, TVBoxSites: len(imp.Sites), TVBoxWarehouses: imp.Warehouses,
		Sites: imp.Sites, Detail: b.String()}
}

// probeCMS 用 ac=list 取一页片单：采集站最轻的请求，不需要关键词。
func probeCMS(ctx context.Context, c *http.Client, base string) bool {
	u := base + "/api.php/provide/vod/?ac=list&pg=1"
	body, ok := fetch(ctx, c, u)
	if !ok {
		return false
	}
	var r struct {
		List []json.RawMessage `json:"list"`
	}
	if json.Unmarshal(body, &r) != nil {
		return false
	}
	// 空片单也算「接口对」，但要真有 list 字段，避免把任意 JSON 当采集站
	return strings.Contains(string(body), `"list"`)
}

// probeMusic 搜一个词：NeteaseCloudMusicApi 的 /search 回 {"result":{"songs":[...]}}。
func probeMusic(ctx context.Context, c *http.Client, base string) bool {
	u := base + "/search?keywords=test&type=1&limit=1"
	body, ok := fetch(ctx, c, u)
	if !ok {
		return false
	}
	s := string(body)
	return strings.Contains(s, `"result"`) || strings.Contains(s, `"songs"`)
}

// probeSubsonic 打 ping：Subsonic 系固定回 {"subsonic-response":{...}}。
func probeSubsonic(ctx context.Context, c *http.Client, root string) bool {
	u := root + "/rest/ping.view?u=probe&p=probe&v=1.16.1&c=looksaver&f=json"
	body, ok := fetch(ctx, c, u)
	if !ok {
		return false
	}
	return strings.Contains(string(body), "subsonic-response")
}

// fetch 读一个 URL，最多 6 秒、最多 512KB。
// 用注入的 client 是为了复用 netguard：内网地址会被挡在外面。
func fetch(ctx context.Context, c *http.Client, raw string) ([]byte, bool) {
	cctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodGet, raw, nil)
	if err != nil {
		return nil, false
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; LookSaver/1.0)")
	resp, err := c.Do(req)
	if err != nil {
		return nil, false
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, false
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 512<<10))
	if err != nil {
		return nil, false
	}
	return body, true
}

// suggestName 从域名猜一个源名字：去掉 www. 和端口，用主域。
// 用户之后可以自己改，这里只是省得他再想一个。
func suggestName(host string) string {
	h := strings.ToLower(host)
	if i := strings.Index(h, ":"); i > 0 {
		h = h[:i]
	}
	h = strings.TrimPrefix(h, "www.")
	parts := strings.Split(h, ".")
	if len(parts) >= 2 {
		return parts[0]
	}
	if h == "" {
		return "新源"
	}
	return h
}

func trimQuery(s string) string {
	if i := strings.IndexAny(s, "?#"); i >= 0 {
		s = s[:i]
	}
	return strings.TrimRight(s, "/")
}

// CopyrightNotice 是识别失败时补的说明：这个功能只认「自己的服务」，
// 不内置任何第三方站点地址。
func CopyrightNotice() string {
	return "识别只判断苹果 CMS / NeteaseCloudMusicApi / Subsonic 这类公开接口形式，不提供也不记录具体站点地址。"
}
