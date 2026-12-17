package main

// tgsync 子命令：不启动 HTTP 服务，直接从命令行抓 Telegram 公开频道的网盘分享。
//
// 存在的理由：抓频道是运维动作，不该逼人开浏览器点按钮（服务器上更没浏览器）。
// 而且定时跑 `looksaver tgsync` 比在页面点「同步」靠谱——crontab 一台机器就能搞定。

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/jiyueji/LookSaver/internal/config"
	"github.com/jiyueji/LookSaver/internal/store"
	"github.com/jiyueji/LookSaver/internal/tgsrc"
	"github.com/jiyueji/LookSaver/internal/tgsync"
)

const tgUsage = `用法:
  looksaver tgsync                    抓所有已登记启用的频道
  looksaver tgsync <channel...>       抓指定频道（没登记过会顺手登记）
  looksaver tgsync --list             列出已登记的频道和上次同步状态
  looksaver tgsync --pages 3          每个频道往下翻几页（1–10，默认 2）
  looksaver tgsync --dry-run          只抓不写库，把抽到的链接打印出来

说明:
  · 只能抓公开频道（t.me/s/<channel>）；私密频道/邀请链接抓不到
  · 墙内直连 t.me 会超时，需要 LOOKSAVER_TG_PROXY=http://127.0.0.1:7890
  · 想定时抓：crontab 里写 */30 * * * * looksaver tgsync >/dev/null 2>&1
`

type tgFlags struct {
	channels []string
	pages    int
	add      string
	note     string
	list     bool
	dryRun   bool
	// full 忽略游标从头抓：抽取规则改过之后，用它把被跳过的老帖子补回来
	full bool
}

func runTGSync(args []string) int {
	setupLogger("warn")
	f, err := parseTGArgs(args)
	if err != nil {
		fmt.Fprintln(os.Stderr, "参数错误:", err)
		fmt.Fprint(os.Stderr, tgUsage)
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
	// CLI 可能跑在「服务还没起过」的新库上，自己把表建好
	if err := st.Migrate(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "数据库迁移失败:", err)
		return 1
	}

	switch {
	case f.list:
		rows, err := st.ListTGChannels(ctx)
		if err != nil {
			fmt.Fprintln(os.Stderr, "读取频道列表失败:", err)
			return 1
		}
		if len(rows) == 0 {
			fmt.Println("还没有登记频道。用 looksaver tgsync --add <channel> 加一个。")
			return 0
		}
		fmt.Printf("%-4s %-24s %-6s %-18s %-8s %s\n", "ID", "频道", "启用", "上次同步", "发现", "状态")
		for _, c := range rows {
			syncAt := "-"
			if !c.LastSyncAt.IsZero() {
				syncAt = c.LastSyncAt.Format("2006-01-02 15:04")
			}
			enabled := "是"
			if !c.Enabled {
				enabled = "否"
			}
			fmt.Printf("%-4d %-24s %-6s %-18s %-8d %s\n", c.ID, "@"+c.Channel, enabled, syncAt, c.LastFound, c.LastStatus)
		}
		return 0

	case f.add != "":
		c, err := st.UpsertTGChannel(ctx, normalizeCLIChannel(f.add), f.note, "book")
		if err != nil {
			fmt.Fprintln(os.Stderr, "登记失败:", err)
			return 1
		}
		fmt.Printf("已登记 @%s（id=%d）。用 looksaver tgsync %s 立刻抓一次。\n", c.Channel, c.ID, c.Channel)
		return 0
	}

	client, err := tgsrc.Client(cfg.TGProxy, 30*time.Second)
	if err != nil {
		fmt.Fprintln(os.Stderr, "创建 HTTP 客户端失败:", err)
		return 1
	}
	runner := &tgsync.Runner{St: st, Client: client, Base: cfg.TGBase}

	targets, err := resolveTGTargets(ctx, st, f)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if len(targets) == 0 {
		fmt.Println("没有要抓的频道。先用 looksaver tgsync --add <channel> 登记一个。")
		return 0
	}
	if cfg.TGProxy == "" && strings.Contains(cfg.TGBase, "t.me") {
		fmt.Fprintln(os.Stderr, "提示: 没配 LOOKSAVER_TG_PROXY，如果本机访问不了 t.me，会全部超时。")
	}

	failed := 0
	for _, ch := range targets {
		if f.dryRun {
			if code := tgDryRun(ctx, client, cfg.TGBase, ch, f.pages); code != 0 {
				failed++
			}
			continue
		}
		rep, err := runner.Channel(ctx, ch, f.pages, f.full)
		printTGReport(rep)
		if err != nil {
			fmt.Fprintln(os.Stderr, "  失败:", err)
			failed++
			continue
		}
		// 抓完顺手刷一眼：这些链接现在是不是已经能被搜到
		if rep.Imported > 0 {
			fmt.Printf("  入库 %d 条，分享库共 ", rep.Imported)
			if n, err := st.CountShares(ctx); err == nil {
				fmt.Printf("%d 条\n", n)
			} else {
				fmt.Println("?")
			}
		}
	}
	if failed > 0 {
		return 1
	}
	return 0
}

func resolveTGTargets(ctx context.Context, st *store.Store, f tgFlags) ([]store.TGChannel, error) {
	if len(f.channels) == 0 {
		return st.EnabledTGChannels(ctx)
	}
	out := make([]store.TGChannel, 0, len(f.channels))
	for _, raw := range f.channels {
		name := normalizeCLIChannel(raw)
		if name == "" {
			return nil, fmt.Errorf("频道名不对: %s", raw)
		}
		// --dry-run 承诺「只抓不写」。以前这里照样 Upsert，探一次陌生频道
		// 就在库里留下一条垃圾记录，跟承诺不符。
		if f.dryRun {
			out = append(out, store.TGChannel{Channel: name, Enabled: true})
			continue
		}
		c, err := st.UpsertTGChannel(ctx, name, "cli", "book")
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, nil
}

// tgDryRun 只抓不写：先把「这套解析规则在你关心的频道上能抽出什么」看清楚，
// 再决定要不要入库。抽不到东西时，这里比在网页上点未知按钮好排查得多。
func tgDryRun(ctx context.Context, client *http.Client, base string, ch store.TGChannel, pages int) int {
	// dry-run 故意不看游标：用户想看的是「这个频道现在能抽出什么」，
	// 带着 lastPostID 去抽，刚同步过的频道会一片空白，容易被误判成解析坏了
	res, err := tgsrc.Collect(ctx, client, ch.Channel, tgsrc.Options{Base: base, Pages: pages})
	if err != nil {
		fmt.Fprintf(os.Stderr, "@%s 失败: %s\n", ch.Channel, tgsync.Friendly(err))
		return 1
	}
	fmt.Printf("@%s  %s  %d 页 / %d 帖  发现 %d 条（dry-run，未写库）\n",
		res.Channel, res.Title, res.Pages, res.Posts, len(res.Links))
	for _, l := range res.Links {
		code := ""
		if l.Passcode != "" {
			code = "  码 " + l.Passcode
		}
		fmt.Printf("  · %s  %s%s\n", l.Title, l.URL, code)
	}
	for _, e := range res.Errors {
		fmt.Println("  注意:", e)
	}
	return 0
}

func printTGReport(rep tgsync.Report) {
	title := rep.Title
	if title == "" {
		title = "-"
	}
	fmt.Printf("@%s  %s  %d 页 / %d 帖  发现 %d 条  最新 #%d\n",
		rep.Channel, title, rep.Pages, rep.Posts, rep.Found, rep.MaxID)
	for _, e := range rep.Errors {
		fmt.Println("  注意:", e)
	}
}

// normalizeCLIChannel 只做最朴素的清洗；真正的校验在 api.normalizeChannel，
// CLI 这边宁可宽松，抓不到也会给出明确错误。
func normalizeCLIChannel(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "https://t.me/")
	s = strings.TrimPrefix(s, "http://t.me/")
	s = strings.TrimPrefix(s, "t.me/")
	s = strings.TrimPrefix(s, "s/")
	s = strings.TrimPrefix(s, "@")
	return strings.Trim(s, "/ ")
}

func parseTGArgs(args []string) (tgFlags, error) {
	f := tgFlags{pages: 2}
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--list":
			f.list = true
		case a == "--dry-run":
			f.dryRun = true
		case a == "--full":
			f.full = true
		case a == "--pages":
			if i+1 >= len(args) {
				return f, fmt.Errorf("--pages 缺少值")
			}
			n, err := strconv.Atoi(args[i+1])
			if err != nil || n <= 0 || n > 10 {
				return f, fmt.Errorf("--pages 取值 1–10")
			}
			f.pages = n
			i++
		case strings.HasPrefix(a, "--pages="):
			n, err := strconv.Atoi(strings.TrimPrefix(a, "--pages="))
			if err != nil || n <= 0 || n > 10 {
				return f, fmt.Errorf("--pages 取值 1–10")
			}
			f.pages = n
		case a == "--add":
			if i+1 >= len(args) {
				return f, fmt.Errorf("--add 缺少频道名")
			}
			f.add = args[i+1]
			i++
		case a == "--note":
			if i+1 >= len(args) {
				return f, fmt.Errorf("--note 缺少内容")
			}
			f.note = args[i+1]
			i++
		case strings.HasPrefix(a, "-"):
			return f, fmt.Errorf("未知参数 %s", a)
		default:
			f.channels = append(f.channels, a)
		}
	}
	return f, nil
}
