package api

import (
	"compress/gzip"
	"context"
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type ctxKey string

const reqIDKey ctxKey = "reqid"

func RequestIDFrom(ctx context.Context) string {
	if v, ok := ctx.Value(reqIDKey).(string); ok {
		return v
	}
	return ""
}

func withRequestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.Header.Get("X-Request-ID")
		if id == "" {
			buf := make([]byte, 8)
			_, _ = rand.Read(buf)
			id = hex.EncodeToString(buf)
		}
		w.Header().Set("X-Request-ID", id)
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), reqIDKey, id)))
	})
}

// quietPath 判断这条请求值不值得进日志。只过滤「高频且没信息量」的：
// 健康检查、前端静态资源、打包产物。API 一律记。
func quietPath(p string) bool {
	if p == "/healthz" || p == "/" || p == "/index.html" || p == "/favicon.ico" {
		return true
	}
	if strings.HasPrefix(p, "/assets/") {
		return true
	}
	for _, ext := range []string{".js", ".css", ".png", ".jpg", ".svg", ".ico", ".woff", ".woff2", ".map"} {
		if strings.HasSuffix(p, ext) {
			return true
		}
	}
	return false
}

type statusRecorder struct {	http.ResponseWriter
	status int
}

func (s *statusRecorder) WriteHeader(code int) {
	s.status = code
	s.ResponseWriter.WriteHeader(code)
}

// Flush 让 SSE 在包了一层 recorder 之后仍然可以刷新。
func (s *statusRecorder) Flush() {
	if f, ok := s.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func withLogging(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		// 健康检查和前端静态资源不记：健康检查每分钟一次，静态资源一次加载几十个，
		// 记下来只会把 server.log 淹掉。真出问题时反而找不到有用的行。
		// 失败的静态请求（404/500）仍然记。
		if rec.status < 400 && quietPath(r.URL.Path) {
			return
		}
		slog.Info("http",
			"method", r.Method,
			"path", r.URL.Path,
			"status", rec.status,
			"ms", time.Since(start).Milliseconds(),
			"req", RequestIDFrom(r.Context()),
		)
	})
}

func withRecover(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if v := recover(); v != nil {
				slog.Error("panic", "value", v, "path", r.URL.Path, "req", RequestIDFrom(r.Context()))
				writeErr(w, r, http.StatusInternalServerError, "INTERNAL", "服务内部错误")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// withSecurityHeaders 给所有响应补上安全头。
//
// CSP 里几个必须的放行，都是实测过的：
//   - style 'unsafe-inline'：Vue 的 :style 绑定和部分第三方样式会写行内样式，
//     去掉它会整站错位；真正的脚本注入面由 script-src 'self' 挡住。
//   - worker-src blob:：hls.js 默认开 enableWorker，worker 是从 blob 起的。
//   - media-src blob:：hls.js 的分片拼接同样走 blob。
//   - img-src data:：占位图和部分源的 base64 封面。
//
// frame-ancestors 'none' 同时配 X-Frame-Options，防点击劫持（本站在 iframe 里
// 没有任何合法用途，反而会被拿来诱导点"删除频道"）。
func withSecurityHeaders(next http.Handler) http.Handler {
	const csp = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; " +
		"img-src 'self' data: blob:; media-src 'self' blob:; connect-src 'self'; " +
		"font-src 'self' data:; worker-src 'self' blob:; frame-ancestors 'none'; " +
		"base-uri 'self'; form-action 'self'"
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		h.Set("Content-Security-Policy", csp)
		next.ServeHTTP(w, r)
	})
}

// 这些路径压缩没有意义甚至会出问题：
//   - SSE 必须逐条 flush，压缩缓冲会把"边搜边出"变成"最后一次性吐"；
//   - 播放分片是二进制视频，本来就是压缩过的；
//   - 封面已经是 jpg/png/webp；
//   - 导出文件下载走的是流式，压缩只会让进度条失真。
func skipCompress(path string) bool {
	switch {
	case strings.HasPrefix(path, "/api/v1/play/"):
		return true
	case strings.HasPrefix(path, "/api/v1/img"):
		return true
	case strings.HasPrefix(path, "/api/v1/exports/"):
		return true
	case path == "/healthz":
		return true
	}
	return false
}

func compressibleType(ct string) bool {
	ct = strings.ToLower(ct)
	// SSE 是 text/*，但绝不能压缩：中间加一层缓冲，"边搜边出"就变成"跑完才出"
	if strings.Contains(ct, "text/event-stream") {
		return false
	}
	switch {
	case strings.HasPrefix(ct, "text/"):
		return true
	case strings.Contains(ct, "json"):
		return true
	case strings.Contains(ct, "javascript"):
		return true
	case strings.Contains(ct, "xml"):
		return true
	case strings.Contains(ct, "svg"):
		return true
	}
	return false
}

type gzipResponseWriter struct {
	http.ResponseWriter
	gz          *gzip.Writer
	enabled     bool
	wroteHeader bool
}

func (g *gzipResponseWriter) decide() {
	if g.Header().Get("Content-Encoding") != "" {
		return
	}
	ct := g.Header().Get("Content-Type")
	if !compressibleType(ct) {
		return
	}
	// 已知体积很小就不折腾了，省一层 CPU 和一次编码抖动
	if cl := g.Header().Get("Content-Length"); cl != "" {
		if n, err := strconv.Atoi(cl); err == nil && n < 1024 {
			return
		}
	}
	g.enabled = true
}

func (g *gzipResponseWriter) WriteHeader(code int) {
	if g.wroteHeader {
		return
	}
	g.wroteHeader = true
	g.decide()
	// 1xx/204/304 不能带响应体，也不该改编码
	if g.enabled && code != http.StatusNoContent && code != http.StatusNotModified && code >= 200 {
		g.Header().Del("Content-Length")
		g.Header().Set("Content-Encoding", "gzip")
		g.Header().Add("Vary", "Accept-Encoding")
		g.gz = gzip.NewWriter(g.ResponseWriter)
	} else {
		g.enabled = false
	}
	g.ResponseWriter.WriteHeader(code)
}

func (g *gzipResponseWriter) Write(p []byte) (int, error) {
	if !g.wroteHeader {
		g.WriteHeader(http.StatusOK)
	}
	if g.enabled && g.gz != nil {
		return g.gz.Write(p)
	}
	return g.ResponseWriter.Write(p)
}

func (g *gzipResponseWriter) Flush() {
	if g.enabled && g.gz != nil {
		_ = g.gz.Flush()
	}
	if f, ok := g.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (g *gzipResponseWriter) Close() error {
	if g.enabled && g.gz != nil {
		return g.gz.Close()
	}
	return nil
}

// withGzip 只在客户端明确支持时压缩。没有 Accept-Encoding 的老客户端、
// 以及上面那些特殊路径，一律原样透传。
func withGzip(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") || skipCompress(r.URL.Path) {
			w.Header().Add("Vary", "Accept-Encoding")
			next.ServeHTTP(w, r)
			return
		}
		gw := &gzipResponseWriter{ResponseWriter: w}
		defer func() { _ = gw.Close() }()
		next.ServeHTTP(gw, r)
	})
}
