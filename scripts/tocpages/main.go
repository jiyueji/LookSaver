// 统计库里有多少书源用到了「目录分页 / 正文分页」规则。
//
// 用途：验证 nextTocUrl / nextContentUrl 的支持到底影响多少源。
// 只读，不改库。
//
//	go run ./scripts/tocpages ./data/big.db
package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	_ "modernc.org/sqlite"
)

func main() {
	path := "./data/big.db"
	if len(os.Args) > 1 {
		path = os.Args[1]
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		fmt.Fprintln(os.Stderr, "打开数据库失败:", err)
		os.Exit(1)
	}
	defer db.Close()

	rows, err := db.Query(`SELECT name, config FROM sources`)
	if err != nil {
		fmt.Fprintln(os.Stderr, "查询失败:", err)
		os.Exit(1)
	}
	defer rows.Close()

	total, tocPaged, contentPaged, both := 0, 0, 0, 0
	samples := make([]string, 0, 8)
	contentSamples := make([]string, 0, 5)

	for rows.Next() {
		var name, config string
		if err := rows.Scan(&name, &config); err != nil {
			continue
		}
		total++
		hasToc := strings.Contains(config, `"nextTocUrl"`)
		hasContent := strings.Contains(config, `"nextContentUrl"`)
		if hasToc {
			tocPaged++
			if len(samples) < 8 {
				samples = append(samples, name)
			}
		}
		if hasContent {
			contentPaged++
			if len(contentSamples) < 5 {
				contentSamples = append(contentSamples, name)
			}
		}
		if hasToc && hasContent {
			both++
		}
	}

	fmt.Printf("总书源 %d 条\n", total)
	fmt.Printf("  用 nextTocUrl（目录分页）   %d 条\n", tocPaged)
	fmt.Printf("  用 nextContentUrl（正文分页）%d 条\n", contentPaged)
	fmt.Printf("  两者都用                    %d 条\n", both)
	if len(samples) > 0 {
		fmt.Println("目录分页样例:", strings.Join(samples, " / "))
	}
	if len(contentSamples) > 0 {
		fmt.Println("正文分页样例:", strings.Join(contentSamples, " / "))
	}

	// 第二个参数传 list 时，列出「用了目录分页且体检过」的源，方便挑一条做真实链路验证
	if len(os.Args) > 2 && os.Args[2] == "list" {
		rows2, err := db.Query(`SELECT id, name, health_score FROM sources
			WHERE config LIKE '%nextTocUrl%' AND last_probe_at IS NOT NULL AND enabled = 1
			ORDER BY health_score DESC, id LIMIT 12`)
		if err != nil {
			fmt.Fprintln(os.Stderr, "查询候选失败:", err)
			return
		}
		defer rows2.Close()
		fmt.Println("\n可作为验证目标的源（id / 名称 / 健康分）：")
		for rows2.Next() {
			var id int64
			var name string
			var score float64
			if err := rows2.Scan(&id, &name, &score); err == nil {
				fmt.Printf("  #%d  %s  %.2f\n", id, name, score)
			}
		}
	}

	// 第三个参数传某个 id 时，打印这条源的目录/正文规则，用来判断它到底靠什么翻页
	if len(os.Args) > 2 && os.Args[2] == "rules" && len(os.Args) > 3 {
		idRaw := os.Args[3]
		var cfg string
		if err := db.QueryRow(`SELECT config FROM sources WHERE id = ?`, idRaw).Scan(&cfg); err != nil {
			fmt.Fprintln(os.Stderr, "读不到这条源:", err)
			return
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(cfg), &m); err != nil {
			fmt.Fprintln(os.Stderr, "配置不是合法 JSON:", err)
			return
		}
		for _, g := range []string{"ruleToc", "ruleContent"} {
			sub, _ := m[g].(map[string]any)
			fmt.Printf("\n%s:\n", g)
			for k, v := range sub {
				fmt.Printf("  %-16s %v\n", k, v)
			}
		}
	}
}
