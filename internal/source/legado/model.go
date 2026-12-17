// Package legado 负责「阅读」书源 JSON 的解析、归一化与静态评级。
// 它只做静态分析，不发起任何网络请求，因此可以在导入阶段安全地对几千条源批量调用。
package legado

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
)

// 规则组名，与 Legado 的 JSON 字段一致。
const (
	GroupSearch  = "ruleSearch"
	GroupExplore = "ruleExplore"
	GroupBook    = "ruleBookInfo"
	GroupToc     = "ruleToc"
	GroupContent = "ruleContent"
)

// 评级：决定这条源在当前版本能不能跑。
const (
	TierL1 = "l1" // 只用选择器 + 正则
	TierL2 = "l2_js"
	// TierNeedsJS 是 L2 未实现时的存量评级值，现在等价于 l2_js（引擎会执行脚本）。
	// 保留常量是为了兼容老库里已经写入的行，不做数据迁移。
	TierNeedsJS    = "needs_js"
	TierIncomplete = "incomplete" // 关键规则缺失，导入也跑不通
)

// RuleSet 是一组规则：字段名 → 规则表达式。
type RuleSet map[string]string

// Source 是归一化后的书源，字段名对齐收藏宝库内部模型。
type Source struct {
	Name           string
	URL            string
	Group          string
	Type           int
	Enabled        bool
	Comment        string
	SearchURL      string
	ExploreURL     string
	Header         map[string]string
	LoginURL       string
	BookURLPattern string
	Weight         float64

	Rules map[string]RuleSet // 只保留非空的规则组
	Raw   json.RawMessage

	// 解析期发现的问题，导入时回传给用户
	Warnings []string
}

// Analysis 是对一条源的静态体检结果。
type Analysis struct {
	Tier      string
	JSRules   []string // 形如 ruleContent.content
	Missing   []string // 缺失的关键规则
	RuleCount int
	HasSearch bool
	HasToc    bool
}

var groups = []string{GroupSearch, GroupExplore, GroupBook, GroupToc, GroupContent}

// DecodeAll 支持单条对象或数组，容忍 UTF-8 BOM 与首尾空白。
func DecodeAll(data []byte) ([]Source, error) {
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	data = bytes.TrimSpace(data)
	if len(data) == 0 {
		return nil, fmt.Errorf("文件为空")
	}

	var raws []json.RawMessage
	switch data[0] {
	case '[':
		if err := json.Unmarshal(data, &raws); err != nil {
			return nil, fmt.Errorf("不是合法的 JSON 数组: %w", err)
		}
	case '{':
		raws = []json.RawMessage{json.RawMessage(data)}
	default:
		return nil, fmt.Errorf("内容不是 JSON 对象或数组")
	}

	out := make([]Source, 0, len(raws))
	for i, raw := range raws {
		src, err := ParseEntry(raw)
		if err != nil {
			return nil, fmt.Errorf("第 %d 条解析失败: %w", i+1, err)
		}
		out = append(out, src)
	}
	return out, nil
}

// BadEntry 记录批量导入时跳过的一条坏数据，便于回显给用户。
type BadEntry struct {
	Index  int    `json:"index"`
	Name   string `json:"name,omitempty"`
	Reason string `json:"reason"`
}

// DecodeAllTolerant 与 DecodeAll 相同，但单条坏数据不会让整批失败。
// 4000 条的合集里通常总有几条脏数据，不能因此拒绝导入。
func DecodeAllTolerant(data []byte) ([]Source, []BadEntry, error) {
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	data = bytes.TrimSpace(data)
	if len(data) == 0 {
		return nil, nil, fmt.Errorf("文件为空")
	}

	var raws []json.RawMessage
	switch data[0] {
	case '[':
		if err := json.Unmarshal(data, &raws); err != nil {
			return nil, nil, fmt.Errorf("不是合法的 JSON 数组: %w", err)
		}
	case '{':
		raws = []json.RawMessage{json.RawMessage(data)}
	default:
		return nil, nil, fmt.Errorf("内容不是 JSON 对象或数组")
	}

	out := make([]Source, 0, len(raws))
	bad := make([]BadEntry, 0)
	for i, raw := range raws {
		src, err := ParseEntry(raw)
		if err != nil {
			bad = append(bad, BadEntry{Index: i + 1, Name: peekName(raw), Reason: err.Error()})
			continue
		}
		out = append(out, src)
	}
	return out, bad, nil
}

func peekName(raw json.RawMessage) string {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return ""
	}
	return strings.TrimSpace(str(m, "bookSourceName"))
}

// ParseEntry 解析单条书源。字段类型不严格：Legado 里 enabled 可能是 true 也可能是 "true"。
func ParseEntry(raw json.RawMessage) (Source, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return Source{}, err
	}

	s := Source{
		Raw:     raw,
		Name:    strings.TrimSpace(str(m, "bookSourceName")),
		URL:     strings.TrimSpace(str(m, "bookSourceUrl")),
		Group:   strings.TrimSpace(str(m, "bookSourceGroup")),
		Comment: strings.TrimSpace(str(m, "bookSourceComment")),
		Type:    int(num(m, "bookSourceType")),
		Enabled: boolOr(m, "enabled", true),
		Weight:  numOr(m, "weight", 0),

		SearchURL:      strings.TrimSpace(str(m, "searchUrl")),
		ExploreURL:     strings.TrimSpace(str(m, "exploreUrl")),
		LoginURL:       strings.TrimSpace(str(m, "loginUrl")),
		BookURLPattern: strings.TrimSpace(str(m, "bookUrlPattern")),
		Header:         headerMap(m["header"]),
		Rules:          map[string]RuleSet{},
	}

	for _, g := range groups {
		if rs := ruleSet(m[g]); len(rs) > 0 {
			s.Rules[g] = rs
		}
	}

	if s.Name == "" {
		return Source{}, fmt.Errorf("缺少 bookSourceName")
	}
	if s.URL == "" {
		return Source{}, fmt.Errorf("缺少 bookSourceUrl（%s）", s.Name)
	}
	if u, err := url.Parse(s.URL); err != nil || u.Host == "" {
		return Source{}, fmt.Errorf("bookSourceUrl 不是合法地址（%s）", s.Name)
	}
	if s.SearchURL == "" && s.ExploreURL == "" {
		s.Warnings = append(s.Warnings, "没有 searchUrl，也没有 exploreUrl，无法从搜索进入")
	}
	if s.LoginURL != "" {
		s.Warnings = append(s.Warnings, "需要登录，首期不支持交互式登录")
	}
	return s, nil
}

// Analyze 判断这条源在 M1 能不能跑，并给出卡在哪。
func (s Source) Analyze() Analysis {
	a := Analysis{Tier: TierL1}

	for _, g := range groups {
		for field, rule := range s.Rules[g] {
			a.RuleCount++
			if usesJS(rule) {
				a.JSRules = append(a.JSRules, g+"."+field)
			}
		}
	}
	for _, key := range []string{"searchUrl", "exploreUrl", "bookUrlPattern"} {
		val := map[string]string{"searchUrl": s.SearchURL, "exploreUrl": s.ExploreURL, "bookUrlPattern": s.BookURLPattern}[key]
		if usesJS(val) {
			a.JSRules = append(a.JSRules, key)
		}
	}

	// 关键规则：缺了任意一段，整条链路就断
	need := map[string][]string{
		GroupSearch:  {"bookList", "name", "bookUrl"},
		GroupBook:    {"name"},
		GroupToc:     {"chapterList", "chapterName", "chapterUrl"},
		GroupContent: {"content"},
	}
	for _, g := range []string{GroupSearch, GroupBook, GroupToc, GroupContent} {
		rs := s.Rules[g]
		missing := make([]string, 0, len(need[g]))
		for _, field := range need[g] {
			if strings.TrimSpace(rs[field]) == "" {
				missing = append(missing, g+"."+field)
			}
		}
		if len(missing) == len(need[g]) {
			a.Missing = append(a.Missing, g)
		}
	}

	a.HasSearch = strings.TrimSpace(s.Rules[GroupSearch]["bookList"]) != ""
	a.HasToc = strings.TrimSpace(s.Rules[GroupToc]["chapterList"]) != ""

	switch {
	case len(a.Missing) > 0:
		// 关键规则缺了，JS 也救不回来，先判 incomplete
		a.Tier = TierIncomplete
	case len(a.JSRules) > 0:
		a.Tier = TierL2
	default:
		a.Tier = TierL1
	}
	return a
}

// ---------- 内部工具 ----------

// 变量占位符不是 JS：{{key}} {{page}} {{book.name}} {{baseUrl}} {{cookie.xxx}}
var varPlaceholder = []string{"{{key}}", "{{page}}", "{{baseUrl}}", "{{book.", "{{source.", "{{cookie."}

// usesJS 判断规则是否依赖 JS 执行。
func usesJS(rule string) bool {
	if rule == "" {
		return false
	}
	if strings.Contains(rule, "@js:") || strings.Contains(rule, "<js>") || strings.HasPrefix(strings.TrimSpace(rule), "@js") {
		return true
	}
	rest := rule
	for _, v := range varPlaceholder {
		rest = strings.ReplaceAll(rest, v, "")
	}
	return strings.Contains(rest, "{{")
}

func str(m map[string]json.RawMessage, key string) string {
	raw, ok := m[key]
	if !ok || len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	// 有的源把对象/数组塞进这些字段，原样返回紧凑 JSON
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err == nil {
		return buf.String()
	}
	return strings.Trim(string(raw), `"`)
}

func num(m map[string]json.RawMessage, key string) float64 { return numOr(m, key, 0) }

func numOr(m map[string]json.RawMessage, key string, def float64) float64 {
	raw, ok := m[key]
	if !ok {
		return def
	}
	var f float64
	if err := json.Unmarshal(raw, &f); err == nil {
		return f
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		var parsed float64
		if _, err := fmt.Sscanf(strings.TrimSpace(s), "%f", &parsed); err == nil {
			return parsed
		}
	}
	return def
}

func boolOr(m map[string]json.RawMessage, key string, def bool) bool {
	raw, ok := m[key]
	if !ok {
		return def
	}
	var b bool
	if err := json.Unmarshal(raw, &b); err == nil {
		return b
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s == "true" || s == "1"
	}
	return def
}

// header 可能是字符串形式的 JSON，也可能是对象。
func headerMap(raw json.RawMessage) map[string]string {
	out := map[string]string{}
	if len(raw) == 0 || string(raw) == "null" {
		return out
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		if strings.TrimSpace(s) == "" {
			return out
		}
		_ = json.Unmarshal([]byte(s), &out)
		return out
	}
	_ = json.Unmarshal(raw, &out)
	return out
}

// ruleSet 把一组规则统一成 string→string，容忍个别字段是数字或布尔。
func ruleSet(raw json.RawMessage) RuleSet {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil
	}
	out := make(RuleSet, len(m))
	for k, v := range m {
		var s string
		if err := json.Unmarshal(v, &s); err == nil {
			if strings.TrimSpace(s) != "" {
				out[k] = s
			}
			continue
		}
		compact := strings.TrimSpace(string(v))
		if compact != "" && compact != "null" && compact != "{}" {
			out[k] = compact
		}
	}
	return out
}
