package api

// 登录/注册限流：这两个接口每次都跑一遍 Argon2id（几十毫秒 + 大块内存），
// 不设限的话一个脚本连刷就能把 CPU 和内存打满，正常用户跟着卡死。
//
// 进程内滑动窗口就够用：单实例部署、量级不大，没必要引 Redis。

import (
	"fmt"
	"log/slog"
	"net"
	"strings"
	"sync"
	"time"
)

type rateWindow struct {
	mu   sync.Mutex
	win  time.Duration
	max  int
	hits map[string][]time.Time
}

func newRateWindow(win time.Duration, max int) *rateWindow {
	return &rateWindow{win: win, max: max, hits: make(map[string][]time.Time)}
}

// allow 记一次并判断是否超限。key 由调用方拼（ip:… / user:…）。
func (w *rateWindow) allow(key string, now time.Time) bool {
	if key == "" {
		return true
	}
	w.mu.Lock()
	defer w.mu.Unlock()

	// 顺手清理：窗口外的记录丢掉，避免 map 无限长大
	keep := make([]time.Time, 0, w.max)
	for _, t := range w.hits[key] {
		if now.Sub(t) < w.win {
			keep = append(keep, t)
		}
	}
	if len(keep) >= w.max {
		w.hits[key] = keep
		return false
	}
	keep = append(keep, now)
	w.hits[key] = keep

	// 心跳式清理：条目太多时清一遍全表，防止被大量随机 key 撑爆内存
	if len(w.hits) > 4096 {
		for k, ts := range w.hits {
			fresh := ts[:0]
			for _, t := range ts {
				if now.Sub(t) < w.win {
					fresh = append(fresh, t)
				}
			}
			if len(fresh) == 0 {
				delete(w.hits, k)
			} else {
				w.hits[k] = fresh
			}
		}
	}
	return true
}

// clientIP 取请求来源 IP，用于登录/注册的 IP 维度限流。
//
// X-Forwarded-For 只有在直连方落在 LOOKSAVER_TRUSTED_PROXIES 配的网段里时才采信，
// 且取「最右」一段：nginx 的 $proxy_add_x_forwarded_for 把真实客户端追加在末尾，
// 取第一段等于让客户端自己报 IP——直连部署（端口映射 / 局域网共享）下伪造 XFF
// 就能每个请求换一个「IP」，把限流窗口打穿。
// 未配置可信代理时只认 RemoteAddr：反代后面的用户会共享一个限流桶（限得更严，
// 方向是安全的），要按真实客户端分桶就把反代网段配进 LOOKSAVER_TRUSTED_PROXIES。
func (s *Server) clientIP(remoteAddr, xff string) string {
	host := remoteAddr
	if h, _, err := net.SplitHostPort(remoteAddr); err == nil {
		host = h
	}
	if ip := net.ParseIP(host); ip != nil && strings.TrimSpace(xff) != "" {
		for _, n := range s.trustedProxies {
			if !n.Contains(ip) {
				continue
			}
			parts := strings.Split(xff, ",")
			if last := strings.TrimSpace(parts[len(parts)-1]); last != "" {
				return last
			}
			break
		}
	}
	return host
}

// parseTrustedProxies 解析 LOOKSAVER_TRUSTED_PROXIES（逗号分隔的 IP 或 CIDR）。
// 裸 IP 自动补 /32（IPv6 补 /128）；看不懂的条目跳过并告警，不阻塞启动。
func parseTrustedProxies(raw string) []*net.IPNet {
	var out []*net.IPNet
	for _, item := range strings.Split(raw, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if !strings.Contains(item, "/") {
			if ip := net.ParseIP(item); ip != nil {
				bits := 32
				if ip.To4() == nil {
					bits = 128
				}
				item = fmt.Sprintf("%s/%d", item, bits)
			}
		}
		if _, n, err := net.ParseCIDR(item); err == nil {
			out = append(out, n)
		} else {
			slog.Warn("可信代理条目看不懂，已跳过", "entry", item)
		}
	}
	return out
}
