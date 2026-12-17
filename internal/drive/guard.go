package drive

// 节流：一个账号就是一套风控，别指望并发能更快。
// 这里是进程内的单账号串行 + 请求间隔抖动 + 日上限，
// 目的只有一个——别让用户因为「用了这个工具」被夸克盯上。

import (
	"context"
	"math/rand"
	"sync"
	"time"
)

// Guard 管一个网盘账号的节奏。同一个账号的所有请求都要先过它。
type Guard struct {
	mu       sync.Mutex
	last     time.Time
	done     int // 今日已用次数
	day      string
	dailyCap int
	minGap   time.Duration
	jitter   time.Duration
}

var (
	guardsMu sync.Mutex
	guards   = map[int64]*Guard{}
)

// GuardFor 拿某个账号的节流器（进程内按 driveID 复用）。
func GuardFor(driveID int64, dailyCap int) *Guard {
	guardsMu.Lock()
	defer guardsMu.Unlock()
	g, ok := guards[driveID]
	if !ok {
		g = &Guard{dailyCap: 20, minGap: 800 * time.Millisecond, jitter: 300 * time.Millisecond}
		guards[driveID] = g
	}
	if dailyCap > 0 {
		g.dailyCap = dailyCap
	}
	return g
}

// Do 串行执行 fn：先等够间隔，再检查日上限。
// 日上限是软限制——进程重启会清零，够用了：真被封号也不是靠这个救的。
func (g *Guard) Do(ctx context.Context, fn func(context.Context) error) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	today := time.Now().Format("2006-01-02")
	if g.day != today {
		g.day, g.done = today, 0
	}
	if g.dailyCap > 0 && g.done >= g.dailyCap {
		return errf(CodeRateLimited, "今天这个账号已经转了 %d 次，歇到明天吧（防止被风控）", g.done)
	}

	if wait := g.minGap + time.Duration(rand.Int63n(int64(g.jitter))); !g.last.IsZero() {
		gap := time.Since(g.last)
		if gap < wait {
			select {
			case <-ctx.Done():
				return errf(CodeNetwork, "等待节流时超时")
			case <-time.After(wait - gap):
			}
		}
	}
	g.last = time.Now()
	g.done++

	return fn(ctx)
}
