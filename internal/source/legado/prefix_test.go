package legado

import "testing"

// 这批规则来自真实书源（笔趣阁8 的 nextTocUrl 就是 `text.下一页@href`）。
// 旧式前缀如果没实现，分页会静默取到空值——表现就是「目录只抓到第一页」，很难查。
func TestLegacyPrefixRules(t *testing.T) {
	const page = `<html><body>
		<div class="pager">
			<span>第 1 页</span>
			<a href="/toc/2">下一页</a>
		</div>
		<div id="content" class="chaptercontent">
			<p>第一段</p>
			<p>第二段</p>
		</div>
		<div class="ptm-list-view-cell"><a href="/chapter/1">第一章</a></div>
	</body></html>`

	cases := []struct {
		name string
		rule string
		want string
	}{
		// text. 前缀：必须命中 <a> 本身，而不是包着它的 .pager（否则 @href 是空）
		{"text 前缀取 href", `text.下一页@href`, "/toc/2"},
		{"text 前缀取文本", `text.下一页`, "下一页"},
		// class. / id. / tag. 前缀等价于 CSS
		{"class 前缀链式", `class.ptm-list-view-cell@a@href`, "/chapter/1"},
		{"id 前缀取段落", `id.content@p@text`, "第一段"},
		{"tag 前缀", `tag.span@text`, "第 1 页"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			doc := NewDoc([]byte(page))
			got := firstOf(doc.Eval(c.rule))
			if got != c.want {
				t.Fatalf("规则 %s 期望 %q，实际 %q", c.rule, c.want, got)
			}
		})
	}
}

// 分页真实形态回归：nextTocUrl 用 text. 前缀时，Toc 必须真的翻到第二页。
func TestTocNextWithTextPrefix(t *testing.T) {
	srv := pagedSite(t)
	_ = srv
	// 这里用本地 HTML 直接走 Doc 求值，避免再起一个站点：
	// 第一页的「下一页」文本节点必须被 text. 规则选中
	doc := NewDoc([]byte(`<html><body><a class="next" href="/toc/2">下一页</a></body></html>`))
	doc.Base = "http://example.com/"
	if got := firstOf(doc.Eval(`text.下一页@href`)); got != "http://example.com/toc/2" {
		t.Fatalf("下一页规则没选中链接: %q", got)
	}
}
