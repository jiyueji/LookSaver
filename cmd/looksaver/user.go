package main

// user 子命令：不启动 HTTP 服务就能管理账号。
//
// 存在的理由很实际：`/api/v1/setup` 只在空库时能调一次，忘记初始密码就等于把自己锁在门外；
// 而"进容器改 SQLite"这种操作门槛太高。CLI 只要文件系统权限就能自救。

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/jiyueji/LookSaver/internal/auth"
	"github.com/jiyueji/LookSaver/internal/config"
	"github.com/jiyueji/LookSaver/internal/store"
	"golang.org/x/term"
)

const userUsage = `用法:
  looksaver user list
  looksaver user add <username> [--role admin|user] [--password <pwd> | --password-stdin]
  looksaver user passwd <username> [--password <pwd> | --password-stdin]
  looksaver user enable <username>
  looksaver user disable <username>

说明:
  · 不需要启动服务，直接读写 LOOKSAVER_DB 指向的 SQLite 文件
  · 省略 --password 时会提示输入，终端下不回显；也可 echo 'pwd' | looksaver user passwd x
  · 改密码会同时吊销该账号所有 refresh token（其他设备的登录会失效）
`

type userFlags struct {
	role      string
	password  string
	fromStdin bool
	hasPass   bool
}

func runUser(args []string) int {
	// CLI 只需要库，不读服务端的密钥配置；顺手把日志降到 error，
	// 免得每敲一条命令都看到"LOOKSAVER_SECRET 未设置"这种服务端告警。
	setupLogger("error")
	if len(args) == 0 {
		fmt.Fprint(os.Stderr, userUsage)
		return 2
	}
	action := args[0]
	rest := args[1:]

	// 先剥掉参数，剩下的是位置参数（用户名）
	name, flags, err := parseUserArgs(rest)
	if err != nil {
		fmt.Fprintln(os.Stderr, "参数错误:", err)
		fmt.Fprint(os.Stderr, userUsage)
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

	switch action {
	case "list":
		users, err := st.ListUsers(ctx)
		if err != nil {
			fmt.Fprintln(os.Stderr, "读取账号失败:", err)
			return 1
		}
		if len(users) == 0 {
			fmt.Println("还没有任何账号，可用 looksaver user add <username> --role admin 创建")
			return 0
		}
		fmt.Printf("%-4s %-20s %-8s %-10s %s\n", "ID", "用户名", "角色", "状态", "创建时间")
		for _, u := range users {
			fmt.Printf("%-4d %-20s %-8s %-10s %s\n", u.ID, u.Username, u.Role, u.Status,
				u.CreatedAt.Format("2006-01-02 15:04"))
		}
		return 0

	case "add":
		if name == "" {
			fmt.Fprintln(os.Stderr, "缺少用户名")
			return 2
		}
		if len(name) < 3 {
			fmt.Fprintln(os.Stderr, "用户名至少 3 位")
			return 2
		}
		role := flags.role
		if role == "" {
			role = "user"
		}
		if role != "admin" && role != "user" {
			fmt.Fprintln(os.Stderr, "角色只能是 admin 或 user")
			return 2
		}
		pwd, err := resolvePassword(flags, true)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		if err := checkPassword(pwd); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		hash, err := auth.HashPassword(pwd)
		if err != nil {
			fmt.Fprintln(os.Stderr, "密码处理失败:", err)
			return 1
		}
		u, err := st.CreateUser(ctx, name, hash, role)
		if err != nil {
			if strings.Contains(strings.ToLower(err.Error()), "unique") {
				fmt.Fprintf(os.Stderr, "账号已存在: %s\n", name)
				return 1
			}
			fmt.Fprintln(os.Stderr, "创建失败:", err)
			return 1
		}
		fmt.Printf("已创建 %s（%s，id=%d）\n", u.Username, u.Role, u.ID)
		return 0

	case "passwd":
		if name == "" {
			fmt.Fprintln(os.Stderr, "缺少用户名")
			return 2
		}
		// 先确认账号存在，避免"以为改了其实是拼错"
		u, err := st.UserByUsername(ctx, name)
		if errors.Is(err, store.ErrNotFound) {
			fmt.Fprintf(os.Stderr, "账号不存在: %s\n", name)
			return 1
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "读取账号失败:", err)
			return 1
		}
		pwd, err := resolvePassword(flags, false)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		if err := checkPassword(pwd); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		hash, err := auth.HashPassword(pwd)
		if err != nil {
			fmt.Fprintln(os.Stderr, "密码处理失败:", err)
			return 1
		}
		if err := st.SetPassword(ctx, name, hash); err != nil {
			fmt.Fprintln(os.Stderr, "改密码失败:", err)
			return 1
		}
		fmt.Printf("已重置 %s 的密码（id=%d），该账号在其他设备的登录已失效\n", u.Username, u.ID)
		return 0

	case "enable", "disable":
		if name == "" {
			fmt.Fprintln(os.Stderr, "缺少用户名")
			return 2
		}
		status := "active"
		if action == "disable" {
			status = "disabled"
		}
		if err := st.SetStatus(ctx, name, status); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				fmt.Fprintf(os.Stderr, "账号不存在: %s\n", name)
				return 1
			}
			fmt.Fprintln(os.Stderr, "更新状态失败:", err)
			return 1
		}
		if status == "active" {
			fmt.Printf("已启用 %s\n", name)
		} else {
			fmt.Printf("已停用 %s（已签发的 token 仍有效，直到过期；需要立刻踢下线就重置密码）\n", name)
		}
		return 0

	default:
		fmt.Fprintf(os.Stderr, "未知的 user 操作: %s\n", action)
		fmt.Fprint(os.Stderr, userUsage)
		return 2
	}
}

// parseUserArgs 手工解析，保持与主命令一致的"零依赖"风格：
// 支持 --flag value 与 --flag=value 两种写法，其余位置参数取第一个当用户名。
func parseUserArgs(args []string) (string, userFlags, error) {
	var f userFlags
	name := ""
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--password-stdin":
			f.fromStdin = true
		case a == "--password":
			if i+1 >= len(args) {
				return "", f, errors.New("--password 缺少值")
			}
			f.password, f.hasPass = args[i+1], true
			i++
		case strings.HasPrefix(a, "--password="):
			f.password, f.hasPass = strings.TrimPrefix(a, "--password="), true
		case a == "--role":
			if i+1 >= len(args) {
				return "", f, errors.New("--role 缺少值")
			}
			f.role = args[i+1]
			i++
		case strings.HasPrefix(a, "--role="):
			f.role = strings.TrimPrefix(a, "--role=")
		case strings.HasPrefix(a, "-"):
			return "", f, fmt.Errorf("未知参数 %s", a)
		default:
			if name == "" {
				name = a
			} else {
				return "", f, fmt.Errorf("多余的参数 %s", a)
			}
		}
	}
	return name, f, nil
}

func resolvePassword(f userFlags, create bool) (string, error) {
	if f.fromStdin {
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && line == "" {
			return "", fmt.Errorf("读取 stdin 失败: %w", err)
		}
		return strings.TrimSpace(line), nil
	}
	if f.hasPass {
		return f.password, nil
	}

	prompt := "新密码: "
	if create {
		prompt = "密码: "
	}
	fmt.Fprint(os.Stderr, prompt)
	var pwd string
	if term.IsTerminal(int(os.Stdin.Fd())) {
		b, err := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Fprintln(os.Stderr)
		if err != nil {
			return "", fmt.Errorf("读取密码失败: %w", err)
		}
		pwd = string(b)
		if create {
			fmt.Fprint(os.Stderr, "再输一次: ")
			b2, err := term.ReadPassword(int(os.Stdin.Fd()))
			fmt.Fprintln(os.Stderr)
			if err != nil {
				return "", fmt.Errorf("读取密码失败: %w", err)
			}
			if string(b2) != pwd {
				return "", errors.New("两次输入不一致")
			}
		}
	} else {
		// 管道输入：读一行，不做二次确认
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && line == "" {
			return "", fmt.Errorf("读取 stdin 失败: %w", err)
		}
		pwd = strings.TrimRight(line, "\r\n")
	}
	return pwd, nil
}

func checkPassword(pwd string) error {
	if len(pwd) < 8 {
		return errors.New("密码至少 8 位")
	}
	if len(pwd) > 128 {
		return errors.New("密码过长（上限 128 位）")
	}
	if strings.TrimSpace(pwd) == "" {
		return errors.New("密码不能全为空白")
	}
	return nil
}
