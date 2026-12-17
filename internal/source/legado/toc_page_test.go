package legado

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

// pagedSite 造三种分页站点，验证 nextTocUrl / {{page}} 模板 / nextContentUrl。
func pagedSite(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()

	// 1) nextTocUrl 型：三页，第三页的「下一页」指回第一页（模拟站点写死的环）
	pages := []string{
		`<div id="toc"><a href="/chapter/1">第一章</a><a href="/chapter/2">第二章</a></div><a class="next" href="/toc/2">下一页</a>`,
		`<div id="toc"><a href="/chapter/3">第三章</a><a href="/chapter/4">第四章</a></div><a class="next" href="/toc/3">下一页</a>`,
		`<div id="toc"><a href="/chapter/5">第五章</a><a href="/chapter/6">第六章</a></div><a class="next" href="/toc/1">下一页</a>`,
	}
	for i, body := range pages {
		n := i + 1
		mux.HandleFunc(fmt.Sprintf("/toc/%d", n), func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprintf(w, `<html><body>%s</body></html>`, body)
		})
	}

	// 2) 页码模板型：/tocp/1、/tocp/2 有章节，/tocp/3 起为空
	for n := 1; n <= 4; n++ {
		n := n
		mux.HandleFunc(fmt.Sprintf("/tocp/%d", n), func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			if n > 2 {
				fmt.Fprintf(w, `<html><body><div id="toc"></div></body></html>`)
				return
			}
			fmt.Fprintf(w, `<html><body><div id="toc">
				<a href="/chapter/%d">模板第%d章</a>
			</div></body></html>`, n, n)
		})
	}

	// 3) 正文分页：/ch/1 的正文有「下一页」指向 /ch/2
	mux.HandleFunc("/ch/1", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprintf(w, `<html><body><div id="content">上半段。</div><a class="next" href="/ch/2">下一页</a></body></html>`)
	})
	mux.HandleFunc("/ch/2", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprintf(w, `<html><body><div id="content">下半段。</div></body></html>`)
	})

	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestTocFollowsNextTocURL(t *testing.T) {
	srv := pagedSite(t)
	raw := fmt.Sprintf(`{
		"bookSourceName":"分页站","bookSourceUrl":"%s",
		"ruleToc":{
			"chapterList":"@css:#toc a","chapterName":"@text","chapterUrl":"@href",
			"nextTocUrl":"@css:a.next@href"
		},
		"ruleContent":{"content":"@css:#content@text"}
	}`, srv.URL)
	src, err := ParseEntry(json.RawMessage(raw))
	if err != nil {
		t.Fatalf("解析书源失败: %v", err)
	}

	chapters, err := NewEngine().Toc(context.Background(), &src, srv.URL+"/toc/1")
	if err != nil {
		t.Fatalf("抓目录失败: %v", err)
	}
	if len(chapters) != 6 {
		t.Fatalf("应当拿到 3 页共 6 章，实际 %d 章: %+v", len(chapters), chapters)
	}
	// 第三页的 next 指回第一页，必须被 visited 挡住，不能无限翻
	if chapters[0].URL != srv.URL+"/chapter/1" {
		t.Errorf("首章地址不对: %s", chapters[0].URL)
	}
	if chapters[5].Name != "第六章" {
		t.Errorf("末章书名不对: %s", chapters[5].Name)
	}
}

func TestTocPageTemplate(t *testing.T) {
	srv := pagedSite(t)
	// tocUrl 本身带 {{page}}，且没有 nextTocUrl：走页码递增路径
	raw := fmt.Sprintf(`{
		"bookSourceName":"模板站","bookSourceUrl":"%s",
		"ruleToc":{"chapterList":"@css:#toc a","chapterName":"@text","chapterUrl":"@href"},
		"ruleContent":{"content":"@css:#content@text"}
	}`, srv.URL)
	src, err := ParseEntry(json.RawMessage(raw))
	if err != nil {
		t.Fatalf("解析书源失败: %v", err)
	}

	chapters, err := NewEngine().Toc(context.Background(), &src, srv.URL+"/tocp/{{page}}")
	if err != nil {
		t.Fatalf("抓目录失败: %v", err)
	}
	// 只有 1、2 两页有章节，第 3 页为空即停
	if len(chapters) != 2 {
		t.Fatalf("应当拿到 2 章，实际 %d 章: %+v", len(chapters), chapters)
	}
}

func TestContentFollowsNextContentURL(t *testing.T) {
	srv := pagedSite(t)
	raw := fmt.Sprintf(`{
		"bookSourceName":"正文分页站","bookSourceUrl":"%s",
		"ruleToc":{"chapterList":"@css:#toc a","chapterName":"@text","chapterUrl":"@href"},
		"ruleContent":{"content":"@css:#content@text","nextContentUrl":"@css:a.next@href"}
	}`, srv.URL)
	src, err := ParseEntry(json.RawMessage(raw))
	if err != nil {
		t.Fatalf("解析书源失败: %v", err)
	}

	got, err := NewEngine().Content(context.Background(), &src, srv.URL+"/ch/1")
	if err != nil {
		t.Fatalf("抓正文失败: %v", err)
	}
	if want := "上半段。\n下半段。"; got != want {
		t.Fatalf("两页正文应当拼成一段:\n期望 %q\n实际 %q", want, got)
	}
}
