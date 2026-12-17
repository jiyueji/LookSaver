// 规则求值器：把 Legado 的规则表达式落到真实 HTML / JSON 上。
//
// 规则语法（L1 支持的部分）：
//
//	@css:.book-item!0@text      选择器 + 取值后缀
//	@xpath://div[@id="list"]/a
//	@json:$.data.books[*].name
//	a@href || b@href            多个候选取第一个有值的
//	a@text && b@text            结果按序拼接
//	x@text##作者：##            ## 之后是正则清洗
//	@css:li!1                   下标，!-1 表示倒数第一个
//
// 不支持 @js: / <js> / {{表达式}}——这类规则在静态评级阶段就被标成 needs_js，
// 由 L2（内嵌 JS 引擎）处理，这里遇到直接返回空值。
package legado

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/andybalholm/cascadia"
	"github.com/antchfx/htmlquery"
	"github.com/antchfx/xpath"
	"golang.org/x/net/html"
)

// Doc 是一次抓取结果的解析上下文，HTML 与 JSON 两套视图按需构建。
type Doc struct {
	Raw    []byte
	Base   string // 站点基准地址，用来把相对链接补全
	root   *html.Node
	json   any
	isJSON bool
	parsed bool
	// JS 非空时，规则里的 @js: / <js> / {{表达式}} 会被真正执行（L2）。
	// 引擎在抓取后统一注入；纯离线解析（导入阶段）保持 nil，只做静态评级。
	JS *JSRunner
}

// NewDoc 嗅探内容形态：以 { 或 [ 开头的当 JSON，其余当 HTML。
func NewDoc(raw []byte) *Doc {
	d := &Doc{Raw: raw}
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}))
	if len(trimmed) > 0 && (trimmed[0] == '{' || trimmed[0] == '[') {
		d.isJSON = true
	}

	// Legado 的默认取值是 HTML，但不少站点返回 JSON 接口；两边都尝试一次代价不高。
	d.root, _ = html.Parse(bytes.NewReader(raw))
	return d
}

// NewDocWithJS 建一个能执行 JS 规则的文档上下文。
func NewDocWithJS(raw []byte, base string, runner *JSRunner) *Doc {
	d := NewDoc(raw)
	d.Base = base
	if runner != nil {
		runner.Base = base
		d.JS = runner
	}
	return d
}

// IsJSON 报告内容是否按 JSON 解析。
func (d *Doc) IsJSON() bool { return d.isJSON }

// Eval 在整篇文档上求值，返回全部匹配结果。
func (d *Doc) Eval(rule string) []string {
	if strings.TrimSpace(rule) == "" {
		return nil
	}
	start := []node{{doc: d}}
	return d.evalOn(start, rule)
}

// EvalOn 在给定节点集合上求值，用于 bookList 之后的子规则。
func (d *Doc) EvalOn(nodes []node, rule string) []string {
	if strings.TrimSpace(rule) == "" {
		return nil
	}
	return d.evalOn(nodes, rule)
}

// SelectNodes 只做选择、不做取值，用来拿 bookList / chapterList。
func (d *Doc) SelectNodes(rule string) []node {
	return d.evalNodes([]node{{doc: d}}, rule)
}

// evalNodes 按 || 回退逐个尝试，返回第一个有命中的选择器结果（不带取值）。
func (d *Doc) evalNodes(cur []node, raw string) []node {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	e := parseExpr(raw)
	for _, alt := range e.alts {
		nodes, _ := d.evalSelector(cur, strings.TrimSpace(alt))
		if len(nodes) > 0 {
			return nodes
		}
	}
	return nil
}

// node 是 HTML 节点与 JSON 值的统一表示。
type node struct {
	doc *Doc
	h   *html.Node
	j   any
	js  bool
}

func (n node) str() string {
	switch v := n.j.(type) {
	case nil:
		return ""
	case string:
		return v
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(v)
	default:
		return compactJSON(v)
	}
}

func (d *Doc) jsonRoot() any {
	if d.parsed {
		return d.json
	}
	d.parsed = true
	var v any
	if err := json.Unmarshal(d.Raw, &v); err == nil {
		d.json = v
	}
	return d.json
}

// ---------- 表达式结构 ----------

// expr 是一条完整的规则：候选项（||）+ 正则清洗（##）。
type expr struct {
	alts []string
	re   *regexRule
}

type regexRule struct {
	pattern      string
	repl         string
	hasRepl      bool
	replaceFirst bool // 第三段为 true/1 时只替换第一个匹配
}

func parseExpr(raw string) expr {
	e := expr{}
	base := raw
	if i := strings.Index(raw, "##"); i >= 0 {
		base = raw[:i]
		e.re = parseRegex(raw[i+2:])
	}
	e.alts = splitTop(base, "||")
	return e
}

// parseRegex 解析 ## 之后的部分：pattern[##replacement[##replaceFirst]]
// 第三段是布尔值（Legado 用 toBoolean 解析），不是分组序号。
func parseRegex(s string) *regexRule {
	r := &regexRule{}
	parts := strings.SplitN(s, "##", 3)
	r.pattern = strings.TrimSpace(parts[0])
	if len(parts) >= 2 {
		r.repl = parts[1]
		r.hasRepl = true
	}
	if len(parts) >= 3 {
		switch strings.ToLower(strings.TrimSpace(parts[2])) {
		case "true", "1":
			r.replaceFirst = true
		}
	}
	if r.pattern == "" {
		return nil
	}
	return r
}

// apply 执行清洗。语义按 Legado：`##pattern` 是删除匹配内容，
// `##pattern##replacement` 是替换，第三段为 true 时只替换第一个。
// 想抽分组要显式写 `##pattern##$1`，这一点和部分教程的描述不同，但以源站实际行为为准。
func (r *regexRule) apply(s string) string {
	re, err := regexp.Compile(r.pattern)
	if err != nil {
		return s
	}
	if !r.hasRepl {
		return re.ReplaceAllString(s, "")
	}
	if r.replaceFirst {
		return replaceFirstString(re, s, r.repl)
	}
	return re.ReplaceAllString(s, r.repl)
}

// splitTop 按分隔符切分，跳过 {{ }} 表达式内部。
func splitTop(s, sep string) []string {
	var out []string
	depth := 0
	start := 0
	for i := 0; i+len(sep) <= len(s); i++ {
		if strings.HasPrefix(s[i:], "{{") {
			depth++
			i++
			continue
		}
		if strings.HasPrefix(s[i:], "}}") && depth > 0 {
			depth--
			i++
			continue
		}
		if depth == 0 && strings.HasPrefix(s[i:], sep) {
			out = append(out, s[start:i])
			i += len(sep) - 1
			start = i + 1
		}
	}
	out = append(out, s[start:])
	return out
}

// ---------- 求值 ----------

func (d *Doc) evalOn(cur []node, raw string) []string {
	if vals, handled := d.evalJSRule(cur, raw); handled {
		return vals
	}
	return d.evalOnPlain(cur, raw)
}

// evalJSRule 处理 @js: / <js> / {{}} 三种形态。返回 handled=false 表示「不关 JS 的事」，
// 交给普通选择器求值。
func (d *Doc) evalJSRule(cur []node, raw string) ([]string, bool) {
	if d.JS == nil {
		return nil, false
	}
	kind, code, prefix := jsRuleKind(raw)
	switch kind {
	case "js":
		out, err := d.JS.evalJS(code, strings.Join(d.plainValues(cur, prefix), "\n"))
		if err != nil {
			return nil, true
		}
		return splitLines(out), true

	case "inline":
		result := strings.Join(d.plainValues(cur, prefix), "\n")
		out, err := d.JS.evalJS(code, result)
		if err != nil {
			return nil, true
		}
		return splitLines(out), true

	case "template":
		// `规则##{{表达式}}` 是「把匹配到的内容交给表达式算替换文本」的写法。
		// 拆开处理，避免把表达式当成普通替换串原样写进去。
		if i := strings.Index(raw, "##"); i >= 0 && strings.Contains(raw[i:], "{{") {
			return d.evalTemplateReplace(cur, raw, i), true
		}
		// 其余 {{}} 形态（{{key}} {{page}} {{baseUrl}}）是 URL 拼装，由 expandVars 处理，
		// 不能在这里展开成规则文本，否则选择器会被改坏。
		return nil, false
	}
	return nil, false
}

// plainValues 按普通规则求值（绝不进 JS 分支），供 JS 的 result 取值用。
func (d *Doc) plainValues(cur []node, rule string) []string {
	if strings.TrimSpace(rule) == "" {
		return nil
	}
	return trimEmpty(d.evalOnPlain(cur, rule))
}

// evalTemplateReplace 处理 `head##{{expr}}`：对 head 的每个结果，用表达式算出的文本替换整段。
func (d *Doc) evalTemplateReplace(cur []node, raw string, sep int) []string {
	head := strings.TrimSpace(raw[:sep])
	repl := raw[sep+2:]

	vals := d.plainValues(cur, head)
	if len(vals) == 0 {
		return nil
	}

	out := make([]string, 0, len(vals))
	for _, v := range vals {
		s, err := d.JS.expandTemplate(repl, v)
		if err != nil {
			out = append(out, v)
			continue
		}
		out = append(out, s)
	}
	return trimEmpty(out)
}

// splitLines 把脚本的多行输出还原成多值，与 Legado 的多结果约定一致。
func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	parts := strings.Split(s, "\n")
	return trimEmpty(parts)
}

func (d *Doc) evalOnPlain(cur []node, raw string) []string {
	e := parseExpr(raw)
	for _, alt := range e.alts {
		vals := d.evalAlt(cur, alt)
		vals = trimEmpty(vals)
		if len(vals) > 0 {
			if e.re != nil {
				vals = applyRegexWithBase(vals, e.re, d.Base)
				vals = trimEmpty(vals)
			}
			if len(vals) > 0 {
				return vals
			}
		}
	}
	return nil
}

// evalAlt 处理单个候选，支持用 && 拼接多段。
func (d *Doc) evalAlt(cur []node, alt string) []string {
	segs := splitTop(alt, "&&")
	if len(segs) == 1 {
		return d.evalSeg(cur, strings.TrimSpace(alt))
	}

	// && 拼接：各段结果按位拼接；长度不一致时追加到第一段后面
	var base []string
	for i, seg := range segs {
		vals := d.evalSeg(cur, strings.TrimSpace(seg))
		if i == 0 {
			base = vals
			continue
		}
		if len(base) == 0 {
			base = vals
			continue
		}
		for j := range base {
			if j < len(vals) {
				base[j] += vals[j]
			}
		}
	}
	return base
}

// evalTextTemplate 处理「文本里夹 JSON/选择器占位」的规则，例如米读小说的章节地址：
//
//	https://book.midukanshu.com/book/chapter/segment/master/{$.bookId}_{$.chapterId}.txt?md5={$.content_md5}
//
// 这种单花括号占位在书源里很常见（不是 {{}} 那种 JS 模板）。以前整条规则被当成
// 选择器，一个都匹配不到，目录里每章的地址都是空——目录能显示 295 章，点进去全报正文为空。
func (d *Doc) evalTextTemplate(cur []node, seg string) ([]string, bool) {
	if !strings.Contains(seg, "{") || strings.Contains(seg, "{{") {
		return nil, false
	}
	re := textPlaceholder.FindStringSubmatchIndex(seg)
	if re == nil {
		return nil, false
	}
	out := make([]string, 0, len(cur))
	for _, n := range cur {
		var b strings.Builder
		last := 0
		ok := true
		for _, m := range textPlaceholder.FindAllStringSubmatchIndex(seg, -1) {
			expr := strings.TrimSpace(seg[m[2]:m[3]])
			b.WriteString(seg[last:m[0]])
			val := ""
			switch {
			case strings.HasPrefix(expr, "$"):
				root := n.j
				if root == nil {
					root = d.jsonRoot() // 顶层直接求值（Eval）时没有节点值，退回文档根
				}
				for _, v := range walkJSON(root, expr) {
					val = fmt.Sprint(v)
					break
				}
			case strings.HasPrefix(expr, "@"):
				if vals := d.evalOnPlain([]node{n}, expr); len(vals) > 0 {
					val = vals[0]
				}
			default:
				val = "{" + expr + "}"
			}
			if val == "" {
				ok = false
				break
			}
			b.WriteString(val)
			last = m[1]
		}
		if !ok {
			continue
		}
		b.WriteString(seg[last:])
		out = append(out, b.String())
	}
	return trimEmpty(out), true
}

var textPlaceholder = regexp.MustCompile(`\{([^{}]{1,200})\}`)

// evalSeg 求一段：选择器链 + 取值后缀。
func (d *Doc) evalSeg(cur []node, seg string) []string {
	if seg == "" {
		return nil
	}
	// 文本里夹占位的规则（章节地址最常见）先于选择器处理
	if vals, ok := d.evalTextTemplate(cur, seg); ok {
		return vals
	}
	// 纯取值后缀：@text，或 Legado 里裸写的 text / href（目录规则常见）
	if getter, ok := asGetter(seg); ok {
		return collectValues(cur, getter)
	}
	if getter, ok := asBareGetter(seg); ok {
		return collectValues(cur, getter)
	}

	kind, rest := splitPrefix(seg)

	// CSS / JSON 支持 `@` 链式取值：.bookname@a@href 表示「先选 .bookname，再取里面 a 的 href」。
	// Legado 的默认书源里这种写法非常普遍，只认末尾取值会直接选不到东西。
	if kind == "css" || kind == "json" {
		if steps := splitAtSign(rest); len(steps) > 1 {
			return d.evalChain(cur, kind, steps)
		}
	}

	nodes, getter := d.evalSelector(cur, seg)
	if len(nodes) == 0 {
		return nil
	}
	if getter == nil {
		g := valueGetter{kind: "text"}
		getter = &g
	}
	return collectValues(nodes, *getter)
}

// evalChain 按 `@` 分段求值：第 1 段是选择器，后续段要么是选择器、要么是取值后缀（只能出现在最后）。
func (d *Doc) evalChain(cur []node, kind string, steps []string) []string {
	nodes := cur
	if head := strings.TrimSpace(steps[0]); head != "" {
		nodes = d.selectWithIndex(kind, cur, head)
	}
	if len(nodes) == 0 {
		return nil
	}
	for _, step := range steps[1:] {
		step = strings.TrimSpace(step)
		if step == "" {
			continue
		}
		if g, ok := asGetter("@" + step); ok {
			return collectValues(nodes, g)
		}
		nodes = d.selectWithIndex(kind, nodes, step)
		if len(nodes) == 0 {
			return nil
		}
	}
	return collectValues(nodes, valueGetter{kind: "text"})
}

func splitPrefix(seg string) (kind, rest string) {
	switch {
	case strings.HasPrefix(seg, "@css:"):
		return "css", seg[len("@css:"):]
	case strings.HasPrefix(seg, "@CSS:"):
		return "css", seg[len("@CSS:"):]
	case strings.HasPrefix(seg, "@xpath:"):
		return "xpath", seg[len("@xpath:"):]
	case strings.HasPrefix(seg, "@XPath:"):
		return "xpath", seg[len("@XPath:"):]
	case strings.HasPrefix(seg, "@json:"):
		return "json", seg[len("@json:"):]
	case strings.HasPrefix(seg, "$"):
		return "json", seg
	// Legado 的旧式定位前缀。大量现成书源（尤其「下一页」按钮）都是这种写法：
	//   text.下一页@href     按文本找节点
	//   class.ptm-list-view-cell@a@href
	//   id.content@p@text
	//   tag.h1@text
	case strings.HasPrefix(seg, "text."):
		return "text", seg[len("text."):]
	case strings.HasPrefix(seg, "class."):
		return "css", "." + seg[len("class."):]
	case strings.HasPrefix(seg, "id."):
		return "css", "#" + seg[len("id."):]
	case strings.HasPrefix(seg, "tag."):
		return "css", seg[len("tag."):]
	}
	return "css", seg
}

// splitAtSign 按 @ 切分链式规则，跳过 attr:xxx 里的内容（attr: 本身不含 @，保持简单）。
func splitAtSign(s string) []string {
	if !strings.Contains(s, "@") {
		return []string{s}
	}
	parts := strings.Split(s, "@")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		out = append(out, p)
	}
	return out
}

// selectWithIndex 对一个选择器（可能带 !n 下标）在当前节点集合上求值。
func (d *Doc) selectWithIndex(kind string, cur []node, sel string) []node {
	selA, index, selB := splitIndex(sel)
	selA = strings.TrimSpace(selA)
	selB = strings.TrimSpace(selB)

	out := cur
	if selA != "" {
		out = d.applySelector(kind, cur, selA)
	}
	if index != -999 && len(out) > 0 {
		i := index
		if i < 0 {
			i = len(out) + i
		}
		if i >= 0 && i < len(out) {
			out = []node{out[i]}
		} else {
			out = nil
		}
	}
	if selB != "" && len(out) > 0 {
		out = d.applySelector(kind, out, selB)
	}
	return out
}

// valueGetter 描述取值方式。
type valueGetter struct {
	kind string // text / textNodes / ownText / html / href / src / attr / all
	attr string
}

var getterNames = map[string]bool{
	"text": true, "textNodes": true, "ownText": true, "html": true,
	"href": true, "src": true, "all": true, "content": true,
}

func asGetter(seg string) (valueGetter, bool) {
	if !strings.HasPrefix(seg, "@") {
		return valueGetter{}, false
	}
	body := seg[1:]
	if strings.HasPrefix(body, "attr:") {
		return valueGetter{kind: "attr", attr: strings.TrimSpace(body[5:])}, true
	}
	if strings.HasPrefix(body, "attr-") {
		return valueGetter{kind: "attr", attr: strings.TrimSpace(body[5:])}, true
	}
	switch body {
	case "content":
		return valueGetter{kind: "all"}, true
	}
	if body == "all" {
		return valueGetter{kind: "all"}, true
	}
	if getterNames[body] {
		return valueGetter{kind: body}, true
	}
	return valueGetter{}, false
}

// asBareGetter 识别不带 @ 的裸取值名。Legado 的目录规则里 chapterName 常直接写 text、
// chapterUrl 直接写 href，这类写法在 CSS 里当选择器毫无意义，按取值处理才符合预期。
func asBareGetter(seg string) (valueGetter, bool) {
	if strings.ContainsAny(seg, " .#[:>+~") {
		return valueGetter{}, false
	}
	if getterNames[seg] {
		return valueGetter{kind: seg}, true
	}
	return valueGetter{}, false
}

// evalSelector 拆出前缀与取值后缀，返回匹配到的节点。
func (d *Doc) evalSelector(cur []node, seg string) ([]node, *valueGetter) {
	kind, rest := splitPrefix(seg)

	// 取值后缀可以出现在选择器末尾（@html / @attr:href / @text）
	var getter *valueGetter
	if idx := lastGetterIndex(rest, kind); idx >= 0 {
		if g, ok := asGetter(rest[idx:]); ok {
			getter = &g
			rest = rest[:idx]
		}
	}
	return d.selectWithIndex(kind, cur, rest), getter
}

// splitIndex 拆出选择器里的 !n 下标，返回 前段、下标、后段。
// 没找到合法下标时中间值返回 -999。
func splitIndex(sel string) (string, int, string) {
	for i := 0; i < len(sel); i++ {
		if sel[i] != '!' {
			continue
		}
		j := i + 1
		if j < len(sel) && sel[j] == '-' {
			j++
		}
		start := j
		for j < len(sel) && sel[j] >= '0' && sel[j] <= '9' {
			j++
		}
		if j == start {
			continue
		}
		n, err := strconv.Atoi(sel[i+1 : j])
		if err != nil {
			continue
		}
		return sel[:i], n, sel[j:]
	}
	return sel, -999, ""
}

func (d *Doc) applySelector(kind string, cur []node, sel string) []node {
	var out []node
	for _, n := range cur {
		switch kind {
		case "json":
			out = append(out, d.selectJSON(n, sel)...)
		case "xpath":
			out = append(out, d.selectXPath(n, sel)...)
		case "text":
			out = append(out, d.selectText(n, sel)...)
		default:
			out = append(out, d.selectCSS(n, sel)...)
		}
	}
	return out
}

// selectText 实现 Legado 的 `text.下一页` 语法：按节点文本内容找元素。
//
// 两轮匹配，顺序很重要：
//  1. 先只比「自身直接文本」（ownText），命中 <a>下一页</a> 这种最常见写法，
//     不会误把包着它的外层 div 当成目标（否则取 @href 会拿到空值）；
//  2. 都没有时才退到整体文本，并跳过「后代已经命中」的容器节点。
func (d *Doc) selectText(n node, want string) []node {
	if n.js {
		return nil
	}
	want = strings.TrimSpace(want)
	if want == "" {
		return nil
	}
	root := n.h
	if root == nil {
		root = d.root
	}
	if root == nil {
		return nil
	}

	var all []*html.Node
	var collect func(*html.Node)
	collect = func(x *html.Node) {
		if x.Type == html.ElementNode {
			all = append(all, x)
		}
		for c := x.FirstChild; c != nil; c = c.NextSibling {
			collect(c)
		}
	}
	collect(root)

	out := make([]node, 0, 4)
	for _, x := range all {
		if strings.Contains(CollapseSpace(ownText(x)), want) {
			out = append(out, node{doc: d, h: x})
		}
	}
	if len(out) > 0 {
		return out
	}

	matched := make([]*html.Node, 0, 8)
	for _, x := range all {
		if strings.Contains(textOf(x), want) {
			matched = append(matched, x)
		}
	}
	for _, x := range matched {
		inner := false
		for _, y := range matched {
			if y != x && isDescendant(x, y) {
				inner = true
				break
			}
		}
		if !inner {
			out = append(out, node{doc: d, h: x})
		}
	}
	return out
}

// isDescendant 判断 child 是否在 parent 之下。
func isDescendant(parent, child *html.Node) bool {
	for p := child.Parent; p != nil; p = p.Parent {
		if p == parent {
			return true
		}
	}
	return false
}

func lastGetterIndex(s string, kind string) int {
	// 从右往左找第一个能当作取值后缀的 @
	for i := len(s) - 1; i >= 0; i-- {
		if s[i] != '@' {
			continue
		}
		// xpath 里的 /@href 是属性轴，不是取值后缀
		if kind == "xpath" && i > 0 && s[i-1] == '/' {
			return -1
		}
		if _, ok := asGetter(s[i:]); ok {
			return i
		}
	}
	return -1
}

func (d *Doc) selectCSS(n node, sel string) []node {
	if n.js {
		return nil
	}
	root := n.h
	if root == nil {
		root = d.root
	}
	if root == nil {
		return nil
	}

	// jsoup 风格的扩展选择器 cascadia 不认识，先摘出来自己过滤：
	//   [href~=/[^/]+/\d+.htm]  属性正则
	//   span:contains(作者：)     文本包含
	clean, filter := preprocessSelector(sel)
	if clean == "" {
		clean = "*"
	}
	matcher, err := cascadia.Compile(clean)
	if err != nil {
		return nil
	}
	matched := matcher.MatchAll(root)
	if len(matched) == 0 && root != d.root && root.Parent != nil {
		// 部分规则会从列表项向上找父级，退一步用整篇文档兜底
		matched = matcher.MatchAll(d.root)
	}

	out := make([]node, 0, len(matched))
	for _, m := range matched {
		if !filter.match(m) {
			continue
		}
		out = append(out, node{doc: d, h: m})
	}
	return out
}

// attrRegex 对应 jsoup 的 [attr~=regex]。
type attrRegex struct {
	name string
	re   *regexp.Regexp
}

// selFilter 是从选择器里摘出来的、cascadia 表达不了的条件。
type selFilter struct {
	attrs    []attrRegex
	contains []string
}

func (f selFilter) match(n *html.Node) bool {
	for _, c := range f.attrs {
		if !c.re.MatchString(attr(n, c.name)) {
			return false
		}
	}
	for _, text := range f.contains {
		if !strings.Contains(textOf(n), text) {
			return false
		}
	}
	return true
}

// preprocessSelector 抽出扩展条件，返回可交给 cascadia 的剩余选择器。
func preprocessSelector(sel string) (string, selFilter) {
	var f selFilter
	var out strings.Builder

	for i := 0; i < len(sel); {
		switch {
		case sel[i] == '[':
			end := matchBracket(sel, i)
			if end < 0 {
				out.WriteByte(sel[i])
				i++
				continue
			}
			body := sel[i+1 : end]
			if k := strings.Index(body, "~="); k > 0 {
				if re, err := regexp.Compile(body[k+2:]); err == nil {
					f.attrs = append(f.attrs, attrRegex{name: strings.TrimSpace(body[:k]), re: re})
					i = end + 1
					continue
				}
			}
			out.WriteString(sel[i : end+1])
			i = end + 1

		case strings.HasPrefix(sel[i:], ":contains("):
			start := i + len(":contains(")
			end := matchParen(sel, start)
			if end < 0 {
				out.WriteString(sel[i:])
				return out.String(), f
			}
			f.contains = append(f.contains, unquote(strings.TrimSpace(sel[start:end])))
			i = end + 1
			// ), 后面紧跟的伪类保持原样

		default:
			out.WriteByte(sel[i])
			i++
		}
	}
	return strings.TrimSpace(out.String()), f
}

// matchBracket 找与 s[start]=='[' 配对的 ']'，正则里的 [ ] 会成对出现，深度能正确回零。
func matchBracket(s string, start int) int {
	depth := 0
	for i := start; i < len(s); i++ {
		switch s[i] {
		case '[':
			depth++
		case ']':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

func matchParen(s string, start int) int {
	depth := 1
	for i := start; i < len(s); i++ {
		switch s[i] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

func unquote(s string) string {
	if len(s) >= 2 {
		if (s[0] == '\'' && s[len(s)-1] == '\'') || (s[0] == '"' && s[len(s)-1] == '"') {
			return s[1 : len(s)-1]
		}
	}
	return s
}

func (d *Doc) selectXPath(n node, exprStr string) []node {
	if n.js {
		return nil
	}
	root := n.h
	if root == nil {
		root = d.root
	}
	if root == nil {
		return nil
	}
	expr, err := xpath.Compile(exprStr)
	if err != nil {
		return nil
	}
	nav := htmlquery.CreateXPathNavigator(root)

	// text() / @attr 这类表达式返回的是字符串而不是节点集，Evaluate 能一并处理
	switch val := expr.Evaluate(nav).(type) {
	case string:
		return []node{{doc: d, j: val, js: true}}
	case float64:
		return []node{{doc: d, j: strconv.FormatFloat(val, 'f', -1, 64), js: true}}
	case bool:
		return []node{{doc: d, j: strconv.FormatBool(val), js: true}}
	case *xpath.NodeIterator:
		var out []node
		for val.MoveNext() {
			cn := val.Current()
			if hn, ok := cn.(*htmlquery.NodeNavigator); ok {
				// 属性轴上 Current() 仍指回元素，真正的值在 Value()
				if hn.NodeType() == xpath.AttributeNode {
					if s := hn.Value(); s != "" {
						switch strings.ToLower(hn.LocalName()) {
						case "href", "src", "data-src", "data-original", "content":
							s = d.abs(s)
						}
						out = append(out, node{doc: d, j: s, js: true})
					}
					continue
				}
				h := hn.Current()
				if h != nil && h.Type == html.TextNode {
					out = append(out, node{doc: d, j: h.Data, js: true})
					continue
				}
				out = append(out, node{doc: d, h: h})
				continue
			}
			if s := cn.Value(); s != "" {
				out = append(out, node{doc: d, j: s, js: true})
			}
		}
		return out
	}
	return nil
}

func (d *Doc) selectJSON(n node, path string) []node {
	var root any
	if n.js {
		root = n.j
	} else {
		root = d.jsonRoot()
	}
	if root == nil {
		return nil
	}
	vals := walkJSON(root, path)
	out := make([]node, 0, len(vals))
	for _, v := range vals {
		out = append(out, node{doc: d, j: v, js: true})
	}
	return out
}

// ---------- 取值 ----------

func collectValues(nodes []node, g valueGetter) []string {
	out := make([]string, 0, len(nodes))
	for _, n := range nodes {
		out = append(out, getValue(n, g))
	}
	return out
}

func getValue(n node, g valueGetter) string {
	if n.js {
		switch g.kind {
		case "text", "textNodes", "ownText", "all", "content":
			return n.str()
		case "html":
			return n.str()
		default:
			return n.str()
		}
	}
	h := n.h
	if h == nil {
		return ""
	}
	switch g.kind {
	case "href":
		return n.doc.abs(attr(h, "href"))
	case "src":
		if v := attr(h, "src"); v != "" {
			return n.doc.abs(v)
		}
		if v := attr(h, "data-src"); v != "" {
			return n.doc.abs(v)
		}
		return n.doc.abs(attr(h, "data-original"))
	case "html", "all", "content":
		return innerHTML(h)
	case "attr":
		return attr(h, g.attr)
	case "ownText":
		return ownText(h)
	case "textNodes":
		return rawText(h)
	default:
		return text(h)
	}
}

// abs 把相对地址补成绝对地址；没有基准地址时原样返回。
func (d *Doc) abs(ref string) string {
	ref = strings.TrimSpace(ref)
	if ref == "" || d.Base == "" {
		return ref
	}
	return ResolveURL(d.Base, ref)
}

func attr(n *html.Node, name string) string {
	for _, a := range n.Attr {
		if strings.EqualFold(a.Key, name) {
			return strings.TrimSpace(a.Val)
		}
	}
	return ""
}

// innerHTML 输出节点内部的原始 HTML。
func innerHTML(n *html.Node) string {
	var buf bytes.Buffer
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		_ = html.Render(&buf, c)
	}
	return buf.String()
}

// text 输出块级结构感知的纯文本：br / p / div 边界折成换行。
func text(n *html.Node) string {
	var b strings.Builder
	writeText(n, &b)
	return cleanText(b.String())
}

// textOf 折叠成单行，用于 :contains 判断。
func textOf(n *html.Node) string {
	return CollapseSpace(text(n))
}

func writeText(n *html.Node, b *strings.Builder) {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		switch c.Type {
		case html.TextNode:
			b.WriteString(c.Data)
		case html.ElementNode:
			switch c.Data {
			case "script", "style", "noscript", "iframe":
				continue
			case "br":
				b.WriteString("\n")
			case "p", "div", "li", "tr", "section", "article", "blockquote", "h1", "h2", "h3", "h4", "h5", "h6":
				b.WriteString("\n")
				writeText(c, b)
				b.WriteString("\n")
			default:
				writeText(c, b)
			}
		}
	}
}

// ownText 只取直接文本子节点。
func ownText(n *html.Node) string {
	var b strings.Builder
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.TextNode {
			b.WriteString(c.Data)
		}
	}
	return cleanText(b.String())
}

// rawText 取全部文本节点，保留原样空白。
func rawText(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(x *html.Node) {
		for c := x.FirstChild; c != nil; c = c.NextSibling {
			if c.Type == html.TextNode {
				b.WriteString(c.Data)
			} else if c.Type == html.ElementNode {
				switch c.Data {
				case "script", "style":
				default:
					walk(c)
				}
			}
		}
	}
	walk(n)
	return b.String()
}

// cleanText 折叠空白：行内空格合并，连续空行压成一行。
func cleanText(s string) string {
	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	out := make([]string, 0, len(lines))
	blank := false
	for _, ln := range lines {
		ln = strings.Join(strings.Fields(ln), " ")
		if ln == "" {
			if blank || len(out) == 0 {
				continue
			}
			blank = true
			out = append(out, "")
			continue
		}
		blank = false
		out = append(out, ln)
	}
	for len(out) > 0 && out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	return strings.Join(out, "\n")
}

// CollapseSpace 把多行文本压成一行，搜索结果里的书名作者用它。
func CollapseSpace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func trimEmpty(vals []string) []string {
	out := vals[:0]
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			out = append(out, v)
		}
	}
	return out
}

func applyRegex(vals []string, r *regexRule) []string {
	out := make([]string, 0, len(vals))
	for _, v := range vals {
		out = append(out, r.apply(v))
	}
	return out
}

// applyRegexWithBase 先展开 {{baseUrl}} 再清洗。正文规则里常用它把站点自己的
// 推广前缀（"最新网址：xxx"、"请记住本站域名 xxx"）整段删掉，不展开会一条也匹配不到。
func applyRegexWithBase(vals []string, r *regexRule, base string) []string {
	if base == "" || !strings.Contains(r.pattern, "{{baseUrl}}") {
		return applyRegex(vals, r)
	}
	rule := *r
	rule.pattern = strings.ReplaceAll(rule.pattern, "{{baseUrl}}", regexp.QuoteMeta(base))
	return applyRegex(vals, &rule)
}

func replaceAllString(re *regexp.Regexp, s, repl string) string {
	return re.ReplaceAllString(s, repl)
}

func replaceFirstString(re *regexp.Regexp, s, repl string) string {
	loc := re.FindStringSubmatchIndex(s)
	if loc == nil {
		return s
	}
	return s[:loc[0]] + string(re.ExpandString(nil, repl, s, loc)) + s[loc[1]:]
}

func compactJSON(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err != nil {
		return string(raw)
	}
	return buf.String()
}
