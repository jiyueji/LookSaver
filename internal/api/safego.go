package api

// 后台任务 goroutine 的统一入口。
//
// HTTP handler 有 withRecover 兜底，但 `go s.runExport(...)` 这类任务 goroutine
// 之前没有任何保护——任务主体处理的是远端站点返回的不可信数据（EPUB/zip 组装、
// 缺章缝合、规则引擎与 goja 的边界情况），任何一处 panic 都会直接打死整个进程：
// 所有在线用户的搜索 SSE、播放、阅读同时断线。
// 规则只能是「任务死自己，进程活着」：recover 后记日志、把任务标成 failed，
// 用户至少能看见失败原因并重试，而不是整个服务凭空消失。
//
// 注意：recover 只能接住同一个 goroutine 里的 panic。任务内部如果再起
// worker goroutine（如 runExport 的并发抓章），worker 里要自己再包一层。

import (
	"context"
	"fmt"
	"log/slog"
	"runtime/debug"
	"time"
)

// safeGo 在独立 goroutine 里跑一个任务主体；panic 时把对应 job 标为 failed。
// task 只用于日志，jobID 是 0 表示这个 goroutine 不关联任务（如 GC 循环）。
func (s *Server) safeGo(task string, jobID int64, fn func()) {
	go func() {
		defer func() {
			if r := recover(); r != nil {
				slog.Error("后台任务 panic", "task", task, "job", jobID,
					"panic", r, "stack", string(debug.Stack()))
				if jobID > 0 {
					ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
					defer cancel()
					_ = s.st.UpdateJob(ctx, jobID, "failed", 0, "PANIC",
						fmt.Sprintf("内部错误（panic: %v），请重试或换一个来源", r))
				}
			}
		}()
		fn()
	}()
}
