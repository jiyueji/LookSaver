package legado

import (
	"net/url"
	"strconv"
	"strings"
)

// ResolveURL 把 ref 相对 base 补成绝对地址；无法解析时原样返回 ref。
func ResolveURL(base, ref string) string {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return ""
	}
	low := strings.ToLower(ref)
	if strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://") ||
		strings.HasPrefix(low, "data:") {
		return ref
	}
	b, err := url.Parse(strings.TrimSpace(base))
	if err != nil {
		return ref
	}
	r, err := url.Parse(ref)
	if err != nil {
		return ref
	}
	return b.ResolveReference(r).String()
}

// ---------- 最小 JSONPath ----------
//
// 只覆盖书源里实际会出现的写法：
//
//	$.data.list[*].name
//	$.data.list[0].name
//	$.data['list'][*]['name']
//	$.*.name
//
// 不支持过滤表达式 [?(@.x)]，遇到属 needs_js 范畴，导入阶段会被筛掉。

type jsonStep struct {
	kind string // key / index / all / deep
	key  string
	idx  int
}

// deepCollect 收「递归下降」的结果：$..content 表示当前节点下任意层级里 content 的值。
// 米读小说这类源拿它取正文（响应是 [{"content":"第一段"},{"content":"第二段"}]），
// 以前不支持，整条正文规则就静默返回空。
func deepCollect(v any, key string, out *[]any, depth int) {
	if depth > 32 {
		return
	}
	switch t := v.(type) {
	case map[string]any:
		if key == "*" {
			// $..* 太少见了，按「叶子值」收集，够用就行
			for _, mv := range t {
				switch mv.(type) {
				case map[string]any, []any:
					deepCollect(mv, key, out, depth+1)
				default:
					*out = append(*out, mv)
				}
			}
			return
		}
		if got, ok := t[key]; ok {
			*out = append(*out, got)
		}
		for k, mv := range t {
			if k == key {
				continue // 这一层的已经收了，别再往下重复
			}
			switch mv.(type) {
			case map[string]any, []any:
				deepCollect(mv, key, out, depth+1)
			}
		}
	case []any:
		for _, mv := range t {
			deepCollect(mv, key, out, depth+1)
		}
	}
}

func walkJSON(root any, path string) []any {
	steps := splitJSONPath(path)
	cur := []any{root}
	for _, st := range steps {
		next := make([]any, 0, len(cur))
		for _, v := range cur {
			next = append(next, applyJSONStep(v, st)...)
		}
		if len(next) == 0 {
			return nil
		}
		cur = next
	}
	return cur
}

func applyJSONStep(v any, st jsonStep) []any {
	switch st.kind {
	case "key":
		if m, ok := v.(map[string]any); ok {
			if got, ok := m[st.key]; ok {
				return []any{got}
			}
		}
		return nil
	case "index":
		arr, ok := v.([]any)
		if !ok {
			return nil
		}
		i := st.idx
		if i < 0 {
			i = len(arr) + i
		}
		if i < 0 || i >= len(arr) {
			return nil
		}
		return []any{arr[i]}
	case "all":
		if arr, ok := v.([]any); ok {
			return arr
		}
		if m, ok := v.(map[string]any); ok {
			out := make([]any, 0, len(m))
			for _, mv := range m {
				out = append(out, mv)
			}
			return out
		}
		return nil
	case "deep":
		var out []any
		deepCollect(v, st.key, &out, 0)
		return out
	}
	return nil
}

func splitJSONPath(path string) []jsonStep {
	p := strings.TrimSpace(path)
	p = strings.TrimPrefix(p, "$")
	var steps []jsonStep
	i := 0
	for i < len(p) {
		switch p[i] {
		case '.':
			i++
			if i < len(p) && p[i] == '.' {
				// 递归下降 $..content：在这一层往下任意深度找同名 key
				i++
				start := i
				for i < len(p) && p[i] != '.' && p[i] != '[' {
					i++
				}
				key := strings.TrimSpace(p[start:i])
				if key != "" {
					steps = append(steps, jsonStep{kind: "deep", key: key})
				}
				continue
			}
			start := i
			for i < len(p) && p[i] != '.' && p[i] != '[' {
				i++
			}
			key := strings.TrimSpace(p[start:i])
			if key == "*" {
				steps = append(steps, jsonStep{kind: "all"})
			} else if key != "" {
				steps = append(steps, jsonStep{kind: "key", key: key})
			}
		case '[':
			end := strings.IndexByte(p[i:], ']')
			if end < 0 {
				return steps
			}
			inner := strings.TrimSpace(p[i+1 : i+end])
			i += end + 1
			switch {
			case inner == "*":
				steps = append(steps, jsonStep{kind: "all"})
			case len(inner) >= 2 &&
				((inner[0] == '\'' && inner[len(inner)-1] == '\'') ||
					(inner[0] == '"' && inner[len(inner)-1] == '"')):
				steps = append(steps, jsonStep{kind: "key", key: inner[1 : len(inner)-1]})
			default:
				if n, err := strconv.Atoi(inner); err == nil {
					steps = append(steps, jsonStep{kind: "index", idx: n})
				}
			}
		default:
			start := i
			for i < len(p) && p[i] != '.' && p[i] != '[' {
				i++
			}
			key := strings.TrimSpace(p[start:i])
			if key != "" {
				steps = append(steps, jsonStep{kind: "key", key: key})
			}
		}
	}
	return steps
}
