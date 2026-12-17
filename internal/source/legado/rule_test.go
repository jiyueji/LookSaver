package legado

import "testing"

const demoHTML = `<html><body>
<div id="list">
  <div class="item"><h3><a href="/book/1">诡秘之主</a></h3><span class="author">爱潜水的乌贼</span><em>123万字</em></div>
  <div class="item"><h3><a href="/book/2">宿命之环</a></h3><span class="author">爱潜水的乌贼</span><em>45.6万字</em></div>
</div>
<a class="next" href="/page/2">下一页</a>
</body></html>`

func newDemoDoc() *Doc {
	d := NewDoc([]byte(demoHTML))
	d.Base = "https://demo.test/search?q=abc"
	return d
}

func TestEvalCSS(t *testing.T) {
	d := newDemoDoc()
	if got := d.Eval(`@css:#list .item@text`); len(got) != 2 {
		t.Fatalf("匹配 2 个条目，得到 %d 个: %v", len(got), got)
	}
	if got := firstOf(d.Eval(`@css:.item!0 h3 a@text`)); got != "诡秘之主" {
		t.Fatalf("下标 + 后代选择器失败: %q", got)
	}
	if got := firstOf(d.Eval(`@css:.item!-1 h3 a@text`)); got != "宿命之环" {
		t.Fatalf("负下标失败: %q", got)
	}
}

// 链式取值是真实书源的主流写法：`.bookname@a@href`、`.cover@img@src`。
// 只认末尾 @getter 会把中间那截当选择器，导致整条规则选不到东西。
func TestEvalChainGetter(t *testing.T) {
	d := newDemoDoc()
	if got := firstOf(d.Eval(`.item!0 h3@a@href`)); got != "https://demo.test/book/1" {
		t.Fatalf("链式 @a@href 失败: %q", got)
	}
	if got := firstOf(d.Eval(`.item!1 h3@a@text`)); got != "宿命之环" {
		t.Fatalf("链式 @a@text 失败: %q", got)
	}
	// 链路中断时返回空，而不是把整段当 CSS 硬编译
	if got := d.Eval(`.item!0 h3@table@href`); len(got) != 0 {
		t.Fatalf("不存在的中间节点应返回空，得到 %v", got)
	}
}

// 目录规则里 chapterName 常裸写 text、chapterUrl 裸写 href。
func TestEvalBareGetter(t *testing.T) {
	d := newDemoDoc()
	nodes := d.SelectNodes(`@css:.item h3 a`)
	if len(nodes) != 2 {
		t.Fatalf("预期 2 个节点，得到 %d", len(nodes))
	}
	if got := firstOf(d.EvalOn(nodes, "text")); got != "诡秘之主" {
		t.Fatalf("裸 text 取值失败: %q", got)
	}
	if got := firstOf(d.EvalOn(nodes, "href")); got != "https://demo.test/book/1" {
		t.Fatalf("裸 href 取值失败: %q", got)
	}
}

func TestEvalXPath(t *testing.T) {
	d := newDemoDoc()
	got := d.Eval(`@xpath://div[@id="list"]/div/h3/a/text()`)
	if len(got) != 2 || got[0] != "诡秘之主" {
		t.Fatalf("xpath 文本节点失败: %v", got)
	}
	if got := firstOf(d.Eval(`@xpath://a[@class="next"]/@href`)); got != "https://demo.test/page/2" {
		t.Fatalf("xpath 属性 + 相对地址补全失败: %q", got)
	}
}

func TestEvalJSON(t *testing.T) {
	raw := `{"data":{"list":[
		{"name":"诡秘之主","author":"乌贼","url":"/b/1"},
		{"name":"宿命之环","author":"乌贼","url":"/b/2"}
	]}}`
	d := NewDoc([]byte(raw))
	d.Base = "https://demo.test/api"
	if !d.IsJSON() {
		t.Fatal("应识别为 JSON")
	}
	names := d.Eval(`@json:$.data.list[*].name`)
	if len(names) != 2 || names[0] != "诡秘之主" {
		t.Fatalf("jsonpath 星号失败: %v", names)
	}
	if got := firstOf(d.Eval(`@json:$.data.list[1].name`)); got != "宿命之环" {
		t.Fatalf("jsonpath 下标失败: %q", got)
	}
}

// $..content 是取正文的常见写法（米读小说的正文响应是分段数组），
// 以前把递归下降当普通一层，结果正文静默为空。
func TestEvalJSONRecursiveDescent(t *testing.T) {
	raw := `[{"content":"第一段","keywords":[{"word":"洗衣机"}]},{"content":"第二段"}]`
	d := NewDoc([]byte(raw))
	got := d.Eval(`$..content`)
	if len(got) != 2 || got[0] != "第一段" || got[1] != "第二段" {
		t.Fatalf("递归下降取正文失败: %v", got)
	}
	// 嵌套层级也要能挖到
	raw2 := `{"data":{"list":[{"content":"a"},{"content":"b"}]}}`
	got2 := NewDoc([]byte(raw2)).Eval(`$..content`)
	if len(got2) != 2 || got2[0] != "a" {
		t.Fatalf("递归下降嵌套失败: %v", got2)
	}
}

// 章节地址里夹 {$.字段} 单花括号占位是书源常见写法（米读小说就是）。
// 以前整条规则当成选择器，目录每章地址都是空，读正文必然失败。
func TestEvalTextTemplateURL(t *testing.T) {
	raw := `{"bookId":"7e08","chapterId":"9813","content_md5":"5c20"}`
	d := NewDoc([]byte(raw))
	got := firstOf(d.Eval(`https://book.demo.test/ch/{$.bookId}_{$.chapterId}.txt?md5={$.content_md5}`))
	want := "https://book.demo.test/ch/7e08_9813.txt?md5=5c20"
	if got != want {
		t.Fatalf("占位没展开：想得到 %q，实际 %q", want, got)
	}
	// 取不到的字段不能拼出半截 URL，整条应该没结果
	if got := firstOf(d.Eval(`https://book.demo.test/ch/{$.missing}.txt`)); got != "" {
		t.Fatalf("缺字段时应返回空，实际 %q", got)
	}
}

func TestEvalFallbackAndConcat(t *testing.T) {
	d := newDemoDoc()
	got := firstOf(d.Eval(`@css:.missing@text || @css:.item!0 h3 a@text`))
	if got != "诡秘之主" {
		t.Fatalf("|| 回退失败: %q", got)
	}
	got = firstOf(d.Eval(`@css:.item!0 .author@text && @css:.item!0 h3 a@text`))
	if got != "爱潜水的乌贼诡秘之主" {
		t.Fatalf("&& 拼接失败: %q", got)
	}
}

func TestEvalRegex(t *testing.T) {
	d := newDemoDoc()
	// Legado 语义：## 只写正则 = 删除匹配内容（这是绝大多数正文清洗规则的用法）
	if got := firstOf(d.Eval(`@css:.item!0 em@text##(\d+\.?\d*)`)); got != "万字" {
		t.Fatalf("## 只给正则应为删除匹配: %q", got)
	}
	// 想抽分组要显式写替换模板
	if got := firstOf(d.Eval(`@css:.item!0 em@text##^(\d+).*$##$1`)); got != "123" {
		t.Fatalf("## 显式分组替换失败: %q", got)
	}
	// 剥掉单位：第三段留空即全文替换
	if got := firstOf(d.Eval(`@css:.item!0 em@text##万字##`)); got != "123" {
		t.Fatalf("## 空替换失败: %q", got)
	}
	if got := firstOf(d.Eval(`@css:.item!0 em@text##万##¥##true`)); got != "123¥字" {
		t.Fatalf("## replaceFirst 失败: %q", got)
	}
	if got := firstOf(d.Eval(`@css:.item!0 em@text##123##`)); got != "万字" {
		t.Fatalf("## 指定子串删除失败: %q", got)
	}
}

// 正文清洗规则里的 {{baseUrl}} 必须展开成站点地址，否则广告前缀删不掉。
func TestRegexBaseURL(t *testing.T) {
	d := newDemoDoc()
	d.Base = "https://demo.test/book/1"
	got := firstOf(d.Eval(`@css:.item!0 h3@text##{{baseUrl}}|诡秘`))
	if got != "之主" {
		t.Fatalf("{{baseUrl}} 展开后应删掉前缀，得到 %q", got)
	}
}

// jsoup 扩展选择器：[attr~=regex] 与 :contains()。
func TestEvalExtendedSelector(t *testing.T) {
	d := newDemoDoc()
	got := d.Eval(`@css:a[href~=/book/\d+]`)
	if len(got) != 2 {
		t.Fatalf("属性正则选择器失败: %v", got)
	}
	got = d.Eval(`@css:span:contains(爱潜水)`)
	if len(got) != 2 {
		t.Fatalf(":contains 选择器失败: %v", got)
	}
	if got := firstOf(d.Eval(`@css:span:contains(不存在的字)`)); got != "" {
		t.Fatalf(":contains 不应命中: %q", got)
	}
}

func TestSplitTopSkipsVars(t *testing.T) {
	// || 出现在 {{}} 里不能当回退分隔符切
	parts := splitTop(`a{{x||y}}b||c`, "||")
	if len(parts) != 2 || parts[0] != "a{{x||y}}b" || parts[1] != "c" {
		t.Fatalf("占位符内的 || 被误切: %#v", parts)
	}
}
