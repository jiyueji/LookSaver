package drive

// 夸克网盘的转存实现。
//
// 走的是网页版自己在用的那三个接口（token → detail → save），不是开放平台：
// 优点是不需要开发者资质，缺点是没有版本承诺，风控一变就得跟。
// 所以这里对错误的处理比对成功的处理更用心——任何异常都翻译成带 Code 的
// *Error，并保留原始 message，用户看到的是「Cookie 过期，请重新绑定」，
// 日志里留的是夸克自己说的那句话。

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const quarkBase = "https://drive-pc.quark.cn"

type quark struct {
	cookie string
	hc     *http.Client
	// base 与 ossBase 只给测试用：把请求指向 httptest，不必真连夸克。
	// 生产路径永远是常量 quarkBase 与 pre 返回的 OSS 域名。
	base    string
	ossBase string
}

func newQuark(cookie string) *quark {
	return &quark{
		cookie: strings.TrimSpace(cookie),
		hc:     &http.Client{Timeout: 20 * time.Second},
	}
}

// baseURL 让 call/uploadCall 在测试里也能打到本地假服务。
func (q *quark) baseURL() string {
	if q.base != "" {
		return q.base
	}
	return quarkBase
}

func (q *quark) Type() string { return "quark" }

type quarkResp struct {
	Status  int             `json:"status"`
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

func (q *quark) call(ctx context.Context, method, path string, body any, out any) error {
	u := q.baseURL() + path
	if !strings.Contains(u, "?") {
		u += "?pr=ucpro&fr=pc&uc_param_str="
	} else {
		u += "&pr=ucpro&fr=pc&uc_param_str="
	}

	var rd io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return errf(CodeUnknown, "请求序列化失败：%v", err)
		}
		rd = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return errf(CodeUnknown, "构造请求失败：%v", err)
	}
	req.Header.Set("Cookie", q.cookie)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/plain, */*")
	req.Header.Set("Referer", "https://pan.quark.cn/")
	req.Header.Set("Origin", "https://pan.quark.cn")
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")

	resp, err := q.hc.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return errf(CodeNetwork, "请求夸克超时")
		}
		return errf(CodeNetwork, "连不上夸克：%v", err)
	}
	defer resp.Body.Close()

	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode == http.StatusUnauthorized {
		return errf(CodeCookieExpired, "Cookie 已失效，请重新登录夸克网页版后复制新的 Cookie")
	}
	if resp.StatusCode == http.StatusForbidden {
		// 403 在夸克里更多是业务拒绝，不是登录态问题：转存 token 校验失败
		// 就是 403 + 41020。一律翻成「Cookie 失效」会让用户白换十次 Cookie。
		var r quarkResp
		if err := json.Unmarshal(raw, &r); err == nil && (r.Message != "" || r.Code != 0) {
			return mapQuarkErr(r.Status, r.Code, r.Message, resp.StatusCode)
		}
		return errf(CodeUnknown, "夸克拒绝了这次请求（HTTP 403）：%s", snippet(raw))
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		return errf(CodeRateLimited, "请求太频繁，被夸克限流了，等几分钟再试")
	}

	var r quarkResp
	if err := json.Unmarshal(raw, &r); err != nil {
		return errf(CodeUnknown, "夸克返回了非 JSON 内容（HTTP %d）：%s", resp.StatusCode, snippet(raw))
	}
	if r.Status != 200 || r.Code != 0 {
		return mapQuarkErr(r.Status, r.Code, r.Message, resp.StatusCode)
	}
	if out != nil && len(r.Data) > 0 {
		if err := json.Unmarshal(r.Data, out); err != nil {
			return errf(CodeUnknown, "解析夸克返回失败：%v", err)
		}
	}
	return nil
}

func mapQuarkErr(status, code int, msg string, httpStatus int) error {
	low := strings.ToLower(msg)
	switch {
	case status == 401 || strings.Contains(msg, "登录") || strings.Contains(low, "login"):
		return errf(CodeCookieExpired, "Cookie 已失效（%s），请重新绑定", msg)
	case strings.Contains(msg, "提取码") || strings.Contains(msg, "密码"):
		return errf(CodePasscodeNeeded, "这个分享需要提取码，或者提取码不对")
	case strings.Contains(msg, "分享") && (strings.Contains(msg, "不存在") || strings.Contains(msg, "失效") || strings.Contains(msg, "取消")):
		return errf(CodeShareInvalid, "分享已失效：%s", msg)
	case strings.Contains(msg, "空间") || strings.Contains(msg, "容量"):
		return errf(CodeQuotaExceeded, "网盘空间不足：%s", msg)
	case code == 41020 || strings.Contains(msg, "token校验异常") || strings.Contains(msg, "token 校验异常"):
		// 转存被拒：share_fid_token 与换 token 的那次会话对不上。
		// 这不是登录态问题，换 Cookie 也解决不了，得重新解析分享再来。
		return errf(CodeUnknown, "转存被夸克拒绝：分享令牌校验失败（%s）。重新点一次「转存网盘」让服务端重新解析分享即可", msg)
	case httpStatus == 429 || strings.Contains(low, "rate"):
		return errf(CodeRateLimited, "被夸克限流了，稍后再试")
	case msg == "":
		return errf(CodeUnknown, "夸克返回错误（status=%d code=%d）", status, code)
	default:
		return errf(CodeUnknown, "夸克返回：%s（status=%d code=%d）", msg, status, code)
	}
}

func snippet(b []byte) string {
	s := strings.TrimSpace(string(b))
	if len(s) > 200 {
		s = s[:200] + "…"
	}
	return s
}

// Check 拉一次会员信息：既是连通性测试，也顺手同步容量与昵称。
func (q *quark) Check(ctx context.Context) (Info, error) {
	var d struct {
		Nickname      string `json:"nickname"`
		MemberType    string `json:"member_type"`
		TotalCapacity int64  `json:"total_capacity"`
		UseCapacity   int64  `json:"use_capacity"`
	}
	if err := q.call(ctx, http.MethodGet, "/1/clouddrive/member", nil, &d); err != nil {
		return Info{}, err
	}
	return Info{Nickname: d.Nickname, Used: d.UseCapacity, Total: d.TotalCapacity, Member: d.MemberType}, nil
}

// stoken 换分享的临时令牌。提取码错误在这一步就会暴露。
func (q *quark) stoken(ctx context.Context, pwdID, passcode string) (string, error) {
	var d struct {
		Stoken string `json:"stoken"`
	}
	body := map[string]any{"pwd_id": pwdID, "passcode": passcode}
	if err := q.call(ctx, http.MethodPost, "/1/clouddrive/share/sharepage/token", body, &d); err != nil {
		return "", err
	}
	if d.Stoken == "" {
		return "", errf(CodeShareInvalid, "拿不到分享令牌，链接可能已失效")
	}
	return d.Stoken, nil
}

func (q *quark) Share(ctx context.Context, shareURL, passcode string) (Share, error) {
	pid, err := PwdID(shareURL)
	if err != nil {
		return Share{}, err
	}
	st, err := q.stoken(ctx, pid, strings.TrimSpace(passcode))
	if err != nil {
		return Share{}, err
	}

	// 分享常有多页（一页 50 条），必须翻完：只拿第一页会导致
	// 「明明分享里有 120 个文件，转存只过了 50 个」这种没法解释的 bug。
	type listItem struct {
		FID      string `json:"fid"`
		Token    string `json:"share_fid_token"`
		FileName string `json:"file_name"`
		Dir      bool   `json:"dir"`
		Size     int64  `json:"size"`
	}
	out := Share{PwdID: pid, Stoken: st}
	seen := map[string]bool{}

	for page := 1; page <= 10; page++ {
		var d struct {
			Title string     `json:"title"`
			Total int        `json:"total"`
			List  []listItem `json:"list"`
		}
		p := fmt.Sprintf("/1/clouddrive/share/sharepage/detail?pwd_id=%s&stoken=%s&pdir_fid=0&force=0&_page=%d&_size=50&_fetch_banner=0&_fetch_share=1&_fetch_total=1&_sort=file_type:asc,updated_at:desc",
			url.QueryEscape(pid), url.QueryEscape(st), page)
		if err := q.call(ctx, http.MethodGet, p, nil, &d); err != nil {
			if page == 1 {
				return Share{}, err
			}
			break // 后面几页失败不算整单失败，已拿到的照用
		}
		if page == 1 {
			out.Title = d.Title
			out.Total = d.Total
		}
		if len(d.List) == 0 {
			break
		}
		for _, it := range d.List {
			if seen[it.FID] {
				continue
			}
			seen[it.FID] = true
			out.Items = append(out.Items, Item{FID: it.FID, Token: it.Token, Name: it.FileName, Dir: it.Dir, Size: it.Size})
		}
		if out.Total > 0 && len(out.Items) >= out.Total {
			break
		}
	}

	if len(out.Items) == 0 {
		return out, errf(CodeShareInvalid, "分享里没东西（可能是空目录或已被取消）")
	}
	return out, nil
}

func (q *quark) Save(ctx context.Context, shareURL, passcode, toDir string, fids []string) (int, error) {
	pid, err := PwdID(shareURL)
	if err != nil {
		return 0, err
	}
	// 只解析一次：detail 里的 share_fid_token 与这次换来的 stoken 绑定，
	// 保存时必须原样带回去。以前这里另换了一次 stoken，夸克回 403/41020。
	sh, err := q.Share(ctx, shareURL, passcode)
	if err != nil {
		return 0, err
	}
	st := sh.Stoken
	if st == "" {
		return 0, errf(CodeShareInvalid, "没拿到分享令牌，重新解析分享再试")
	}

	want := make(map[string]bool, len(fids))
	for _, f := range fids {
		want[f] = true
	}
	fidList := make([]string, 0, len(sh.Items))
	tokenList := make([]string, 0, len(sh.Items))
	for _, it := range sh.Items {
		if len(want) > 0 && !want[it.FID] && !want[it.Name] {
			continue
		}
		fidList = append(fidList, it.FID)
		tokenList = append(tokenList, it.Token)
	}
	if len(fidList) == 0 {
		return 0, errf(CodeUnknown, "没有可保存的条目")
	}

	toFID := "0"
	if strings.TrimSpace(toDir) != "" {
		toFID, err = q.ensureDir(ctx, strings.TrimSpace(toDir))
		if err != nil {
			return 0, err
		}
	}

	var d struct {
		TaskID string `json:"task_id"`
	}
	body := map[string]any{
		"fid_list":       fidList,
		"fid_token_list": tokenList,
		"to_pdir_fid":    toFID,
		"pwd_id":         pid,
		"stoken":         st,
		"pdir_fid":       "0",
		"scene":          "link",
	}
	if err := q.call(ctx, http.MethodPost, "/1/clouddrive/share/sharepage/save", body, &d); err != nil {
		return 0, err
	}
	if d.TaskID != "" {
		if err := q.waitTask(ctx, d.TaskID); err != nil {
			return 0, err
		}
	}
	return len(fidList), nil
}

// waitTask 等夸克把转存任务跑完。转存不是同步的，save 只给 task_id。
func (q *quark) waitTask(ctx context.Context, taskID string) error {
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		var d struct {
			Status int    `json:"status"` // 2 = 完成
			ErrMsg string `json:"message"`
		}
		p := "/1/clouddrive/task?task_id=" + url.QueryEscape(taskID) + "&retry_index=0"
		if err := q.call(ctx, http.MethodGet, p, nil, &d); err != nil {
			return err
		}
		switch d.Status {
		case 2:
			return nil
		case 3, 4:
			return errf(CodeUnknown, "转存任务失败：%s", d.ErrMsg)
		}
		select {
		case <-ctx.Done():
			return errf(CodeNetwork, "转存超时")
		case <-time.After(1200 * time.Millisecond):
		}
	}
	return errf(CodeNetwork, "转存任务 60 秒没跑完，去网盘里看看可能已经成功")
}

// ensureDir 把 toDir 解析成目录 fid，路径里缺的层级自动创建。
func (q *quark) ensureDir(ctx context.Context, path string) (string, error) {
	return q.resolveDir(ctx, path, true)
}

// resolveDir 逐级解析 "a/b/c"。
//
// 早期版本只支持「根目录下一层文件夹名」，于是默认值 LookSaver/《书名》会被当成
// 一个名字里带斜杠的目录——用户看到的是文件全堆在根目录，还以为转存失败。
// 多级路径必须逐级找 fid，每一级都没有再建。
func (q *quark) resolveDir(ctx context.Context, path string, create bool) (string, error) {
	clean := strings.Trim(strings.TrimSpace(path), "/")
	clean = strings.ReplaceAll(clean, "\\", "/")
	if clean == "" {
		return "0", nil
	}
	parent := "0"
	for _, seg := range strings.Split(clean, "/") {
		seg = strings.TrimSpace(seg)
		if seg == "" || seg == "." || seg == ".." {
			continue
		}
		fid, err := q.findDir(ctx, parent, seg)
		if err != nil {
			return "", err
		}
		if fid == "" {
			if !create {
				return "", errf(CodeDirNotFound, "网盘里没有这个目录：%s", seg)
			}
			fid, err = q.createDir(ctx, parent, seg)
			if err != nil {
				return "", err
			}
		}
		parent = fid
	}
	return parent, nil
}

// listChildren 列一层目录。夸克里 file_type=0 是文件夹，1 是文件。
func (q *quark) listChildren(ctx context.Context, pdirFid string) ([]DirEntry, error) {
	var list struct {
		List []struct {
			FID      string `json:"fid"`
			FileName string `json:"file_name"`
			FileType int    `json:"file_type"`
			Dir      bool   `json:"dir"`
		} `json:"list"`
	}
	p := "/1/clouddrive/file/sort?pdir_fid=" + url.QueryEscape(pdirFid) +
		"&_page=1&_size=200&_fetch_total=1&_sort=file_type:asc,file_name:asc"
	if err := q.call(ctx, http.MethodGet, p, nil, &list); err != nil {
		return nil, err
	}
	out := make([]DirEntry, 0, len(list.List))
	for _, f := range list.List {
		if !f.Dir && f.FileType != 0 {
			continue
		}
		out = append(out, DirEntry{Name: f.FileName, FID: f.FID})
	}
	return out, nil
}

func (q *quark) findDir(ctx context.Context, parentFid, name string) (string, error) {
	dirs, err := q.listChildren(ctx, parentFid)
	if err != nil {
		return "", err
	}
	for _, d := range dirs {
		if strings.EqualFold(d.Name, name) {
			return d.FID, nil
		}
	}
	return "", nil
}

func (q *quark) createDir(ctx context.Context, parentFid, name string) (string, error) {
	var created struct {
		FID string `json:"fid"`
	}
	body := map[string]any{"pdir_fid": parentFid, "file_name": name, "dir_path": "", "dir_init_lock": false}
	if err := q.call(ctx, http.MethodPost, "/1/clouddrive/file", body, &created); err != nil {
		return "", fmt.Errorf("建目录失败：%w", err)
	}
	if created.FID == "" {
		return "", errf(CodeUnknown, "建目录没返回 fid")
	}
	return created.FID, nil
}

// ListDirs 给前端「选目录」用：列出 path 下的子目录。路径还没建时回 CodeDirNotFound，
// 前端据此提示「转存时会自动创建」，而不是弹一个错误。
func (q *quark) ListDirs(ctx context.Context, path string) ([]DirEntry, error) {
	fid, err := q.resolveDir(ctx, path, false)
	if err != nil {
		return nil, err
	}
	return q.listChildren(ctx, fid)
}
