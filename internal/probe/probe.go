// Package probe 只回答一个问题：这个站现在还能不能连上。
// 它不判断「能不能搜到书」——那需要规则引擎跑一遍真实搜索，属于 /sources/{id}/debug 的活。
package probe

import (
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/jiyueji/LookSaver/internal/netguard"
)

// 探测结论
const (
	StatusOK          = "ok"          // 2xx/3xx
	StatusBlocked     = "blocked"     // 401/403，可能需要登录或 UA
	StatusNotFound    = "notfound"    // 404
	StatusLimited     = "limited"     // 429
	StatusHTTPError   = "http_error"  // 其他 4xx/5xx
	StatusTimeout     = "timeout"     // 超时
	StatusUnreachable = "unreachable" // DNS / 连接失败
)

// Target 是一个待探测的站点。
type Target struct {
	ID  int64
	URL string
}

// Result 是一次探测结论。
type Result struct {
	ID        int64
	Status    string
	LatencyMS int64
	Score     float64
	Detail    string
}

// DefaultTimeout 单站上限。站点慢是常态，3 秒会误判太多。
const DefaultTimeout = 8 * time.Second

// newClient 造探测用的客户端。proxy 为 nil 表示直连。
// 书源站点证书普遍不规范，这里不校验；guard 在拨号层拦内网。
func newClient(timeout time.Duration, guard *netguard.Guard, proxy func(*http.Request) (*url.URL, error)) *http.Client {
	dialer := &net.Dialer{
		Timeout:   5 * time.Second,
		KeepAlive: 15 * time.Second,
	}
	if guard != nil {
		dialer.Control = guard.Control
	}
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			Proxy:                 proxy,
			DialContext:           dialer.DialContext,
			TLSClientConfig:       &tls.Config{InsecureSkipVerify: true}, // 书源站点证书普遍不规范
			TLSHandshakeTimeout:   5 * time.Second,
			MaxIdleConns:          48,
			MaxIdleConnsPerHost:   2,
			ResponseHeaderTimeout: timeout,
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return http.ErrUseLastResponse
			}
			return nil
		},
	}
}

// Run 并发探测，concurrency 上限 24，避免把出口带宽打满。
// guard 用来拦内网地址（书源是用户导入的，不能拿服务器当跳板）。
func Run(ctx context.Context, targets []Target, concurrency int, timeout time.Duration, guard *netguard.Guard) []Result {
	return RunWithProxy(ctx, targets, concurrency, timeout, guard, "")
}

// RunWithProxy 和 Run 一样，但直连失败时会再用 proxy 试一次。
//
// 为什么需要：书源里有一批站点在墙外，直连必然超时；而探活一旦判成
// 「不可达」，这些源在搜索结果里就被排到最后。有代理时补一次，能把
// 「被墙」和「站点真挂了」分开。没有代理就保持原样，探测变慢不值得。
func RunWithProxy(ctx context.Context, targets []Target, concurrency int, timeout time.Duration, guard *netguard.Guard, proxy string) []Result {
	if concurrency <= 0 {
		concurrency = 12
	}
	if concurrency > 24 {
		concurrency = 24
	}
	if timeout <= 0 {
		timeout = DefaultTimeout
	}

	direct := newClient(timeout, guard, nil)
	var proxied *http.Client
	if strings.TrimSpace(proxy) != "" {
		if pu, err := url.Parse(strings.TrimSpace(proxy)); err == nil {
			proxied = newClient(timeout, guard, http.ProxyURL(pu))
		}
	}

	results := make([]Result, 0, len(targets))
	var mu sync.Mutex
	sem := make(chan struct{}, concurrency)
	var wg sync.WaitGroup

	for _, t := range targets {
		select {
		case <-ctx.Done():
			wg.Wait()
			mu.Lock()
			defer mu.Unlock()
			return results
		default:
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(t Target) {
			defer wg.Done()
			defer func() { <-sem }()
			r := one(ctx, direct, t)
			// 直连都连不上时才补一次代理：能被墙挡住的站点，
			// 只有走代理才能分出「墙」和「站点真挂了」。
			if proxied != nil && (r.Status == StatusTimeout || r.Status == StatusUnreachable) {
				if via := one(ctx, proxied, t); via.Score > r.Score {
					via.Detail = strings.TrimSpace("经代理 · " + via.Detail)
					r = via
				}
			}
			mu.Lock()
			results = append(results, r)
			mu.Unlock()
		}(t)
	}
	wg.Wait()
	return results
}

func one(ctx context.Context, client *http.Client, t Target) Result {
	start := time.Now()
	res := Result{ID: t.ID}

	reqCtx, cancel := context.WithTimeout(ctx, client.Timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, t.URL, nil)
	if err != nil {
		res.Status = StatusUnreachable
		res.Detail = "URL 非法"
		return res
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0 Safari/537.36")
	req.Header.Set("Accept", "text/html,application/xhtml+xml,*/*;q=0.8")
	req.Header.Set("Range", "bytes=0-1023")

	resp, err := client.Do(req)
	res.LatencyMS = time.Since(start).Milliseconds()

	if err != nil {
		switch {
		case isTimeout(err):
			res.Status = StatusTimeout
			res.Detail = "连接超时"
		default:
			res.Status = StatusUnreachable
			res.Detail = trimErr(err)
		}
		res.Score = 0
		return res
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 2048))

	switch code := resp.StatusCode; {
	case code < 400:
		res.Status = StatusOK
		res.Score = 1.0
	case code == 401 || code == 403:
		res.Status = StatusBlocked
		res.Score = 0.4
		res.Detail = http.StatusText(code)
	case code == 404:
		res.Status = StatusNotFound
		res.Score = 0.2
		res.Detail = "首页 404"
	case code == 429:
		res.Status = StatusLimited
		res.Score = 0.3
		res.Detail = "被限流"
	default:
		res.Status = StatusHTTPError
		res.Score = 0.1
		res.Detail = http.StatusText(code)
	}
	return res
}

func isTimeout(err error) bool {
	if err == nil {
		return false
	}
	if ne, ok := err.(net.Error); ok && ne.Timeout() {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "timeout") || strings.Contains(msg, "deadline exceeded")
}

func trimErr(err error) string {
	msg := strings.ReplaceAll(err.Error(), "\n", " ")
	if len(msg) > 120 {
		msg = msg[:120] + "…"
	}
	return msg
}
