package drive

// 夸克上传：把本地文件推进自己的网盘。
//
// 协议照 alist 的 quark_uc 驱动抄（那套实现是被大量用户长期跑过的），
// 顺序是：建目录 → 算 md5/sha1 → upload/pre 拿 task_id → update/hash 试秒传 →
// 分片 PUT 到 OSS（每片的 Authorization 由 upload/auth 现换）→ CompleteMultipartUpload →
// upload/finish 落账。
//
// 为什么不是「一次 PUT 整个文件」：夸克的 pre 只给分片上传的 upload_id 和 obj_key，
// 没有整体上传入口；而且国内家宽上传大文件动辄十几分钟，分片才能给进度、才能重试单片。
//
// 这里不做并发分片：夸克对同一 task 的并发 PUT 有风控，串行慢一点但不会把自己整成
// 「传了一半拿不到 ETag」。文件通常几 MB，串行够用。

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	quarkUploadUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	ossUserAgent  = "aliyun-sdk-js/6.6.1 Chrome 98.0.4758.80 on Windows 10 64-bit"
	defaultPart   = 4 << 20 // pre 没给 part_size 时的兜底：4MB，夸克的默认值
)

// uploadEnv 是夸克响应的信封，上传接口比转存多一个 metadata（分片参数）。
type uploadEnv struct {
	Status   int             `json:"status"`
	Code     int             `json:"code"`
	Message  string          `json:"message"`
	Data     json.RawMessage `json:"data"`
	Metadata json.RawMessage `json:"metadata"`
}

// uploadCall 发一次上传相关的 JSON 请求，返回 data 与 metadata 两段原文。
// 单独一份而不是复用 call：上传要同时读 data 和 metadata，而 call 只把 data 解出来。
func (q *quark) uploadCall(ctx context.Context, method, path string, body any) (json.RawMessage, json.RawMessage, error) {
	u := q.baseURL() + path
	if strings.Contains(u, "?") {
		u += "&pr=ucpro&fr=pc&uc_param_str="
	} else {
		u += "?pr=ucpro&fr=pc&uc_param_str="
	}
	var rd io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, nil, errf(CodeUnknown, "请求序列化失败：%v", err)
		}
		rd = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return nil, nil, errf(CodeUnknown, "构造请求失败：%v", err)
	}
	req.Header.Set("Cookie", q.cookie)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/plain, */*")
	req.Header.Set("Referer", "https://pan.quark.cn/")
	req.Header.Set("Origin", "https://pan.quark.cn")
	req.Header.Set("User-Agent", quarkUploadUA)

	resp, err := q.hc.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, nil, errf(CodeNetwork, "请求夸克超时")
		}
		return nil, nil, errf(CodeNetwork, "连不上夸克：%v", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))

	if resp.StatusCode == http.StatusUnauthorized {
		return nil, nil, errf(CodeCookieExpired, "Cookie 已失效，请重新登录夸克网页版后复制新的 Cookie")
	}
	if resp.StatusCode == http.StatusForbidden {
		// 与 quark.call 保持同一口径：403 在夸克里更常是业务拒绝（风控、参数、
		// 上传受限），不是登录态问题。一律翻成「Cookie 失效」会让人白换十次 Cookie。
		var e uploadEnv
		if json.Unmarshal(raw, &e) == nil && (e.Message != "" || e.Code != 0) {
			return nil, nil, mapQuarkErr(e.Status, e.Code, e.Message, resp.StatusCode)
		}
		return nil, nil, errf(CodeUnknown, "夸克拒绝了上传请求（HTTP 403）：%s", snippet(raw))
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		return nil, nil, errf(CodeRateLimited, "请求太频繁，被夸克限流了，等几分钟再试")
	}
	var env uploadEnv
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, nil, errf(CodeUnknown, "夸克返回了非 JSON 内容（HTTP %d）：%s", resp.StatusCode, snippet(raw))
	}
	if env.Status != 200 || env.Code != 0 {
		return nil, nil, mapQuarkErr(env.Status, env.Code, env.Message, resp.StatusCode)
	}
	return env.Data, env.Metadata, nil
}

// upPre 申请一次上传任务。返回的 task_id 串起后面的 hash/分片/finish。
type upPre struct {
	TaskID    string          `json:"task_id"`
	Finish    bool            `json:"finish"`
	UploadID  string          `json:"upload_id"`
	ObjKey    string          `json:"obj_key"`
	UploadURL string          `json:"upload_url"`
	FID       string          `json:"fid"`
	Bucket    string          `json:"bucket"`
	Callback  json.RawMessage `json:"callback"`
	AuthInfo  string          `json:"auth_info"`
}

func (q *quark) preUpload(ctx context.Context, name, mime string, size int64, toFID string) (upPre, int64, error) {
	now := time.Now().UnixMilli()
	body := map[string]any{
		"ccp_hash_update": true,
		"dir_name":        "",
		"file_name":       name,
		"format_type":     mime,
		"l_created_at":    now,
		"l_updated_at":    now,
		"pdir_fid":        toFID,
		"size":            size,
	}
	data, meta, err := q.uploadCall(ctx, http.MethodPost, "/1/clouddrive/file/upload/pre", body)
	if err != nil {
		return upPre{}, 0, err
	}
	var pre upPre
	if err := json.Unmarshal(data, &pre); err != nil {
		return upPre{}, 0, errf(CodeUnknown, "解析上传任务失败：%v", err)
	}
	if pre.TaskID == "" {
		return upPre{}, 0, errf(CodeUnknown, "夸克没给 upload task_id，无法继续")
	}
	var m struct {
		PartSize int64 `json:"part_size"`
	}
	_ = json.Unmarshal(meta, &m)
	if m.PartSize <= 0 {
		m.PartSize = defaultPart
	}
	return pre, m.PartSize, nil
}

// tryHash 试秒传：服务端已有同内容文件就直接返回 true，一个字节都不用传。
func (q *quark) tryHash(ctx context.Context, md5hex, sha1hex, taskID string) (bool, error) {
	data, _, err := q.uploadCall(ctx, http.MethodPost, "/1/clouddrive/file/update/hash", map[string]any{
		"md5": md5hex, "sha1": sha1hex, "task_id": taskID,
	})
	if err != nil {
		return false, err
	}
	var d struct {
		Finish bool `json:"finish"`
	}
	_ = json.Unmarshal(data, &d)
	return d.Finish, nil
}

// ossAuth 换一片的 Authorization。auth_meta 是夸克要看的「我要做什么」，
// 真正的 OSS 签名在夸克服务端算，所以这里只需按 alist 的既有格式拼字符串。
func (q *quark) ossAuth(ctx context.Context, taskID, authInfo, authMeta string) (string, error) {
	data, _, err := q.uploadCall(ctx, http.MethodPost, "/1/clouddrive/file/upload/auth", map[string]any{
		"auth_info": authInfo, "auth_meta": authMeta, "task_id": taskID,
	})
	if err != nil {
		return "", err
	}
	var d struct {
		AuthKey string `json:"auth_key"`
	}
	_ = json.Unmarshal(data, &d)
	if d.AuthKey == "" {
		return "", errf(CodeUnknown, "夸克没返回 OSS 签名")
	}
	return d.AuthKey, nil
}

// ossHost 从 upload_url 里取 OSS 域名。夸克给的是 https://oss-cn-xxx.aliyuncs.com，
// 但历史上也出现过不带协议的写法，所以两种都认。
func ossHost(uploadURL string) string {
	s := strings.TrimSpace(uploadURL)
	s = strings.TrimPrefix(s, "https://")
	s = strings.TrimPrefix(s, "http://")
	return s
}

// ossObjectURL 拼分片/合并请求的地址。ossBase 只在测试里非空，
// 生产走 bucket + pre 给的 OSS 域名，路径是 obj_key。
func (q *quark) ossObjectURL(pre upPre, query string) string {
	if q.ossBase != "" {
		return q.ossBase + "/" + pre.ObjKey + "?" + query
	}
	return fmt.Sprintf("https://%s.%s/%s?%s", pre.Bucket, ossHost(pre.UploadURL), pre.ObjKey, query)
}

func (q *quark) putPart(ctx context.Context, pre upPre, mime string, partNumber int, part []byte) (string, error) {
	date := time.Now().UTC().Format(http.TimeFormat)
	md5b64 := base64.StdEncoding.EncodeToString(md5Sum(part))
	// auth_meta 是 OSS V1 签名的「待签字符串」，行序不能改：
	// 方法 → Content-MD5 → Content-Type → Date → x-oss-* 头（字典序）→ 资源。
	// 这里 PUT 带了 Content-MD5 头，签名串第二行就必须是这个 base64，留空会 SignatureDoesNotMatch。
	meta := fmt.Sprintf("PUT\n%s\n%s\n%s\nx-oss-date:%s\nx-oss-user-agent:%s\n/%s/%s?partNumber=%d&uploadId=%s",
		md5b64, mime, date, date, ossUserAgent, pre.Bucket, pre.ObjKey, partNumber, pre.UploadID)
	authKey, err := q.ossAuth(ctx, pre.TaskID, pre.AuthInfo, meta)
	if err != nil {
		return "", err
	}

	u := q.ossObjectURL(pre, fmt.Sprintf("partNumber=%d&uploadId=%s", partNumber, url.QueryEscape(pre.UploadID)))
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, u, bytes.NewReader(part))
	if err != nil {
		return "", errf(CodeUnknown, "构造分片请求失败：%v", err)
	}
	req.Header.Set("Authorization", authKey)
	req.Header.Set("Content-Type", mime)
	req.Header.Set("Content-MD5", md5b64)
	req.Header.Set("Referer", "https://pan.quark.cn/")
	req.Header.Set("x-oss-date", date)
	req.Header.Set("x-oss-user-agent", ossUserAgent)

	hc := &http.Client{Timeout: 3 * time.Minute}
	resp, err := hc.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return "", errf(CodeNetwork, "上传第 %d 片超时", partNumber)
		}
		return "", errf(CodeNetwork, "上传第 %d 片失败：%v", partNumber, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		return "", errf(CodeUnknown, "上传第 %d 片被夸克拒绝：%s", partNumber, ossErrText(raw, resp.StatusCode))
	}
	etag := resp.Header.Get("ETag")
	if etag == "" {
		return "", errf(CodeUnknown, "第 %d 片没拿到 ETag，合并会失败", partNumber)
	}
	return etag, nil
}

// commitParts 用 CompleteMultipartUpload 把分片合成一个对象，回调地址也在这里交给 OSS。
func (q *quark) commitParts(ctx context.Context, pre upPre, etags []string) error {
	var xml strings.Builder
	xml.WriteString("<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<CompleteMultipartUpload>\n")
	for i, etag := range etags {
		fmt.Fprintf(&xml, "<Part>\n<PartNumber>%d</PartNumber>\n<ETag>%s</ETag>\n</Part>\n", i+1, etag)
	}
	xml.WriteString("</CompleteMultipartUpload>")
	body := xml.String()

	contentMD5 := base64.StdEncoding.EncodeToString(md5Sum([]byte(body)))
	cb := "{}"
	if len(pre.Callback) > 0 {
		cb = string(pre.Callback)
	}
	cbB64 := base64.StdEncoding.EncodeToString([]byte(cb))

	date := time.Now().UTC().Format(http.TimeFormat)
	meta := fmt.Sprintf("POST\n%s\napplication/xml\n%s\nx-oss-callback:%s\nx-oss-date:%s\nx-oss-user-agent:%s\n/%s/%s?uploadId=%s",
		contentMD5, date, cbB64, date, ossUserAgent, pre.Bucket, pre.ObjKey, pre.UploadID)
	authKey, err := q.ossAuth(ctx, pre.TaskID, pre.AuthInfo, meta)
	if err != nil {
		return err
	}

	u := q.ossObjectURL(pre, "uploadId="+url.QueryEscape(pre.UploadID))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, strings.NewReader(body))
	if err != nil {
		return errf(CodeUnknown, "构造合并请求失败：%v", err)
	}
	req.Header.Set("Authorization", authKey)
	req.Header.Set("Content-Type", "application/xml")
	req.Header.Set("Content-MD5", contentMD5)
	req.Header.Set("x-oss-callback", cbB64)
	req.Header.Set("Referer", "https://pan.quark.cn/")
	req.Header.Set("x-oss-date", date)
	req.Header.Set("x-oss-user-agent", ossUserAgent)

	hc := &http.Client{Timeout: 3 * time.Minute}
	resp, err := hc.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return errf(CodeNetwork, "合并分片超时")
		}
		return errf(CodeNetwork, "合并分片失败：%v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		return errf(CodeUnknown, "合并分片被夸克拒绝：%s", ossErrText(raw, resp.StatusCode))
	}
	return nil
}

// ossErrText 把 OSS 的 XML 错误压成一句人话：<Code> 加 <Message> 的首句。
// 整段 XML 塞进任务行有三行高、还全是标签，用户从里面捞不出有效信息。
func ossErrText(raw []byte, status int) string {
	s := string(raw)
	if code := betweenTag(s, "Code"); code != "" {
		msg := betweenTag(s, "Message")
		for _, cut := range []string{". Check", "。", ". Please"} {
			if i := strings.Index(msg, cut); i > 0 {
				msg = msg[:i]
				break
			}
		}
		r := []rune(msg)
		if len(r) > 80 {
			msg = string(r[:80]) + "…"
		}
		if msg != "" {
			return code + "（" + msg + "）"
		}
		return code
	}
	return fmt.Sprintf("HTTP %d：%s", status, snippet(raw))
}

func betweenTag(s, tag string) string {
	a, b := "<"+tag+">", "</"+tag+">"
	i := strings.Index(s, a)
	if i < 0 {
		return ""
	}
	i += len(a)
	j := strings.Index(s[i:], b)
	if j < 0 {
		return ""
	}
	return strings.TrimSpace(s[i : i+j])
}

// finishUpload 让夸克把这任务落账。少了这步，OSS 上有对象但网盘目录里看不到，
// 是最容易「以为成功」的一步。
func (q *quark) finishUpload(ctx context.Context, pre upPre) error {
	_, _, err := q.uploadCall(ctx, http.MethodPost, "/1/clouddrive/file/upload/finish", map[string]any{
		"task_id": pre.TaskID, "obj_key": pre.ObjKey,
	})
	return err
}

// Upload 主流程。任何一步失败都返回带 Code 的 *Error，并把已经完成到哪一步写进错误文案，
// 否则用户只看到「上传失败」，不知道是没传、传了一半、还是传完了没落账。
func (q *quark) Upload(ctx context.Context, req UploadRequest) (UploadResult, error) {
	if req.Src == nil || req.Size <= 0 {
		return UploadResult{}, errf(CodeUnknown, "文件是空的，没什么可上传的")
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return UploadResult{}, errf(CodeUnknown, "文件名不能为空")
	}
	mime := strings.TrimSpace(req.Mime)
	if mime == "" {
		mime = "application/octet-stream"
	}

	toFID := "0"
	if dir := strings.TrimSpace(req.ToDir); dir != "" {
		fid, err := q.ensureDir(ctx, dir)
		if err != nil {
			return UploadResult{}, err
		}
		toFID = fid
	}

	md5hex, sha1hex, err := digestSeeker(req.Src)
	if err != nil {
		return UploadResult{}, errf(CodeUnknown, "算文件指纹失败：%v", err)
	}
	progress(req, 5)

	pre, partSize, err := q.preUpload(ctx, name, mime, req.Size, toFID)
	if err != nil {
		return UploadResult{}, err
	}
	progress(req, 12)

	if pre.Finish {
		if err := q.finishUpload(ctx, pre); err != nil {
			return UploadResult{}, errf(CodeUnknown, "秒传已完成但落账失败：%s", err.Error())
		}
		return UploadResult{FID: pre.FID, Name: name, Size: req.Size, Dir: strings.TrimSpace(req.ToDir), Quick: true}, nil
	}
	// 秒传只是省流量，失败不是故障：hash 接口偶发 5xx 时继续老老实实分片传，
	// 比因为一个优化手段挂掉整单更合理。
	quick, _ := q.tryHash(ctx, md5hex, sha1hex, pre.TaskID)
	if quick {
		if err := q.finishUpload(ctx, pre); err != nil {
			return UploadResult{}, err
		}
		progress(req, 100)
		return UploadResult{FID: pre.FID, Name: name, Size: req.Size, Dir: strings.TrimSpace(req.ToDir), Quick: true}, nil
	}
	progress(req, 15)

	count := int((req.Size + partSize - 1) / partSize)
	etags := make([]string, 0, count)
	left := req.Size
	partNumber := 1
	for left > 0 {
		if err := ctx.Err(); err != nil {
			return UploadResult{}, errf(CodeNetwork, "上传被取消")
		}
		n := partSize
		if left < partSize {
			n = left
		}
		buf := make([]byte, n)
		if _, err := io.ReadFull(req.Src, buf); err != nil {
			return UploadResult{}, errf(CodeUnknown, "读本地文件失败（第 %d 片）：%v", partNumber, err)
		}
		etag, err := q.putPart(ctx, pre, mime, partNumber, buf)
		if err != nil {
			return UploadResult{}, err
		}
		etags = append(etags, etag)
		left -= n
		// 15-90 之间按字节推进度，别用片数：最后一片往往更小，按片数跳会显得进度作假
		progress(req, 15+int(75*(req.Size-left)/req.Size))
		partNumber++
	}

	if err := q.commitParts(ctx, pre, etags); err != nil {
		return UploadResult{}, err
	}
	progress(req, 95)
	if err := q.finishUpload(ctx, pre); err != nil {
		return UploadResult{}, errf(CodeUnknown, "分片已合并但落账失败：%s（去网盘里找找，可能已经有了）", err.Error())
	}
	progress(req, 100)
	return UploadResult{FID: pre.FID, Name: name, Size: req.Size, Dir: strings.TrimSpace(req.ToDir)}, nil
}

func progress(req UploadRequest, p int) {
	if req.Progress == nil {
		return
	}
	if p < 0 {
		p = 0
	}
	if p > 100 {
		p = 100
	}
	req.Progress(p)
}

func md5Sum(b []byte) []byte {
	sum := md5.Sum(b)
	return sum[:]
}

// digestSeeker 一次读完算 md5 与 sha1，然后把读指针拨回开头。
// 这个文件通常是刚导出的 EPUB/TXT，几十 MB，读一遍比到处 Seek 换小片段更省事。
func digestSeeker(src io.ReadSeeker) (string, string, error) {
	m := md5.New()
	s := sha1.New()
	if _, err := io.Copy(io.MultiWriter(m, s), src); err != nil {
		return "", "", err
	}
	if _, err := src.Seek(0, io.SeekStart); err != nil {
		return "", "", err
	}
	return hex.EncodeToString(m.Sum(nil)), hex.EncodeToString(s.Sum(nil)), nil
}

// codeOfDrive 取 *Error 的 Code；不是 *Error 就归到 UNKNOWN。
// 保留给调用方判断「这个失败能不能重试」用。
func codeOfDrive(err error) string {
	var de *Error
	if errors.As(err, &de) {
		return de.Code
	}
	return CodeUnknown
}
