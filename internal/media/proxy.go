package media

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// 播放代理。
//
// 为什么一定要代理，而不是把源站地址直接丢给 <video>：
//  1. 采集站普遍校验 Referer，浏览器直连会 403；
//  2. m3u8 里全是相对路径，和一份被改写的 playlist 配合才播得动；
//  3. 源站地址不该暴露给前端，也不该让播放链接永久有效。
//
// 所以：playlist 在服务端重写，每条 ts / key / init 分段都换成带签名的
// /api/v1/play/seg 地址，签名里绑定上游 URL、Referer 和过期时间。

// PlayPayload 生成 manifest 的签名载荷。
func PlayPayload(itemID string, edition, ep int) string {
	return fmt.Sprintf("manifest|%s|%d|%d", itemID, edition, ep)
}

func audioPayload(itemID string, edition, ep int) string {
	return fmt.Sprintf("audio|%s|%d|%d", itemID, edition, ep)
}

func segPayload(upstream, referer string) string {
	return "seg|" + upstream + "|" + referer
}

// Episode 取出某一集。ep 用 1 起的序号，越界直接夹到范围内，
// 免得前端传错一个参数就整条播放链路报错。
func (it Item) episode(edition, ep int) (Edition, Episode, error) {
	if edition < 0 || edition >= len(it.Editions) {
		return Edition{}, Episode{}, errors.New("没有这条线路")
	}
	ed := it.Editions[edition]
	if len(ed.Episodes) == 0 {
		return ed, Episode{}, errors.New("这条线路没有可播的剧集")
	}
	if ep < 1 {
		ep = 1
	}
	if ep > len(ed.Episodes) {
		ep = len(ed.Episodes)
	}
	return ed, ed.Episodes[ep-1], nil
}

// PlayInfo 告诉前端怎么播：HLS 走 hls.js，mp4 直接给 <video>。
type PlayInfo struct {
	Mode     string `json:"mode"` // hls | file | audio
	URL      string `json:"url"`
	Title    string `json:"title"`
	Poster   string `json:"poster,omitempty"`
	Quality  string `json:"quality,omitempty"`
	Provider string `json:"provider,omitempty"`
	Episodes int    `json:"episodes"`
	Index    int    `json:"index"`
}

// Info 生成播放信息。这里会先探一次上游响应头判断是 HLS 还是直链文件，
// 探测失败也不致命：默认按 HLS 处理，前端 hls.js 会自己报错重试。
func (e *Engine) Info(ctx context.Context, itemID string, edition, ep int, base string) (PlayInfo, error) {
	it, err := e.Get(itemID)
	if err != nil {
		return PlayInfo{}, err
	}
	ed, one, err := it.episode(edition, ep)
	if err != nil {
		return PlayInfo{}, err
	}

	info := PlayInfo{
		Title:    one.Title,
		Poster:   it.Poster,
		Quality:  ed.Quality,
		Provider: ed.Provider,
		Episodes: len(ed.Episodes),
		Index:    one.Idx,
	}
	if info.Title == "" {
		info.Title = it.Title
	}

	// 音乐源是占位地址，交给 /play/audio 现解析
	if strings.HasPrefix(one.URL, "music:") {
		sig, exp := e.SignPath(audioPayload(itemID, edition, ep), 2*time.Hour)
		info.Mode = "audio"
		info.URL = fmt.Sprintf("%s/api/v1/play/audio?item=%s&e=%d&ep=%d&exp=%d&sig=%s",
			base, url.QueryEscape(itemID), edition, ep, exp, sig)
		return info, nil
	}

	sig, exp := e.SignPath(PlayPayload(itemID, edition, ep), 2*time.Hour)
	murl := fmt.Sprintf("%s/api/v1/play/manifest?item=%s&e=%d&ep=%d&exp=%d&sig=%s",
		base, url.QueryEscape(itemID), edition, ep, exp, sig)

	mode := "hls"
	if ct, err := e.probeContentType(ctx, ed.Provider, one.URL); err == nil {
		if !strings.Contains(ct, "mpegurl") && (strings.HasPrefix(ct, "video/") || strings.HasPrefix(ct, "audio/")) {
			mode = "file"
		}
	}
	info.Mode = mode
	info.URL = murl
	return info, nil
}

func (e *Engine) probeContentType(ctx context.Context, providerName, upstream string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, upstream, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Range", "bytes=0-1")
	e.applySourceHeaders(req, providerName)
	resp, err := e.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	return resp.Header.Get("Content-Type"), nil
}

// applySourceHeaders 把源配置里的 Referer / UA 带上。
// 采集站十有八九靠这个挡盗链，缺了就是 403。
func (e *Engine) applySourceHeaders(req *http.Request, providerName string) {
	referer := ""
	if cfg, ok := e.sourceByName(providerName); ok {
		referer = cfg.Referer
		if referer == "" {
			referer = strings.TrimRight(cfg.Base, "/") + "/"
		}
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/124.0 Safari/537.36")
	if referer != "" {
		req.Header.Set("Referer", referer)
	}
	req.Header.Set("Accept", "*/*")
}

// Manifest 拉取上游 playlist 并重写成本服务可播放的版本。
// 不是 playlist 的话回 302，让浏览器直接走分段代理拉文件。
func (e *Engine) Manifest(ctx context.Context, w http.ResponseWriter, r *http.Request, itemID string, edition, ep int) {
	it, err := e.Get(itemID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	ed, one, err := it.episode(edition, ep)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if strings.HasPrefix(one.URL, "music:") {
		http.Error(w, "这是音频，请用 /play/audio", http.StatusBadRequest)
		return
	}
	e.ManifestURL(ctx, w, r, one.URL, ed.Provider)
}

// ManifestURL 和 Manifest 一样，但直接吃一个上游地址 —— 三期影库的条目
// 把播放地址存进了库，不能再依赖「1 小时的作品缓存」，重启后也要能播。
func (e *Engine) ManifestURL(ctx context.Context, w http.ResponseWriter, r *http.Request, upstream, provider string) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, upstream, nil)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	e.applySourceHeaders(req, provider)
	resp, err := e.client.Do(req)
	if err != nil {
		http.Error(w, "源站连接失败："+err.Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		http.Error(w, fmt.Sprintf("源站返回 %d", resp.StatusCode), http.StatusBadGateway)
		return
	}

	head := make([]byte, 7)
	n, _ := io.ReadFull(resp.Body, head)
	body := io.MultiReader(strings.NewReader(string(head[:n])), resp.Body)
	if string(head[:n]) != "#EXTM3U" {
		// 不是 playlist：直接把当前响应转给浏览器（支持 Range）
		proxyResponse(w, resp, body)
		return
	}

	raw, err := io.ReadAll(io.LimitReader(body, 8<<20))
	if err != nil {
		http.Error(w, "读取 playlist 失败", http.StatusBadGateway)
		return
	}
	// 多码率清单（#EXT-X-STREAM-INF）在这里就挑一条钻下去。
	// 交给 hls.js 自己挑的话，它会去请求「点播列表」，而那一层拿到的还是
	// 没重写过的相对地址，结果就是能播两秒然后整片黑。
	text := string(raw)
	playlistURL := upstream
	if next, ok := pickVariant(text, mustURL(upstream)); ok {
		body2, base2, err := e.mediaPlaylist(ctx, next, provider)
		if err != nil {
			http.Error(w, "取码率清单失败："+err.Error(), http.StatusBadGateway)
			return
		}
		text, playlistURL = body2, base2
	}
	// 摘广告分段：采集站常把 15 秒的贴片混进 m3u8，用户在播放器里只看到
	// 「怎么突然放了段别的」。这里直接摘掉，时间轴自然连续。
	text, ads := stripAdSegments(text)
	out := e.rewritePlaylist(text, playlistURL, provider)
	w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
	w.Header().Set("Cache-Control", "no-store")
	if ads > 0 {
		// 给前端 / 排查留个痕：这次播放摘掉了几条广告，不影响播放
		w.Header().Set("X-LookSaver-Ads-Filtered", strconv.Itoa(ads))
	}
	_, _ = io.WriteString(w, out)
}

// ProbeMode 判断上游是 HLS 还是直链文件。探测失败按 HLS 处理：
// hls.js 自己会报错重试，比直接判成 file 交给 <video> 一片黑要好。
func (e *Engine) ProbeMode(ctx context.Context, provider, upstream string) string {
	if strings.HasPrefix(upstream, "music:") {
		return "audio"
	}
	ct, err := e.probeContentType(ctx, provider, upstream)
	if err != nil {
		return "hls"
	}
	if !strings.Contains(ct, "mpegurl") && (strings.HasPrefix(ct, "video/") || strings.HasPrefix(ct, "audio/")) {
		return "file"
	}
	return "hls"
}

// mustURL 只在解析自家配置里已经拿到过的地址时用，解析失败时给个空 URL，
// 让 ResolveReference 退化成「相对原样返回」而不是 panic。
func mustURL(s string) *url.URL {
	u, err := url.Parse(s)
	if err != nil {
		return &url.URL{}
	}
	return u
}

// rewritePlaylist 把 playlist 里的每一个资源地址换成带签名的代理地址。
// 相对路径按 playlist 自己的 URL 解析——这是最容易漏的一条，漏了就会
// 出现“前 3 秒能播，之后黑屏”。
func (e *Engine) rewritePlaylist(src, playlistURL, providerName string) string {
	base, err := url.Parse(playlistURL)
	if err != nil {
		return src
	}
	referer := ""
	if cfg, ok := e.sourceByName(providerName); ok {
		referer = cfg.Referer
		if referer == "" {
			referer = strings.TrimRight(cfg.Base, "/") + "/"
		}
	}

	abs := func(ref string) string {
		u, err := url.Parse(strings.TrimSpace(ref))
		if err != nil {
			return ref
		}
		return base.ResolveReference(u).String()
	}
	wrap := func(ref string) string {
		full := abs(ref)
		sig, exp := e.SignPath(segPayload(full, referer), 2*time.Hour)
		// rf 必须一起带上：验签时要用同一个 Referer 重算签名，
		// 少了这个参数，所有分段都会 403。
		return fmt.Sprintf("/api/v1/play/seg?u=%s&rf=%s&exp=%d&sig=%s", B64(full), B64(referer), exp, sig)
	}

	lines := strings.Split(src, "\n")
	for i, line := range lines {
		t := strings.TrimSpace(line)
		if t == "" {
			continue
		}
		if strings.HasPrefix(t, "#") {
			// #EXT-X-KEY:METHOD=AES-128,URI="key.key"
			// #EXT-X-MAP:URI="init.mp4"
			// #EXT-X-MEDIA:...,URI="audio.m3u8"
			lines[i] = rewriteURIAttrs(line, wrap)
			continue
		}
		lines[i] = wrap(t)
	}
	return strings.Join(lines, "\n")
}

// rewriteURIAttrs 处理标签里的 URI="..."，其余内容原样保留。
func rewriteURIAttrs(line string, wrap func(string) string) string {
	const key = `URI="`
	var b strings.Builder
	for {
		i := strings.Index(line, key)
		if i < 0 {
			b.WriteString(line)
			break
		}
		b.WriteString(line[:i+len(key)])
		rest := line[i+len(key):]
		j := strings.Index(rest, `"`)
		if j < 0 {
			b.WriteString(rest)
			break
		}
		b.WriteString(wrap(rest[:j]))
		b.WriteString(`"`)
		line = rest[j+1:]
	}
	return b.String()
}

// Seg 是分段 / 直链文件的代理。签名里带了上游地址和 Referer。
func (e *Engine) Seg(ctx context.Context, w http.ResponseWriter, r *http.Request, upstream, referer string) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, upstream, nil)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/124.0 Safari/537.36")
	req.Header.Set("Accept", "*/*")
	if referer != "" {
		req.Header.Set("Referer", referer)
	}
	if rg := r.Header.Get("Range"); rg != "" {
		req.Header.Set("Range", rg)
	}
	resp, err := e.client.Do(req)
	if err != nil {
		http.Error(w, "源站连接失败", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	proxyResponse(w, resp, resp.Body)
}

// Audio 处理音乐：先把 songID 换成实时直链，再走同一套流式代理。
// 直链有时效，所以这一步必须发生在播放请求里，不能提前缓存。
func (e *Engine) Audio(ctx context.Context, w http.ResponseWriter, r *http.Request, itemID string, edition, ep int) {
	it, err := e.Get(itemID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	ed, one, err := it.episode(edition, ep)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if !strings.HasPrefix(one.URL, "music:") {
		e.Seg(ctx, w, r, one.URL, "")
		return
	}
	songID := strings.TrimPrefix(one.URL, "music:")
	upstream, err := e.ResolveAudio(ctx, ed.Provider, songID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, upstream, nil)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0 Safari/537.36")
	// 音乐源的登录态要跟着直链走：网易的 outer/url 对会员曲是靠 Cookie 判权限的，
	// 少了它只能拿到免费曲。
	if cfg, ok := e.sourceByName(ed.Provider); ok {
		if ck := strings.TrimSpace(cfg.Cookie); ck != "" {
			req.Header.Set("Cookie", ck)
		}
		if strings.Contains(strings.ToLower(cfg.Base), "music.163.com") {
			req.Header.Set("Referer", "https://music.163.com/")
		}
	}
	if rg := r.Header.Get("Range"); rg != "" {
		req.Header.Set("Range", rg)
	}
	resp, err := e.client.Do(req)
	if err != nil {
		http.Error(w, "音频源连接失败", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	// 官网直链对会员曲、下架曲会 302 到 404 页面：HTTP 200，但回来的是 text/plain 或 HTML，
// <audio> 只会静默不响。只有真正的音视频才放行，其它明说一句。
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	playable := strings.HasPrefix(ct, "audio/") || strings.HasPrefix(ct, "video/") ||
		strings.Contains(ct, "octet-stream")
	if resp.StatusCode >= 400 || !playable {
		http.Error(w, "这首歌没有可播的直链（会员曲、已下架或接口限流）", http.StatusBadGateway)
		return
	}
	proxyResponse(w, resp, resp.Body)
}

// proxyResponse 透传状态码与关键头，支持 206。
func proxyResponse(w http.ResponseWriter, resp *http.Response, body io.Reader) {
	for _, h := range []string{"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges", "Last-Modified", "ETag"} {
		if v := resp.Header.Get(h); v != "" {
			w.Header().Set(h, v)
		}
	}
	if w.Header().Get("Accept-Ranges") == "" {
		w.Header().Set("Accept-Ranges", "bytes")
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, body)
}
