package legado

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func jsDoc(t *testing.T, html string, runner *JSRunner) *Doc {
	t.Helper()
	if runner.Ctx == nil {
		runner.Ctx = context.Background()
	}
	if runner.Client == nil {
		runner.Client = NewEngine().Client
	}
	return NewDocWithJS([]byte(html), "https://demo.test/book/1", runner)
}

func TestEvalJSPrefix(t *testing.T) {
	d := jsDoc(t, `<html><body><div class="t">书名</div></body></html>`, &JSRunner{Key: "诡秘"})
	got := firstOf(d.Eval(`@js:result = key + "之主"`))
	if got != "诡秘之主" {
		t.Fatalf("想得到 诡秘之主，实际 %q", got)
	}
}

func TestEvalJSInlineTag(t *testing.T) {
	d := jsDoc(t, `<html><body><h1>第一章 起点</h1></body></html>`, &JSRunner{})
	got := firstOf(d.Eval(`@css:h1@text<js>result.replace("起点","终点")</js>`))
	if got != "第一章 终点" {
		t.Fatalf("想得到 第一章 终点，实际 %q", got)
	}
}

func TestEvalJSTemplateReplace(t *testing.T) {
	d := jsDoc(t, `<html><body><div class="t">书名 A</div></body></html>`, &JSRunner{})
	got := firstOf(d.Eval(`@css:.t@text##{{java.encodeURI(result)}}`))
	if got != "%E4%B9%A6%E5%90%8D%20A" {
		t.Fatalf("encodeURI 结果不对：%q", got)
	}
}

func TestEvalJSAjax(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/sign" {
			http.NotFound(w, r)
			return
		}
		fmt.Fprintf(w, `{"sign":"abc123","name":%q}`, r.URL.Query().Get("k"))
	}))
	defer srv.Close()

	d := NewDocWithJS([]byte(`<html></html>`), srv.URL, &JSRunner{Ctx: context.Background(), Key: "斗破", Client: NewEngine().Client})

	rule := `@js:var r = JSON.parse(java.ajax(baseUrl + "/api/sign?k=" + java.encodeURI(key))); result = r.name + "|" + r.sign`
	got := firstOf(d.Eval(rule))
	if got != "斗破|abc123" {
		t.Fatalf("ajax 结果不对：%q", got)
	}
}

func TestEvalJSRuntimeErrorFallsBack(t *testing.T) {
	d := jsDoc(t, `<html><body><div class="t">正文</div></body></html>`, &JSRunner{})
	// 脚本故意写错：不能把整个解析搞崩，返回空就算这一条取不到
	if got := firstOf(d.Eval(`@js:this_is_not_defined()`)); got != "" {
		t.Fatalf("出错的脚本应该返回空，实际 %q", got)
	}
}

func TestEvalJSArrayAsMultiValue(t *testing.T) {
	d := jsDoc(t, `<html></html>`, &JSRunner{})
	got := d.Eval(`@js:result = ["a","b","c"]`)
	if len(got) != 3 || got[0] != "a" || got[2] != "c" {
		t.Fatalf("数组应该拆成多值，实际 %v", got)
	}
}

// 选择器后面接 @js:（不是前缀）是真实书源里的常见写法，米读小说就用它拼 bookUrl。
// 以前只认前缀，整条规则被当成选择器跑，静默返回空 —— 书能搜到但读不了。
func TestEvalJSSuffixAfterSelector(t *testing.T) {
	body := []byte(`{"data":[{"book_id":"7e08abbcadb56bf0408e8935b76cb66e","title":"红楼"}]}`)
	d := NewDocWithJS(body, "https://demo.test/search", &JSRunner{Ctx: context.Background(), Client: NewEngine().Client})

	got := firstOf(d.Eval(`$.data[0].book_id@js:"https://book.demo.test/book/chapter_list/100/" + result + ".txt"`))
	if want := "https://book.demo.test/book/chapter_list/100/7e08abbcadb56bf0408e8935b76cb66e.txt"; got != want {
		t.Fatalf("bookUrl 拼接不对：想得到 %q，实际 %q", want, got)
	}
	if got := firstOf(d.Eval(`$.data[0].title@js:"《" + result + "》"`)); got != "《红楼》" {
		t.Fatalf("书名加工不对：%q", got)
	}
}

// 端到端：Engine.Search 抓到页面后，字段规则里的 <js> 必须真的被执行。
func TestEngineSearchWithJSRule(t *testing.T) {
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/search" {
			http.NotFound(w, r)
			return
		}
		fmt.Fprintf(w, `<html><body>
			<div class="item"><h3>%s 最新章节</h3><a class="b" href="/book/1">开始阅读</a></div>
			<div class="item"><h3>宿命之环 最新章节</h3><a class="b" href="/book/2">开始阅读</a></div>
		</body></html>`, r.URL.Query().Get("q"))
	}))
	defer site.Close()

	src := &Source{
		Name:      "本地假站",
		URL:       site.URL,
		SearchURL: site.URL + "/search?q={{key}}",
		Rules: map[string]RuleSet{
			GroupSearch: {
				"bookList": `@css:.item`,
				"name":     `@css:h3@text<js>result.replace(" 最新章节","")</js>`,
				"bookUrl":  `@css:a.b@href`,
			},
		},
	}

	books, err := NewEngine().Search(context.Background(), src, "诡秘之主", 1)
	if err != nil {
		t.Fatalf("搜索失败：%v", err)
	}
	if len(books) != 2 {
		t.Fatalf("应该解析出 2 本，实际 %d：%+v", len(books), books)
	}
	if books[0].Name != "诡秘之主" {
		t.Fatalf("书名应该由脚本去掉后缀，实际 %q", books[0].Name)
	}
	if books[0].BookURL != site.URL+"/book/1" {
		t.Fatalf("相对链接没补全：%q", books[0].BookURL)
	}
}
