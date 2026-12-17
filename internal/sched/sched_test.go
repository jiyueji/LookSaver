package sched

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"
)

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func TestRunTicksAndStops(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var n atomic.Int32
	Run(ctx, []Job{{
		Name:     "tick",
		Interval: 30 * time.Millisecond,
		Run: func(context.Context) error {
			n.Add(1)
			return nil
		},
	}}, quiet())

	time.Sleep(120 * time.Millisecond)
	if got := n.Load(); got < 2 {
		t.Fatalf("120ms 里至少该跑两轮，实际 %d", got)
	}
	cancel()
	time.Sleep(50 * time.Millisecond)
	stopped := n.Load()
	time.Sleep(80 * time.Millisecond)
	if n.Load() != stopped {
		t.Fatalf("ctx 取消后还在跑：%d → %d", stopped, n.Load())
	}
}

// 配置里 interval 为 0 是「关掉」的意思，不该启动 goroutine，更不能 panic。
func TestRunSkipsDisabledJob(t *testing.T) {
	var n atomic.Int32
	Run(context.Background(), []Job{
		{Name: "off", Interval: 0, Run: func(context.Context) error { n.Add(1); return nil }},
		{Name: "nil", Interval: time.Millisecond},
	}, quiet())
	time.Sleep(20 * time.Millisecond)
	if n.Load() != 0 {
		t.Fatalf("关闭的任务不该跑，实际 %d", n.Load())
	}
}

// 任务返回错误不能把调度停掉：抓频道失败一两次是常态，下次还该继续。
func TestRunKeepsGoingAfterError(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var n atomic.Int32
	Run(ctx, []Job{{
		Name:     "err",
		Interval: 25 * time.Millisecond,
		Run: func(context.Context) error {
			n.Add(1)
			return errors.New("boom")
		},
	}}, quiet())
	time.Sleep(100 * time.Millisecond)
	if got := n.Load(); got < 2 {
		t.Fatalf("出错后应该继续跑，实际只跑了 %d 次", got)
	}
}
