package drive

// 百度网盘的转存实现（网页版接口，不是开放平台）。
//
// 和夸克一样：不需要开发者资质，用网页版 Cookie 就能跑；代价是没有版本承诺。
// 百度这块比夸克更容易被风控：`bdstoken` 要从页面里取、转存要带 `sekey`、
// 非会员一次转存的数量也有限制，所以错误处理一律翻译成带 Code 的 *Error。
//
// 注意：这套实现没有在真实账号上跑过（没有百度会员测试号），接口字段按
// 网页版抓包的形态写，并用 httptest 覆盖了解析与错误分支。绑定后第一次转存
// 如果报错，先用 `looksaver drive probe --type baidu` 定位是哪一步。

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const baiduBase = "https://pan.baidu.com"

type baidu struct {
	cookie string
	hc     *http.Client
	base   string

	tokenMu sync.Mutex
	token   string
}

func newBaidu(cookie string) *baidu {
	return &baidu{
		cookie: strings.TrimSpace(cookie),
		hc:     &http.Client{Timeout: 25 * time.Second},
	}
}

func (b *baidu) baseURL() string {
	if b.base != "" {
		return b.base
	}
	return baiduBase
}

func (b *baidu) Type() string { return "baidu" }

var (
	baiduShareIDRe = regexp.MustCompile(`"shareid"\s*:\s*(\d+)`)
	baiduUKRe      = regexp.MustCompile(`"share_uk"\s*:\s*"?(?:uk"?\s*:\s*)?(\d+)`)
	baiduRandskRe  = regexp.MustCompile(`"randsk"\s*:\s*"([^"]+)"`)
	baiduTitleRe   = regexp.MustCompile(`<title>([^<]+)</title>`)
)

// call 发一个请求。errno 非 0 时按白名单决定是「当成功」还是「报错」。
func (b *baidu) call(ctx context.Context, method, path string, form url.Values, out any, allow ...int) ([]byte, error) {
	return b.do(ctx, method, path, form, out, "", allow...)
}

// do 是 call 的本体，多一个 extraCookie：提取码验过之后要靠 BDCLND 这个 cookie
// 才能打开分享页，它不该被并进账号 Cookie 里长期保存。
func (b *baidu) do(ctx context.Context, method, path string, form url.Values, out any, extraCookie string, allow ...int) ([]byte, error) {
	u := b.baseURL() + path
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return nil, errf(CodeUnknown, "构造请求失败：%v", err)
	}
	cookie := mergeCookie(b.cookie, extraCookie)
	req.Header.Set("Cookie", cookie)
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")
	req.Header.Set("Referer", "https://pan.baidu.com/disk/main")
	req.Header.Set("Accept", "application/json, text/plain, */*")
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}

	resp, err := b.hc.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, errf(CodeNetwork, "请求百度网盘超时")
		}
		return nil, errf(CodeNetwork, "连不上百度网盘：%v", err)
	}
	defer resp.Body.Close()

	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode == http.StatusTooManyRequests {
		return nil, errf(CodeRateLimited, "请求太频繁，被百度限流了，等几分钟再试")
	}

	// 大部分接口回 JSON，但分享页是 HTML，调用方自己判断
	var head struct {
		Errno   int    `json:"errno"`
		ErrMsg  string `json:"errmsg"`
		ShowMsg string `json:"show_msg"`
	}
	if json.Unmarshal(raw, &head) == nil {
		if head.Errno != 0 {
			for _, a := range allow {
				if head.Errno == a {
					return raw, nil
				}
			}
			return nil, mapBaiduErr(head.Errno, firstNonEmptyStr(head.ShowMsg, head.ErrMsg))
		}
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			return raw, errf(CodeUnknown, "解析百度返回失败：%v", err)
		}
	}
	return raw, nil
}

func mapBaiduErr(errno int, msg string) error {
	switch errno {
	case -6:
		return errf(CodeCookieExpired, "Cookie 已失效（百度返回 -6），请重新登录 pan.baidu.com 后复制新的 Cookie")
	case 105, 106:
		return errf(CodeShareInvalid, "分享已失效或链接不对：%s", msg)
	case 111:
		return errf(CodePasscodeNeeded, "需要提取码，或者提取码不对")
	case -9, -7:
		return errf(CodeDirNotFound, "网盘里没有这个目录")
	case 112, -33:
		return errf(CodeQuotaExceeded, "网盘空间不足：%s", msg)
	case 12, 4:
		return errf(CodeUnknown, "文件已存在，没有重复转存")
	}
	if strings.Contains(msg, "验证") || strings.Contains(msg, "登录") {
		return errf(CodeCookieExpired, "百度要求重新验证（%s），请换一条新的 Cookie", msg)
	}
	if msg == "" {
		return errf(CodeUnknown, "百度返回错误（errno=%d）", errno)
	}
	return errf(CodeUnknown, "百度返回：%s（errno=%d）", msg, errno)
}

// Check 拉容量与昵称。昵称接口失败不影响体检结论，不报错。
func (b *baidu) Check(ctx context.Context) (Info, error) {
	var q struct {
		Total int64 `json:"total"`
		Used  int64 `json:"used"`
	}
	if _, err := b.call(ctx, http.MethodGet, "/api/quota?checkfree=1&checkexpire=1&web=1", nil, &q); err != nil {
		return Info{}, err
	}
	info := Info{Used: q.Used, Total: q.Total}
	var n struct {
		BaiduName string `json:"baidu_name"`
		Netdisk   string `json:"netdisk_name"`
	}
	if _, err := b.call(ctx, http.MethodGet, "/rest/2.0/xpan/nas?method=uinfo&web=1", nil, &n); err == nil {
		info.Nickname = firstNonEmptyStr(n.BaiduName, n.Netdisk)
	}
	return info, nil
}

// bdstoken 是网页版所有写操作的通行证，从模板变量接口取，进程内缓存。
func (b *baidu) bdstoken(ctx context.Context) (string, error) {
	b.tokenMu.Lock()
	defer b.tokenMu.Unlock()
	if b.token != "" {
		return b.token, nil
	}
	var r struct {
		Result struct {
			Bdstoken string `json:"bdstoken"`
		} `json:"result"`
	}
	_, err := b.call(ctx, http.MethodGet, "/api/gettemplatevariable?fields=%5B%22bdstoken%22%5D&web=1", nil, &r)
	if err != nil {
		return "", err
	}
	if r.Result.Bdstoken == "" {
		return "", errf(CodeCookieExpired, "拿不到 bdstoken，Cookie 可能不完整（要有 BDUSS 和 STOKEN）")
	}
	b.token = r.Result.Bdstoken
	return b.token, nil
}

// baiduSurl 从分享链接里抠分享短码：https://pan.baidu.com/s/1abcDEF → 1abcDEF
func baiduSurl(shareURL string) (string, error) {
	u := strings.TrimSpace(shareURL)
	if u == "" {
		return "", errf(CodeShareInvalid, "分享链接为空")
	}
	if !strings.Contains(u, "://") {
		if isAlnum(u) {
			return u, nil
		}
		return "", errf(CodeShareInvalid, "看不懂这个分享码")
	}
	parsed, err := url.Parse(u)
	if err != nil {
		return "", errf(CodeShareInvalid, "分享链接解析失败")
	}
	if !strings.Contains(strings.ToLower(parsed.Hostname()), "baidu.com") {
		return "", errf(CodeShareInvalid, "这不是百度的链接（%s）", parsed.Hostname())
	}
	if i := strings.Index(u, "/s/"); i >= 0 {
		rest := u[i+3:]
		for _, sep := range []string{"?", "#", "/"} {
			if j := strings.Index(rest, sep); j >= 0 {
				rest = rest[:j]
			}
		}
		rest = strings.TrimSpace(rest)
		if rest != "" {
			return rest, nil
		}
	}
	return "", errf(CodeShareInvalid, "链接里没有分享码")
}

type baiduItem struct {
	FsID   int64  `json:"fs_id"`
	Name   string `json:"server_filename"`
	Path   string `json:"path"`
	IsDir  int    `json:"isdir"`
	Size   int64  `json:"size"`
	FID2   string `json:"fid"`
	ToFsID int64  `json:"to_fs_id"`
}

// parseBaiduSharePage 从分享页 HTML 里抽 shareid / uk / randsk / 文件列表。
// 页面结构一年能改两版，所以每一段都单独判断，缺哪段就给对应的错误。
func parseBaiduSharePage(html string) (shareID, shareUK, randsk string, items []baiduItem, title string, err error) {
	if strings.Contains(html, "请输入提取码") || strings.Contains(html, "verify-password") {
		return "", "", "", nil, "", errf(CodePasscodeNeeded, "这个分享需要提取码，或者提取码不对")
	}
	if m := baiduShareIDRe.FindStringSubmatch(html); m != nil {
		shareID = m[1]
	}
	if m := baiduUKRe.FindStringSubmatch(html); m != nil {
		shareUK = m[1]
	}
	if m := baiduRandskRe.FindStringSubmatch(html); m != nil {
		randsk = m[1]
	}
	if m := baiduTitleRe.FindStringSubmatch(html); m != nil {
		title = strings.TrimSpace(m[1])
		if i, j := strings.Index(title, "《"), strings.LastIndex(title, "》"); i >= 0 && j > i {
			title = title[i+len("《") : j]
		}
	}
	if raw, ok := decodeJSONArrayAt(html, `"file_list"`); ok {
		_ = json.Unmarshal(raw, &items)
	}
	if shareID == "" || shareUK == "" {
		if strings.Contains(html, "链接不存在") || strings.Contains(html, "分享已取消") || strings.Contains(html, "已失效") {
			return "", "", "", nil, "", errf(CodeShareInvalid, "分享已失效")
		}
		return "", "", "", nil, "", errf(CodeShareInvalid, "没在分享页里找到 shareid / share_uk，可能是新改版页面")
	}
	return shareID, shareUK, randsk, items, title, nil
}

// decodeJSONArrayAt 从一段文本里定位 marker，再把它后面的 JSON 数组整体解出来。
// 用 Decoder 而不是正则，是因为 file_list 里还有嵌套对象，正则切不准。
func decodeJSONArrayAt(s, marker string) (json.RawMessage, bool) {
	idx := strings.Index(s, marker)
	if idx < 0 {
		return nil, false
	}
	rest := s[idx+len(marker):]
	if i := strings.Index(rest, "["); i >= 0 {
		rest = rest[i:]
	} else {
		return nil, false
	}
	dec := json.NewDecoder(strings.NewReader(rest))
	var raw json.RawMessage
	if err := dec.Decode(&raw); err != nil {
		return nil, false
	}
	return raw, true
}

// verifyPwd 用提取码换 BDCLND。百度网页版不认 URL 上的 ?pwd=，
// 只认校验接口发下来、再带在 Cookie 里的这个令牌——以前直接在链接后拼 pwd，
// 页面永远停在「请输入提取码」，表现成「提取码填对了也说不对」。
func (b *baidu) verifyPwd(ctx context.Context, surl, pwd string) (string, error) {
	q := url.Values{}
	q.Set("surl", surl)
	q.Set("t", strconv.FormatInt(time.Now().UnixMilli(), 10))
	q.Set("channel", "chunlei")
	q.Set("web", "1")
	q.Set("app_id", "250528")
	q.Set("clienttype", "0")
	form := url.Values{}
	form.Set("pwd", pwd)
	form.Set("vcode", "")
	form.Set("vcode_str", "")

	var out struct {
		Errno  int    `json:"errno"`
		Randsk string `json:"randsk"`
	}
	if _, err := b.call(ctx, http.MethodPost, "/share/verify?"+q.Encode(), form, &out, 0); err != nil {
		// 190 / -9 是百度对「提取码不对」的两种回法，翻译成用户能看懂的那句
		if e, ok := err.(*Error); ok && (e.Code == CodeUnknown || e.Code == CodePasscodeNeeded) {
			return "", errf(CodePasscodeNeeded, "提取码不对，或者这条分享换了新提取码")
		}
		return "", err
	}
	if out.Randsk == "" {
		return "", errf(CodePasscodeNeeded, "提取码没通过校验，确认一下是不是填错了")
	}
	return out.Randsk, nil
}

// mergeCookie 把 extra（形如 "BDCLND=xxx"）并进账号 Cookie，同名项以 extra 为准。
// 账号 Cookie 里常常还留着上一次的 BDCLND，直接拼在后面时百度读到的是第一个（旧的），
// 页面就还是「请输入提取码」——提取码明明是对的。
func mergeCookie(base, extra string) string {
	extra = strings.TrimSpace(extra)
	if extra == "" {
		return base
	}
	name := extra
	if i := strings.Index(extra, "="); i > 0 {
		name = extra[:i+1]
	}
	kept := make([]string, 0, 8)
	for _, p := range strings.Split(base, ";") {
		p = strings.TrimSpace(p)
		if p == "" || strings.HasPrefix(p, name) {
			continue
		}
		kept = append(kept, p)
	}
	kept = append(kept, extra)
	return strings.Join(kept, "; ")
}

// baiduVerifySurl 把分享码换成校验接口要的 surl。
// 新版分享码是「1 + 22 位」，百度自己的 302 也会把它改写成 ?surl=（去掉开头那个 1），
// 校验接口认的是去掉 1 的形态；带 1 去校验只会拿回 errno=105（看着像「分享失效」）。
func baiduVerifySurl(code string) string {
	if len(code) == 23 && strings.HasPrefix(code, "1") {
		return code[1:]
	}
	return code
}

func (b *baidu) Share(ctx context.Context, shareURL, passcode string) (Share, error) {
	surl, err := baiduSurl(shareURL)
	if err != nil {
		return Share{}, err
	}
	extra := ""
	verifyRandsk := ""
	if p := strings.TrimSpace(passcode); p != "" {
		randsk, err := b.verifyPwd(ctx, baiduVerifySurl(surl), p)
		if err != nil {
			return Share{}, err
		}
		verifyRandsk = randsk
		// randsk 从接口里出来就已经是转义过的（%2B / %2F），再 escape 一次就变双重编码，
		// 百度认不出来，表现成「提取码明明对了，打开还是提取码页」。
		extra = "BDCLND=" + randsk
	}
	raw, err := b.do(ctx, http.MethodGet, "/s/"+url.PathEscape(surl), nil, nil, extra)
	if err != nil {
		return Share{}, err
	}
	shareID, uk, randsk, items, title, err := parseBaiduSharePage(string(raw))
	if err != nil {
		return Share{}, err
	}
	// 进了内页之后页面里通常不再带 randsk，转存要的 sekey 就是校验那一步拿到的值。
	if randsk == "" {
		randsk = verifyRandsk
	}
	out := Share{PwdID: shareID, Stoken: randsk, Title: title, Total: len(items)}
	for _, it := range items {
		out.Items = append(out.Items, Item{
			FID:   strconv.FormatInt(it.FsID, 10),
			Name:  it.Name,
			Dir:   it.IsDir == 1,
			Size:  it.Size,
			Token: uk, // 百度的转存按 fsid 走，uk 存在 Token 里，Save 时统一取
		})
	}
	if len(out.Items) == 0 {
		return out, errf(CodeShareInvalid, "分享里没东西（可能是空目录）")
	}
	return out, nil
}

func (b *baidu) Save(ctx context.Context, shareURL, passcode, toDir string, fids []string) (int, error) {
	sh, err := b.Share(ctx, shareURL, passcode)
	if err != nil {
		return 0, err
	}
	uk := ""
	if len(sh.Items) > 0 {
		uk = sh.Items[0].Token
	}
	if uk == "" {
		return 0, errf(CodeShareInvalid, "没拿到分享者 uk，重新解析分享再试")
	}

	want := make(map[string]bool, len(fids))
	for _, f := range fids {
		want[f] = true
	}
	var ids []string
	for _, it := range sh.Items {
		if len(want) > 0 && !want[it.FID] && !want[it.Name] {
			continue
		}
		ids = append(ids, it.FID)
	}
	if len(ids) == 0 {
		return 0, errf(CodeUnknown, "没有可保存的条目")
	}

	// 百度 transfer 接口的 path 只认「/a/b」这种带前导斜杠的形态：
	// 传「LookSaver/读懂红楼」会回 errno=2「转存路径不存在」，即使目录刚建好。
	dir := "/" + strings.Trim(strings.TrimSpace(toDir), "/")
	if dir != "/" {
		if err := b.ensureDir(ctx, dir); err != nil {
			return 0, err
		}
	}

	token, err := b.bdstoken(ctx)
	if err != nil {
		return 0, err
	}
	q := url.Values{}
	q.Set("shareid", sh.PwdID)
	q.Set("from", uk)
	q.Set("bdstoken", token)
	if sh.Stoken != "" {
		// sekey 是校验提取码拿到的 randsk。分享页/Cookie 里的那份是「已编码」形态（%2B 等），
		// 但 transfer 接口要的是解码后的原文，再由 url.Values.Encode() 编一次。
		// 直接塞编码形态会被编成 %252B，百度按原文比对就报 errno=200025「提取码输入错误」。
		sekey := sh.Stoken
		if un, e := url.QueryUnescape(sekey); e == nil {
			sekey = un
		}
		q.Set("sekey", sekey)
	}
	q.Set("channel", "chunlei")
	q.Set("clienttype", "0")
	q.Set("web", "1")

	form := url.Values{}
	form.Set("fsidlist", "["+strings.Join(ids, ",")+"]")
	form.Set("path", dir)

	// errno 12 = 已存在，当成功处理，否则重复转存会一直报错
	if _, err := b.call(ctx, http.MethodPost, "/share/transfer?"+q.Encode(), form, nil, 12, 4); err != nil {
		if e, ok := err.(*Error); ok && e.Code == CodeUnknown && strings.Contains(e.Msg, "已存在") {
			return len(ids), nil
		}
		return 0, err
	}
	return len(ids), nil
}

// ensureDir 逐级创建目录，已经存在的不报错。
func (b *baidu) ensureDir(ctx context.Context, path string) error {
	token, err := b.bdstoken(ctx)
	if err != nil {
		return err
	}
	parts := strings.Split(strings.Trim(path, "/"), "/")
	cur := ""
	for _, p := range parts {
		if p == "" {
			continue
		}
		cur += "/" + p
		var list struct {
			List []baiduItem `json:"list"`
		}
		q := url.Values{}
		q.Set("dir", cur)
		q.Set("start", "0")
		q.Set("limit", "1")
		q.Set("web", "1")
		q.Set("bdstoken", token)
		if _, err := b.call(ctx, http.MethodGet, "/api/list?"+q.Encode(), nil, &list); err == nil && len(list.List) > 0 {
			continue
		}
		form := url.Values{}
		form.Set("path", cur)
		form.Set("isdir", "1")
		form.Set("block_list", "[]")
		if _, err := b.call(ctx, http.MethodPost, "/api/create?a=commit&web=1&bdstoken="+url.QueryEscape(token), form, nil); err != nil {
			return errf(CodeDirNotFound, "建目录 %s 失败：%v", cur, err)
		}
	}
	return nil
}

func (b *baidu) ListDirs(ctx context.Context, path string) ([]DirEntry, error) {
	token, err := b.bdstoken(ctx)
	if err != nil {
		return nil, err
	}
	// 百度要求 dir 带前导斜杠（表单里传「我的资源」会直接吃 errno=-7），
	// 而接口里的目录路径统一是「无前导斜杠」的形态，这里补上。
	dir := "/" + strings.Trim(strings.TrimSpace(path), "/")
	if dir == "/" {
		dir = "/"
	}
	q := url.Values{}
	q.Set("dir", dir)
	q.Set("order", "name")
	q.Set("start", "0")
	q.Set("limit", "200")
	q.Set("web", "1")
	q.Set("bdstoken", token)

	var list struct {
		List []baiduItem `json:"list"`
	}
	if _, err := b.call(ctx, http.MethodGet, "/api/list?"+q.Encode(), nil, &list); err != nil {
		return nil, err
	}
	out := make([]DirEntry, 0, len(list.List))
	for _, it := range list.List {
		if it.IsDir != 1 {
			continue
		}
		out = append(out, DirEntry{Name: it.Name, FID: it.Path})
	}
	return out, nil
}

func (b *baidu) Upload(ctx context.Context, req UploadRequest) (UploadResult, error) {
	return UploadResult{}, errf(CodeNotSupported, "百度网盘暂不支持从本机上传（可以转存别人的分享）")
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

var _ Provider = (*baidu)(nil)
