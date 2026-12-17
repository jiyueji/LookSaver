package api

// 登录/注册限流：这两个接口每次都跑一遍 Argon2id（几十毫秒 + 大块内存），
// 不设限的话一个脚本连刷就能把 CPU 和内存打满，正常用户跟着卡死。
//
// 进程内滑动窗口就够用：单实例部署、量级不大，没必要引 Redis。

import (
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

// clientIP 取请求来源。本机部署基本是 RemoteAddr；走反代时信一层 X-Forwarded-For。
func clientIP(remoteAddr, xff string) string {
	if i := strings.IndexByte(xff, ','); i > 0 {
		return strings.TrimSpace(xff[:i])
	}
	if s := strings.TrimSpace(xff); s != "" {
		return s
	}
	if i := strings.LastIndexByte(remoteAddr, ':'); i > 0 {
		return remoteAddr[:i]
	}
	return remoteAddr
}
