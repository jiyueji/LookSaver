package main

// invite 子命令：不开页面也能发邀请码。
//
// 场景很具体：管理员在服务器上装完，想给朋友开个号，但页面在另一台机器上、
// 或者只想 SSH 里一把梭——这时候不该逼人打开浏览器。

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/jiyueji/LookSaver/internal/config"
	"github.com/jiyueji/LookSaver/internal/store"
)

const inviteUsage = `用法:
  looksaver invite                       生成 1 个永久邀请码
  looksaver invite --count 3              一次生成 3 个
  looksaver invite --expires 72h          生成带有效期的码（支持 24h / 168h / 720h）
  looksaver invite --list                 列出最近的码和是否被用过
  looksaver invite --revoke ABCD-EFGH     删掉一个还没用过的码
`

func runInvite(args []string) int {
	setupLogger("warn")
	f, err := parseInviteArgs(args)
	if err != nil {
		fmt.Fprintln(os.Stderr, "参数错误:", err)
		fmt.Fprint(os.Stderr, inviteUsage)
		return 2
	}

	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, "读取配置失败:", err)
		return 1
	}
	st, err := store.Open(cfg.DBPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "打开数据库失败:", err)
		return 1
	}
	defer st.Close()
	ctx := context.Background()
	if err := st.Migrate(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "迁移失败:", err)
		return 1
	}

	switch {
	case f.list:
		list, err := st.ListInvites(ctx, 100)
		if err != nil {
			fmt.Fprintln(os.Stderr, "读取邀请码失败:", err)
			return 1
		}
		if len(list) == 0 {
			fmt.Println("还没有邀请码。跑一次 looksaver invite 生成一个。")
			return 0
		}
		fmt.Printf("%-3s %-11s %-20s %-8s %s\n", "ID", "邀请码", "生成时间", "状态", "过期")
		for _, iv := range list {
			state := "可用"
			if iv.UsedBy > 0 {
				state = fmt.Sprintf("已用（uid=%d）", iv.UsedBy)
			}
			exp := "永久"
			if !iv.ExpiresAt.IsZero() {
				exp = iv.ExpiresAt.Format("2006-01-02 15:04")
				if time.Now().After(iv.ExpiresAt) {
					exp += "（已过期）"
				}
			}
			fmt.Printf("%-3d %-11s %-20s %-8s %s\n", iv.ID, iv.Code,
				iv.CreatedAt.Format("2006-01-02 15:04"), state, exp)
		}
		return 0

	case f.revoke != "":
		iv, err := st.InviteByCode(ctx, store.NormalizeInviteCode(f.revoke))
		if err != nil {
			fmt.Fprintln(os.Stderr, "找不到这个码:", f.revoke)
			return 1
		}
		if err := st.DeleteInvite(ctx, iv.ID); err != nil {
			fmt.Fprintln(os.Stderr, "删除失败（用过的码保留作记录）:", err)
			return 1
		}
		fmt.Println("已删除", iv.Code)
		return 0
	}

	var expires time.Time
	if f.expires > 0 {
		expires = time.Now().Add(f.expires)
	}
	createdBy := int64(0) // CLI 生成的不属于某个登录用户，记 0 表示「来自命令行」
	for i := 0; i < f.count; i++ {
		iv, err := st.CreateInvite(ctx, createdBy, expires)
		if err != nil {
			fmt.Fprintln(os.Stderr, "生成失败:", err)
			return 1
		}
		fmt.Println(iv.Code)
	}
	if f.count == 1 {
		fmt.Println("\n把上面的码发给对方，在登录页选「有邀请码？用邀请码注册」。")
	}
	return 0
}

type inviteFlags struct {
	count   int
	expires time.Duration
	revoke  string
	list    bool
}

func parseInviteArgs(args []string) (inviteFlags, error) {
	f := inviteFlags{count: 1}
	for i := 0; i < len(args); i++ {
		a := strings.TrimSpace(args[i])
		switch {
		case a == "--list":
			f.list = true
		case a == "--count":
			if i+1 >= len(args) {
				return f, fmt.Errorf("--count 缺少数字")
			}
			n, err := strconv.Atoi(args[i+1])
			if err != nil || n < 1 || n > 50 {
				return f, fmt.Errorf("--count 需要 1–50 的整数")
			}
			f.count = n
			i++
		case a == "--expires":
			if i+1 >= len(args) {
				return f, fmt.Errorf("--expires 缺少时长")
			}
			d, err := time.ParseDuration(args[i+1])
			if err != nil || d <= 0 {
				return f, fmt.Errorf("--expires 要写成 24h / 168h 这种")
			}
			f.expires = d
			i++
		case a == "--revoke":
			if i+1 >= len(args) {
				return f, fmt.Errorf("--revoke 缺少邀请码")
			}
			f.revoke = args[i+1]
			i++
		case strings.HasPrefix(a, "-"):
			return f, fmt.Errorf("不认识的参数 %s", a)
		default:
			return f, fmt.Errorf("多余的参数 %s", a)
		}
	}
	return f, nil
}
