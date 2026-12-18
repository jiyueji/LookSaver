package api

// 封面代理：源站图片基本都有 Referer 防盗链，直连浏览器只会拿到 403。
// 这里用「目标站自己的地址」当 Referer 取图，带一点内存缓存，避免每张卡都打一次源站。
//
// 安全边界：只允许 http/https，明确拒绝内网/回环地址（SSRF），并限制体积。

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/jiyueji/LookSaver/internal/auth"
)

const (
	imgMaxBytes = 3 << 20
	imgTTL      = 6 * time.Hour
	// 双上限：条数 + 总字节。只按条数限的话，400 条 × 3MB 的理论上限是 1.2GB，
	// 一个登录用户轮流请求大图就能把常驻内存打上去；正常封面几十 KB，
	// 64MB 足够热门封面全住下，也给了恶意请求一个硬顶。
	imgCacheKeys     = 400
	imgCacheMaxBytes = 64 << 20
)

// 只放行真正的位图。以前是「image/ 前缀都过」，于是 image/svg+xml 也能从本站发出去：
// SVG 里可以带 <script>，等于同源下执行任意 JS、读得到 localStorage 里的 token。
var imgOKTypes = map[string]bool{
	"image/png":                true,
	"image/jpeg":               true,
	"image/jpg":                true,
	"image/gif":                true,
	"image/webp":               true,
	"image/bmp":                true,
	"image/avif":               true,
	"image/x-icon":             true,
	"image/vnd.microsoft.icon": true,
}

type imgEntry struct {
	data    []byte
	ctype   string
	expires time.Time
}

var imgCache = struct {
	sync.Mutex
	items map[string]*imgEntry
	bytes int64
}{items: make(map[string]*imgEntry)}

// evictLocked 给新图腾地方：先丢过期的；条数或总字节还超就再丢四分之一。
// 需要已持有 imgCache.Lock。map 遍历序是随机的，等价于随机淘汰——
// 对 TTL 缓存足够，也不必为「最老」多维护一份时间堆。
func evictLocked(needBytes int64, now time.Time) {
	for k, e := range imgCache.items {
		if now.After(e.expires) {
			imgCache.bytes -= int64(len(e.data))
			delete(imgCache.items, k)
		}
	}
	for imgCache.bytes+needBytes > imgCacheMaxBytes || len(imgCache.items) >= imgCacheKeys {
		if len(imgCache.items) == 0 {
			break
		}
		drop := len(imgCache.items) / 4
		if drop == 0 {
			drop = 1
		}
		for k, e := range imgCache.items {
			if drop <= 0 {
				break
			}
			imgCache.bytes -= int64(len(e.data))
			delete(imgCache.items, k)
			drop--
		}
	}
}

// imgAuthorized 认两种凭证：Authorization 头、?k= 的看图专用凭证。
// 旧版 ?t=<access token> 已下线：完整 API 令牌进 URL 会留在浏览器历史和反代日志里。
func (s *Server) imgAuthorized(r *http.Request) bool {
	raw := r.Header.Get("Authorization")
	if strings.HasPrefix(raw, "Bearer ") {
		if _, err := auth.ParseAccessToken(s.cfg.Secret, strings.TrimSpace(strings.TrimPrefix(raw, "Bearer "))); err == nil {
			return true
		}
	}
	q := r.URL.Query()
	if k := strings.TrimSpace(q.Get("k")); k != "" && auth.VerifyImgKey(s.cfg.Secret, k) {
		return true
	}
	return false
}

func (s *Server) handleImageProxy(w http.ResponseWriter, r *http.Request) {
	// 这个端口本来就只给已登录的人用，但代理功能一旦能被匿名调用，就是一个
	// 免费的公网图片代理（谁来都能借它刷别的站）。<img> 带不了 Bearer 头，
	// 所以额外接受短期、只用于看图的 ?k= imgKey。
	if !s.imgAuthorized(r) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	raw := strings.TrimSpace(r.URL.Query().Get("u"))
	if raw == "" {
		http.Error(w, "missing u", http.StatusBadRequest)
		return
	}
	target, err := url.Parse(raw)
	if err != nil || (target.Scheme != "http" && target.Scheme != "https") || target.Host == "" {
		http.Error(w, "bad url", http.StatusBadRequest)
		return
	}
	if isPrivateHost(target.Hostname()) {
		http.Error(w, "forbidden host", http.StatusForbidden)
		return
	}

	key := hex.EncodeToString(sumSHA1(raw))
	imgCache.Lock()
	if e, ok := imgCache.items[key]; ok && time.Now().Before(e.expires) {
		imgCache.Unlock()
		w.Header().Set("Content-Type", e.ctype)
		// private：URL 里带着用户凭证，不能被共享缓存留下
		w.Header().Set("Cache-Control", "private, max-age=86400")
		_, _ = w.Write(e.data)
		return
	}
	imgCache.Unlock()

	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()

	// 豆瓣的图床节点策略不一致：img9 这类节点会对非浏览器客户端返回 200 + 一段
	// 反爬脚本（Content-Type 还是 text/html），img1/2/3 则正常出图。这里按候选
	// 依次试，拿到真正的位图为止。
	var data []byte
	var ctype string
	lastErr := "fetch failed"
	for _, t := range imageCandidates(target) {
		d, ct, err := s.fetchImage(ctx, t)
		if err != nil {
			lastErr = err.Error()
			continue
		}
		data, ctype = d, ct
		break
	}
	if data == nil {
		http.Error(w, lastErr, http.StatusBadGateway)
		return
	}

	imgCache.Lock()
	now := time.Now()
	// 同 key 重写时先把旧体积扣掉，账才平
	if old, ok := imgCache.items[key]; ok {
		imgCache.bytes -= int64(len(old.data))
		delete(imgCache.items, key)
	}
	evictLocked(int64(len(data)), now)
	imgCache.items[key] = &imgEntry{data: data, ctype: ctype, expires: now.Add(imgTTL)}
	imgCache.bytes += int64(len(data))
	imgCache.Unlock()

	w.Header().Set("Content-Type", ctype)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Disposition", `inline; filename="cover"`)
	w.Header().Set("Cache-Control", "private, max-age=86400")
	_, _ = w.Write(data)
}

func sumSHA1(s string) []byte {
	h := sha1.Sum([]byte(s))
	return h[:]
}

// fetchImage 取一张图并校验：状态 200、体积非空、Content-Type 必须是位图。
func (s *Server) fetchImage(ctx context.Context, target *url.URL) ([]byte, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36")
	// 豆瓣图床只认自家站点 Referer：拿 img3.doubanio.com 当 Referer 会被 418，
	// 必须冒充从电影站点的页面里点进来的。
	referer := target.Scheme + "://" + target.Host + "/"
	if strings.HasSuffix(strings.ToLower(target.Hostname()), "doubanio.com") {
		referer = "https://movie.douban.com/"
	}
	req.Header.Set("Referer", referer)
	req.Header.Set("Accept", "image/avif,image/webp,image/*,*/*;q=0.8")

	resp, err := s.imgClient.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("upstream %s", resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, imgMaxBytes))
	if err != nil || len(data) == 0 {
		return nil, "", fmt.Errorf("empty image")
	}
	ctype := strings.ToLower(strings.TrimSpace(strings.Split(resp.Header.Get("Content-Type"), ";")[0]))
	if !imgOKTypes[ctype] {
		// 某些站会返回 text/html 的防盗链页，或者干脆回一个 SVG（可带脚本），都不当图片发出去
		return nil, "", fmt.Errorf("not an image")
	}
	return data, ctype, nil
}

// imageCandidates 给豆瓣图床换几个节点再试：img9 常常只回反爬脚本，img1/2/3 正常。
func imageCandidates(target *url.URL) []*url.URL {
	host := strings.ToLower(target.Hostname())
	if !strings.HasSuffix(host, ".doubanio.com") || !strings.HasPrefix(host, "img") {
		return []*url.URL{target}
	}
	out := make([]*url.URL, 0, 4)
	for _, h := range []string{"img1.doubanio.com", "img2.doubanio.com", "img3.doubanio.com"} {
		if h == host {
			continue
		}
		c := *target
		c.Host = strings.Replace(target.Host, target.Hostname(), h, 1)
		out = append(out, &c)
	}
	return append(out, target)
}

func isPrivateHost(host string) bool {
	if host == "" || host == "localhost" {
		return true
	}
	ips, err := net.LookupIP(host)
	if err != nil {
		return false // 解析不了就交给下游报错，不在这里拦
	}
	for _, ip := range ips {
		if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() {
			return true
		}
	}
	return false
}
