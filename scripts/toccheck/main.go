// 真实源验证：跑一遍「搜索 → 详情 → 目录」，看分页规则是否真的把多页章节都抓了回来。
//
//	go run ./scripts/toccheck ./data/big.db 6 诡秘之主
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/jiyueji/LookSaver/internal/source/legado"
	_ "modernc.org/sqlite"
)

func main() {
	if len(os.Args) < 4 {
		fmt.Println("用法: go run ./scripts/toccheck <db> <sourceId> <keyword>")
		os.Exit(2)
	}
	dbPath, idRaw, keyword := os.Args[1], os.Args[2], os.Args[3]
	id, err := strconv.ParseInt(idRaw, 10, 64)
	if err != nil {
		fmt.Fprintln(os.Stderr, "sourceId 不合法")
		os.Exit(2)
	}

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "打开数据库失败:", err)
		os.Exit(1)
	}
	defer db.Close()

	var name, config string
	if err := db.QueryRow(`SELECT name, config FROM sources WHERE id = ?`, id).Scan(&name, &config); err != nil {
		fmt.Fprintln(os.Stderr, "读取书源失败:", err)
		os.Exit(1)
	}
	src, err := legado.ParseEntry(json.RawMessage(config))
	if err != nil {
		fmt.Fprintln(os.Stderr, "解析书源失败:", err)
		os.Exit(1)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	e := legado.NewEngine()

	fmt.Printf("源: %s (#%d)\n", name, id)

	start := time.Now()
	books, err := e.Search(ctx, &src, keyword, 1)
	if err != nil {
		fmt.Fprintln(os.Stderr, "搜索失败:", err)
		os.Exit(1)
	}
	if len(books) == 0 {
		fmt.Println("搜索没有结果")
		os.Exit(1)
	}
	b := books[0]
	fmt.Printf("命中: %s / %s  用时 %dms\n", b.Name, b.Author, time.Since(start).Milliseconds())

	start = time.Now()
	detail, err := e.BookInfo(ctx, &src, b.BookURL)
	if err != nil {
		fmt.Fprintln(os.Stderr, "详情失败:", err)
		os.Exit(1)
	}
	fmt.Printf("详情: %s  tocUrl=%s  %dms\n", detail.Name, detail.TocURL, time.Since(start).Milliseconds())

	start = time.Now()
	chapters, err := e.Toc(ctx, &src, detail.TocURL)
	if err != nil {
		fmt.Fprintln(os.Stderr, "目录失败:", err)
		os.Exit(1)
	}
	fmt.Printf("目录: %d 章  用时 %dms\n", len(chapters), time.Since(start).Milliseconds())
	if len(chapters) > 0 {
		fmt.Printf("  首章: %s\n  末章: %s\n", chapters[0].Name, chapters[len(chapters)-1].Name)
	}
}
