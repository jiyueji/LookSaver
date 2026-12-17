package drive

// 115 网盘的转存实现（webapi.115.com 网页版接口）。
//
// 115 的接口比夸克/百度都更难伺候：cookie 里要有 UID/CID/SEID/KID 四个值，
// 目录用数字 cid 而不是路径，还有一堆「state:false + error 文案」的软失败。
// 这里把「软失败」统一翻译成带 Code 的 *Error，前端才能给出可操作的提示。
//
// 注意：没有在真实 115 账号上跑过，字段按 webapi 的常见形态写，并用 httptest
// 覆盖了解析和错误分支。绑定后先点一次「重新体检」确认 cookie 有效。

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const pan115Base = "https://webapi.115.com"

type pan115 struct {
	cookie string
	hc     *http.Client
	base   string

	dirMu sync.Mutex
	// path→cid 的缓存，省得每次转存都把整条路径重新查一遍
	dirCache map[string]string
}

func new115(cookie string) *pan115 {
	return &pan115{
		cookie:   strings.TrimSpace(cookie),
		hc:       &http.Client{Timeout: 25 * time.Second},
		dirCache: map[string]string{"/": "0"},
	}
}

func (p *pan115) baseURL() string {
	if p.base != "" {
		return p.base
	}
	return pan115Base
}

func (p *pan115) Type() string { return "115" }

type pan115Resp struct {
	State bool   `json:"state"`
	Error string `json:"error"`
	Errno int    `json:"errno"`
}

func (p *pan115) call(ctx context.Context, method, path string, form url.Values, out any) ([]byte, error) {
	u := p.baseURL() + path
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return nil, errf(CodeUnknown, "构造请求失败：%v", err)
	}
	req.Header.Set("Cookie", p.cookie)
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")
	req.Header.Set("Referer", "https://115.com/")
	req.Header.Set("Accept", "application/json, text/plain, */*")
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}

	resp, err := p.hc.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, errf(CodeNetwork, "请求 115 超时")
		}
		return nil, errf(CodeNetwork, "连不上 115：%v", err)
	}
	defer resp.Body.Close()

	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode == http.StatusTooManyRequests {
		return nil, errf(CodeRateLimited, "请求太频繁，被 115 限流了，等几分钟再试")
	}

	var head pan115Resp
	if json.Unmarshal(raw, &head) == nil && (head.State == false || head.Error != "") {
		return nil, map115Err(head.Error, head.Errno)
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			return raw, errf(CodeUnknown, "解析 115 返回失败：%v", err)
		}
	}
	return raw, nil
}

func map115Err(msg string, errno int) error {
	low := strings.ToLower(msg)
	switch {
	case strings.Contains(msg, "登录") || strings.Contains(msg, "未登") || strings.Contains(low, "login"):
		return errf(CodeCookieExpired, "Cookie 已失效（%s），请重新登录 115.com 后复制新的 Cookie", msg)
	case strings.Contains(msg, "提取码") || strings.Contains(msg, "密码") || strings.Contains(msg, "验证码"):
		return errf(CodePasscodeNeeded, "提取码不对，或者这个分享需要验证码")
	case strings.Contains(msg, "分享") && (strings.Contains(msg, "不存在") || strings.Contains(msg, "失效") || strings.Contains(msg, "取消") || strings.Contains(msg, "过期")):
		return errf(CodeShareInvalid, "分享已失效：%s", msg)
	case strings.Contains(msg, "空间") || strings.Contains(msg, "容量") || strings.Contains(msg, "不足"):
		return errf(CodeQuotaExceeded, "网盘空间不足：%s", msg)
	case strings.Contains(msg, "频繁") || strings.Contains(low, "rate"):
		return errf(CodeRateLimited, "被 115 限流了，稍后再试")
	case msg == "":
		return errf(CodeUnknown, "115 返回错误（errno=%d）", errno)
	default:
		return errf(CodeUnknown, "115 返回：%s（errno=%d）", msg, errno)
	}
}

// Check 先确认登录态，再尽力取容量（取不到不算失败）。
func (p *pan115) Check(ctx context.Context) (Info, error) {
	var probe struct {
		State bool              `json:"state"`
		Data  []json.RawMessage `json:"data"`
	}
	if _, err := p.call(ctx, http.MethodGet, "/files?aid=1&cid=0&offset=0&limit=1&show_dir=1&natsort=1", nil, &probe); err != nil {
		return Info{}, err
	}

	var space struct {
		Data struct {
			AllTotal struct {
				Size int64 `json:"size"`
			} `json:"all_total"`
			AllUse struct {
				Size int64 `json:"size"`
			} `json:"all_use"`
		} `json:"data"`
	}
	info := Info{}
	if _, err := p.call(ctx, http.MethodGet, "/user/space_info", nil, &space); err == nil {
		info.Total = space.Data.AllTotal.Size
		info.Used = space.Data.AllUse.Size
	}
	return info, nil
}

// ShareCode 从 115 分享链接里抠分享码：https://115.com/s/sw123abc?password=x → sw123abc
func pan115ShareCode(shareURL string) (string, error) {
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
	host := strings.ToLower(parsed.Hostname())
	if !strings.Contains(host, "115.com") && !strings.Contains(host, "115cdn.com") {
		return "", errf(CodeShareInvalid, "这不是 115 的链接（%s）", host)
	}
	if i := strings.Index(u, "/s/"); i >= 0 {
		rest := u[i+3:]
		for _, sep := range []string{"?", "#", "/"} {
			if j := strings.Index(rest, sep); j >= 0 {
				rest = rest[:j]
			}
		}
		if rest = strings.TrimSpace(rest); rest != "" {
			return rest, nil
		}
	}
	return "", errf(CodeShareInvalid, "链接里没有分享码")
}

type pan115Item struct {
	FID      json.Number `json:"fid"`
	CID      string      `json:"cid"`
	Name     string      `json:"file_name"`
	Size     string      `json:"file_size"`
	IsDir    int         `json:"is_dir"`
	ShareFID string      `json:"share_fid"`
}

type pan115Snap struct {
	State bool   `json:"state"`
	Error string `json:"error"`
	Data  struct {
		ShareID    json.Number `json:"share_id"`
		ShareTitle string      `json:"share_title"`
		ReceiveID  json.Number `json:"receive_id"`
		ShareInfo  struct {
			ShareID   json.Number `json:"share_id"`
			ReceiveID json.Number `json:"receive_id"`
			Title     string      `json:"share_title"`
		} `json:"share_info"`
		FileList []pan115Item `json:"file_list"`
	} `json:"data"`
}

func (p *pan115) Share(ctx context.Context, shareURL, passcode string) (Share, error) {
	code, err := pan115ShareCode(shareURL)
	if err != nil {
		return Share{}, err
	}
	q := url.Values{}
	q.Set("share_code", code)
	q.Set("offset", "0")
	q.Set("limit", "200")
	if pc := strings.TrimSpace(passcode); pc != "" {
		q.Set("receive_code", pc)
	}
	var snap pan115Snap
	if _, err := p.call(ctx, http.MethodGet, "/share/snap?"+q.Encode(), nil, &snap); err != nil {
		return Share{}, err
	}

	id := string(snap.Data.ShareID)
	if id == "" {
		id = string(snap.Data.ShareInfo.ShareID)
	}
	title := firstNonEmptyStr(snap.Data.ShareTitle, snap.Data.ShareInfo.Title)
	receive := string(snap.Data.ReceiveID)
	if receive == "" || receive == "0" {
		receive = string(snap.Data.ShareInfo.ReceiveID)
	}
	if id == "" || id == "0" {
		return Share{}, errf(CodeShareInvalid, "拿不到 share_id，链接可能已失效")
	}

	out := Share{PwdID: id, Title: title, Total: len(snap.Data.FileList)}
	for _, it := range snap.Data.FileList {
		fid := string(it.FID)
		if it.ShareFID != "" {
			fid = it.ShareFID
		}
		if fid == "" {
			continue
		}
		size, _ := strconv.ParseInt(it.Size, 10, 64)
		out.Items = append(out.Items, Item{
			FID:   fid,
			Name:  it.Name,
			Dir:   it.IsDir == 1,
			Size:  size,
			Token: receive, // 转存时每个文件都要带 receive_id，存在 Token 里统一取
		})
	}
	if len(out.Items) == 0 {
		return out, errf(CodeShareInvalid, "分享里没东西（可能是空目录）")
	}
	return out, nil
}

func (p *pan115) Save(ctx context.Context, shareURL, passcode, toDir string, fids []string) (int, error) {
	sh, err := p.Share(ctx, shareURL, passcode)
	if err != nil {
		return 0, err
	}
	receive := ""
	if len(sh.Items) > 0 {
		receive = sh.Items[0].Token
	}
	if receive == "" {
		return 0, errf(CodeShareInvalid, "没拿到 receive_id，重新解析分享再试")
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

	cid := "0"
	if dir := strings.TrimSpace(toDir); dir != "" && dir != "/" {
		cid, err = p.ensureDir(ctx, dir)
		if err != nil {
			return 0, err
		}
	}

	form := url.Values{}
	form.Set("share_id", sh.PwdID)
	form.Set("receive_id", receive)
	form.Set("file_id", strings.Join(ids, ","))
	form.Set("cid", cid)
	if _, err := p.call(ctx, http.MethodPost, "/share/receive", form, nil); err != nil {
		return 0, err
	}
	return len(ids), nil
}

// ensureDir 把「/a/b」这样的路径换成 cid，缺的目录顺手建掉（转存用）。
func (p *pan115) ensureDir(ctx context.Context, path string) (string, error) {
	return p.walkDir(ctx, path, true)
}

// findDir 只查不建：给「选目录」用。浏览一个还没建的目录时，用户只是想知道
// 它存不存在，不该顺手在他网盘里造一个空文件夹。
func (p *pan115) findDir(ctx context.Context, path string) (string, error) {
	return p.walkDir(ctx, path, false)
}

func (p *pan115) walkDir(ctx context.Context, path string, create bool) (string, error) {
	path = "/" + strings.Trim(path, "/")
	p.dirMu.Lock()
	if cid, ok := p.dirCache[path]; ok {
		p.dirMu.Unlock()
		return cid, nil
	}
	p.dirMu.Unlock()

	cur := "0"
	curPath := ""
	for _, seg := range strings.Split(strings.Trim(path, "/"), "/") {
		if seg == "" {
			continue
		}
		nextPath := curPath + "/" + seg
		p.dirMu.Lock()
		hit, ok := p.dirCache[nextPath]
		p.dirMu.Unlock()
		if ok {
			cur, curPath = hit, nextPath
			continue
		}

		q := url.Values{}
		q.Set("aid", "1")
		q.Set("cid", cur)
		q.Set("offset", "0")
		q.Set("limit", "200")
		q.Set("show_dir", "1")
		q.Set("natsort", "1")
		var list struct {
			Data []pan115Item `json:"data"`
		}
		if _, err := p.call(ctx, http.MethodGet, "/files?"+q.Encode(), nil, &list); err != nil {
			return "", err
		}
		found := ""
		for _, it := range list.Data {
			if it.Name == seg && it.FID.String() == "0" && it.CID != "" && it.CID != cur {
				found = it.CID
				break
			}
		}
		if found == "" {
			if !create {
				return "", errf(CodeDirNotFound, "115 网盘里没有这个目录：%s", nextPath)
			}
			form := url.Values{}
			form.Set("pid", cur)
			form.Set("cname", seg)
			var created struct {
				State bool        `json:"state"`
				Error string      `json:"error"`
				CID   json.Number `json:"cid"`
			}
			if _, err := p.call(ctx, http.MethodPost, "/files/add", form, &created); err != nil {
				return "", errf(CodeDirNotFound, "建目录 %s 失败：%v", nextPath, err)
			}
			found = string(created.CID)
			if found == "" || found == "0" {
				return "", errf(CodeDirNotFound, "建目录 %s 时没拿到 cid", nextPath)
			}
		}
		p.dirMu.Lock()
		p.dirCache[nextPath] = found
		p.dirMu.Unlock()
		cur, curPath = found, nextPath
	}
	return cur, nil
}

func (p *pan115) ListDirs(ctx context.Context, path string) ([]DirEntry, error) {
	dir := strings.TrimSpace(path)
	cid := "0"
	var err error
	if dir != "" && dir != "/" {
		cid, err = p.findDir(ctx, dir)
		if err != nil {
			return nil, err
		}
	}
	q := url.Values{}
	q.Set("aid", "1")
	q.Set("cid", cid)
	q.Set("offset", "0")
	q.Set("limit", "200")
	q.Set("show_dir", "1")
	q.Set("natsort", "1")
	var list struct {
		Data []pan115Item `json:"data"`
	}
	if _, err := p.call(ctx, http.MethodGet, "/files?"+q.Encode(), nil, &list); err != nil {
		return nil, err
	}
	base := "/" + strings.Trim(dir, "/")
	if base == "//" || base == "/" {
		base = ""
	}
	out := make([]DirEntry, 0, len(list.Data))
	for _, it := range list.Data {
		if it.FID.String() != "0" || it.CID == "" || it.CID == cid {
			continue // 不是目录
		}
		out = append(out, DirEntry{Name: it.Name, FID: base + "/" + it.Name})
	}
	return out, nil
}

func (p *pan115) Upload(ctx context.Context, req UploadRequest) (UploadResult, error) {
	return UploadResult{}, errf(CodeNotSupported, "115 暂不支持从本机上传（可以转存别人的分享）")
}

var _ Provider = (*pan115)(nil)
