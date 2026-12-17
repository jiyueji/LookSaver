// Package sched 是进程内的最小调度器：只做「每隔一段时间跑一次」。
//
// 存在的理由很实际：自托管的用户大多没有 crontab（Windows、Docker 桌面版、
// 群晖套件里都没有），把「定时抓频道」写进文档让人自己配，等于默认没人配。
// 放进服务里，开一个环境变量就生效。
package sched

import (
	"context"
	"log/slog"
	"time"
)

// Job 是一个周期任务。Interval <= 0 或 Run 为 nil 的会被跳过——
// 让调用方可以按配置决定开不开，而不用在调用处写 if。
type Job struct {
	Name     string
	Interval time.Duration
	Run      func(context.Context) error
}

// Run 为每个 Job 起一个 goroutine，各自一个 ticker；ctx 取消时全部退出。
//
// 不返回错误：定时任务失败只值得记日志，不值得让服务停。
func Run(ctx context.Context, jobs []Job, log *slog.Logger) {
	if log == nil {
		log = slog.Default()
	}
	for _, j := range jobs {
		if j.Interval <= 0 || j.Run == nil {
			continue
		}
		go func(j Job) {
			t := time.NewTicker(j.Interval)
			defer t.Stop()
			log.Info("定时任务已启用", "job", j.Name, "interval", j.Interval.String())
			for {
				select {
				case <-ctx.Done():
					return
				case <-t.C:
					start := time.Now()
					err := j.Run(ctx)
					// 用 warn 记失败：这是运维信号，不该被 info 淹没。
					if err != nil {
						log.Warn("定时任务失败", "job", j.Name, "err", err, "elapsed", time.Since(start).Round(time.Millisecond))
						continue
					}
					log.Info("定时任务完成", "job", j.Name, "elapsed", time.Since(start).Round(time.Millisecond))
				}
			}
		}(j)
	}
}
