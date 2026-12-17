package legado

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// mockSite 造一个结构典型的小说站：搜索页、详情页、目录页、正文页，外加一个 JSON 搜索接口。
func mockSite(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()

	mux.HandleFunc("/search", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		kw := r.Form.Get("q")
		if kw == "" {
			kw = r.Form.Get("keyword")
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		// 故意把真正的书名藏在 <b> 里，外面套一层「《》」，验证正则清洗
		fmt.Fprintf(w, `<html><body><div class="result-list">
			<div class="book"><h3><a href="/book/1">《%s》</a></h3><span class="author">乌贼</span><em class="cnt">123万字</em></div>
			<div class="book"><h3><a href="/book/2">《宿命之环》</a></h3><span class="author">乌贼</span><em class="cnt">45.6万字</em></div>
		</div></body></html>`, kw)
	})

	mux.HandleFunc("/api/search", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":{"books":[
			{"title":"诡秘之主","writer":"乌贼","brief":"克苏鲁","cover":"/img/1.jpg","link":"/book/1"},
			{"title":"宿命之环","writer":"乌贼","brief":"续作","cover":"/img/2.jpg","link":"/book/2"}
		]}}`))
	})

	mux.HandleFunc("/book/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<html><body>
			<h1 class="book-name">诡秘之主</h1>
			<p class="author">作者：乌贼</p>
			<img class="cover" src="/img/1.jpg">
			<div class="intro">这是一个蒸汽与机械的世界。</div>
			<a class="toc-link" href="/toc/1">查看目录</a>
		</body></html>`))
	})

	mux.HandleFunc("/toc/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<html><body><div id="toc">
			<a href="/chapter/1">第一章 绯红</a>
			<a href="/chapter/2">第二章 占卜</a>
		</div></body></html>`))
	})

	mux.HandleFunc("/chapter/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<html><body><div id="content">
			<p>第一段话。</p><p>第二段话。</p><br>结尾
		</div></body></html>`))
	})

	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func htmlSource(base string) *Source {
	raw := fmt.Sprintf(`{
		"bookSourceName":"演示站",
		"bookSourceUrl":"%s",
		"searchUrl":"/search?q={{key}}&page={{page}}",
		"ruleSearch":{
			"bookList":"@css:.result-list .book",
			"name":"@css:h3 a@text##^《|》.*$",
			"author":"@css:.author@text",
			"bookUrl":"@css:h3 a@href",
			"wordCount":"@css:.cnt@text"
		},
		"ruleBookInfo":{
			"name":"@css:h1.book-name@text",
			"author":"@css:p.author@text##作者：##",
			"coverUrl":"@css:img.cover@src",
			"intro":"@css:.intro@text",
			"tocUrl":"@css:a.toc-link@href"
		},
		"ruleToc":{
			"chapterList":"@css:#toc a",
			"chapterName":"@text",
			"chapterUrl":"@href"
		},
		"ruleContent":{"content":"@css:#content@text"}
	}`, base)
	src, err := ParseEntry(json.RawMessage(raw))
	if err != nil {
		panic(err)
	}
	return &src
}

func TestEngineSearchHTML(t *testing.T) {
	srv := mockSite(t)
	src := htmlSource(srv.URL)
	e := NewEngine()

	books, err := e.Search(context.Background(), src, "诡秘之主", 1)
	if err != nil {
		t.Fatalf("搜索失败: %v", err)
	}
	if len(books) != 2 {
		t.Fatalf("应返回 2 本，得到 %d: %+v", len(books), books)
	}
	if books[0].Name != "诡秘之主" {
		t.Fatalf("书名正则清洗失败: %q", books[0].Name)
	}
	if !strings.HasPrefix(books[0].BookURL, srv.URL) {
		t.Fatalf("相对地址没补全: %q", books[0].BookURL)
	}
	if books[0].WordCount != "123万字" {
		t.Fatalf("字数解析失败: %q", books[0].WordCount)
	}
}

func TestEngineSearchPost(t *testing.T) {
	srv := mockSite(t)
	src := htmlSource(srv.URL)
	src.SearchURL = `/search,{"method":"POST","body":"keyword={{key}}"}`
	e := NewEngine()

	books, err := e.Search(context.Background(), src, "宿命之环", 1)
	if err != nil {
		t.Fatalf("POST 搜索失败: %v", err)
	}
	if len(books) != 2 || books[0].Name != "宿命之环" {
		t.Fatalf("POST 表单没带到站点: %+v", books)
	}
}

func TestEngineSearchJSON(t *testing.T) {
	srv := mockSite(t)
	raw := fmt.Sprintf(`{
		"bookSourceName":"演示站-接口",
		"bookSourceUrl":"%s",
		"searchUrl":"/api/search?q={{key}}",
		"ruleSearch":{
			"bookList":"@json:$.data.books[*]",
			"name":"@json:$.title",
			"author":"@json:$.writer",
			"intro":"@json:$.brief",
			"coverUrl":"@json:$.cover",
			"bookUrl":"@json:$.link"
		}
	}`, srv.URL)
	src, err := ParseEntry(json.RawMessage(raw))
	if err != nil {
		t.Fatalf("书源解析失败: %v", err)
	}
	e := NewEngine()
	books, err := e.Search(context.Background(), &src, "诡秘之主", 1)
	if err != nil {
		t.Fatalf("JSON 搜索失败: %v", err)
	}
	if len(books) != 2 || books[1].Name != "宿命之环" {
		t.Fatalf("JSON 规则解析失败: %+v", books)
	}
	if !strings.HasPrefix(books[0].CoverURL, srv.URL) {
		t.Fatalf("JSON 里的相对封面没补全: %q", books[0].CoverURL)
	}
}

func TestEngineDetailChain(t *testing.T) {
	srv := mockSite(t)
	src := htmlSource(srv.URL)
	e := NewEngine()
	ctx := context.Background()

	detail, err := e.BookInfo(ctx, src, srv.URL+"/book/1")
	if err != nil {
		t.Fatalf("详情失败: %v", err)
	}
	if detail.Name != "诡秘之主" || detail.Author != "乌贼" {
		t.Fatalf("详情字段失败: %+v", detail)
	}
	if !strings.HasSuffix(detail.TocURL, "/toc/1") {
		t.Fatalf("目录地址失败: %q", detail.TocURL)
	}

	chapters, err := e.Toc(ctx, src, detail.TocURL)
	if err != nil {
		t.Fatalf("目录失败: %v", err)
	}
	if len(chapters) != 2 || chapters[1].Name != "第二章 占卜" {
		t.Fatalf("目录解析失败: %+v", chapters)
	}

	body, err := e.Content(ctx, src, chapters[0].URL)
	if err != nil {
		t.Fatalf("正文失败: %v", err)
	}
	if !strings.Contains(body, "第一段话。") || !strings.Contains(body, "\n") {
		t.Fatalf("正文段落结构丢了: %q", body)
	}
}

func TestEngineSearchMissingRules(t *testing.T) {
	e := NewEngine()
	src, err := ParseEntry(json.RawMessage(`{"bookSourceName":"空源","bookSourceUrl":"https://x.test"}`))
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if _, err := e.Search(context.Background(), &src, "任意", 1); err == nil {
		t.Fatal("缺 bookList 时应报错")
	}
}
