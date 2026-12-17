package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/jiyueji/LookSaver/internal/api"
	"github.com/jiyueji/LookSaver/internal/auth"
	"github.com/jiyueji/LookSaver/internal/config"
	"github.com/jiyueji/LookSaver/internal/sched"
	"github.com/jiyueji/LookSaver/internal/store"
	"github.com/jiyueji/LookSaver/internal/tgsrc"
	"github.com/jiyueji/LookSaver/internal/tgsync"
	"github.com/jiyueji/LookSaver/internal/web"
)

// 通过 -ldflags "-X main.version=..." 注入
var version = "0.1.0-dev"

func main() {
	args := os.Args[1:]
	cmd := "serve"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		cmd = args[0]
		args = args[1:]
	}

	switch cmd {
	case "version":
		fmt.Println(version)
		return
	case "healthcheck":
		os.Exit(healthcheck())
	case "migrate":
		if err := runMigrate(); err != nil {
			slog.Error("迁移失败", "err", err)
			os.Exit(1)
		}
		fmt.Println("迁移完成")
		return
	case "serve":
		if err := runServe(); err != nil {
			slog.Error("启动失败", "err", err)
			os.Exit(1)
		}
		return
	case "user":
		os.Exit(runUser(args))
	case "tgsync":
		os.Exit(runTGSync(args))
	case "invite":
		os.Exit(runInvite(args))
	default:
		fmt.Fprintf(os.Stderr, "未知子命令: %s（可用: serve / migrate / user / invite / tgsync / healthcheck / version）\n", cmd)
		os.Exit(2)
	}
}

func setupLogger(level string) {
	var lv slog.Level
	switch strings.ToLower(level) {
	case "debug":
		lv = slog.LevelDebug
	case "warn":
		lv = slog.LevelWarn
	case "error":
		lv = slog.LevelError
	default:
		lv = slog.LevelInfo
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: lv})))
}

func runMigrate() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	setupLogger(cfg.LogLevel)
	st, err := store.Open(cfg.DBPath)
	if err != nil {
		return err
	}
	defer st.Close()
	return st.Migrate(context.Background())
}

func runServe() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	setupLogger(cfg.LogLevel)

	st, err := store.Open(cfg.DBPath)
	if err != nil {
		return err
	}
	defer st.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := st.Migrate(ctx); err != nil {
		return err
	}
	if err := bootstrapAdmin(ctx, cfg, st); err != nil {
		return err
	}
	// 内置定时抓频道：很多自托管环境没有 crontab，靠文档让人自己配等于没人配。
	if cfg.TGInterval > 0 {
		go runTGScheduler(ctx, cfg, st)
	}
	// 导出任务只在进程内跑，重启后残留的 queued/running 一律标失败，别留假进度
	if n, err := st.FailStaleJobs(ctx); err != nil {
		slog.Warn("清理残留任务失败", "err", err)
	} else if n > 0 {
		slog.Info("已清理上次进程残留的导出任务", "count", n)
	}

	webFS, err := web.FS()
	if err != nil {
		return err
	}
	if cfg.WebDir != "" {
		webFS = os.DirFS(cfg.WebDir)
		slog.Info("前端来自磁盘目录", "dir", cfg.WebDir)
	}

	app := api.New(cfg, st, webFS)
	// 源订阅：每小时醒一次，只跑「过期了」的那几份。挂掉的源不会每小时重试——
	// 连续失败 3 次就在订阅里自动暂停，等用户手动点「继续」。
	app.Media().StartSubscriptionLoop(ctx, time.Hour)

	srv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           app.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		WriteTimeout:      0, // SSE 需要长连接，不能设全局写超时
		IdleTimeout:       120 * time.Second,
	}

	go func() {
		slog.Info("收藏宝库已启动", "addr", cfg.Addr, "version", version)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("监听失败", "err", err)
			os.Exit(1)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	<-stop

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	slog.Info("正在关闭")
	return srv.Shutdown(shutdownCtx)
}

// runTGScheduler 在服务进程里定时抓频道。它跟着 ctx 一起退出，
// 所以 Ctrl-C / SIGTERM 时不会留下半截任务。
func runTGScheduler(ctx context.Context, cfg *config.Config, st *store.Store) {
	client, err := tgsrc.Client(cfg.TGProxy, 30*time.Second)
	if err != nil {
		slog.Warn("定时抓频道没启动：创建 HTTP 客户端失败", "err", err)
		return
	}
	r := &tgsync.Runner{St: st, Client: client, Base: cfg.TGBase}
	sched.Run(ctx, []sched.Job{{
		Name:     "tgsync",
		Interval: cfg.TGInterval,
		Run: func(c context.Context) error {
			reps := r.All(c, 2)
			found, failed := 0, 0
			for _, rep := range reps {
				found += rep.Found
				if len(rep.Errors) > 0 {
					failed++
				}
			}
			slog.Info("频道同步结束", "channels", len(reps), "found", found, "failed", failed)
			if len(reps) > 0 && failed == len(reps) {
				// 全挂通常是代理或 t.me 不通，值得 warn 一次让人看见
				return fmt.Errorf("%d 个频道全部失败", failed)
			}
			return nil
		},
	}}, slog.Default())
}

func bootstrapAdmin(ctx context.Context, cfg *config.Config, st *store.Store) error {
	n, err := st.CountUsers(ctx)
	if err != nil {
		return err
	}
	if n > 0 {
		return nil
	}
	if cfg.AdminPassword == "" {
		slog.Warn("系统还没有管理员：设置 LOOKSAVER_ADMIN_PASSWORD 重启，或在页面调用 /api/v1/setup 初始化")
		return nil
	}
	hash, err := auth.HashPassword(cfg.AdminPassword)
	if err != nil {
		return err
	}
	if _, err := st.CreateUser(ctx, cfg.AdminUser, hash, "admin"); err != nil {
		return err
	}
	slog.Info("已创建初始管理员", "username", cfg.AdminUser)
	return nil
}

func healthcheck() int {
	addr := os.Getenv("LOOKSAVER_ADDR")
	if addr == "" {
		addr = ":8080"
	}
	if strings.HasPrefix(addr, ":") {
		addr = "127.0.0.1" + addr
	}
	client := http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get("http://" + addr + "/healthz")
	if err != nil {
		return 1
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 1
	}
	return 0
}
