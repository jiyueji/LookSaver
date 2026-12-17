// Legado 的 JS 规则：@js: 与 <js>...</js>。
//
// 为什么要自己跑一遍脚本：Legado 生态里大量书源靠 JS 拼签名、改 header、
// 解开被混淆的 HTML、或者对搜索结果做二次清洗。不做这一层，这些源只能标
// needs_js 晾着（实测约 1156 条）。
//
// 安全边界：每个脚本一个独立 goja Runtime，3 秒硬中断；只注入纯数据与
// 一组白名单函数（java.ajax/get/post + 编解码工具），不注入 Go 对象、
// 不暴露文件与进程能力。java.ajax 走引擎的 HTTP 客户端，因此同样过 SSRF 守卫。
package legado

import (
	"context"
	"crypto/md5"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/dop251/goja"
)

// jsTimeout 是单条脚本的执行上限。书源里的脚本都是小工具，3 秒够用；
// 超过基本就是死循环或者拿 JS 在算不该算的东西。
const jsTimeout = 3 * time.Second

// jsRequestTimeout 是脚本里一次网络请求的上限。
const jsRequestTimeout = 20 * time.Second

// JSRunner 是执行一条 JS 规则所需的上下文。
type JSRunner struct {
	Ctx    context.Context
	Client *http.Client // 引擎的客户端（带 SSRF 守卫），不允许为 nil
	Src    *Source      // 用来取 header / UA
	Base   string       // 当前文档的地址，脚本里 baseUrl 就是这个
	Key    string       // 搜索关键字（key）
	Page   int          // 页码（page）
	Book   map[string]string
}

// evalJS 跑一段脚本，result 是「上一步规则的结果」（Legado 的 result 变量）。
func (r *JSRunner) evalJS(code, result string) (string, error) {
	if strings.TrimSpace(code) == "" {
		return result, nil
	}

	vm := goja.New()
	vm.SetFieldNameMapper(goja.TagFieldNameMapper("json", true))

	_ = vm.Set("result", result)
	_ = vm.Set("baseUrl", r.Base)
	_ = vm.Set("key", r.Key)
	_ = vm.Set("page", r.Page)
	_ = vm.Set("book", r.bookObject(vm))
	_ = vm.Set("src", r.srcObject(vm))
	_ = vm.Set("cookie", r.cookie())

	java := vm.NewObject()
	_ = java.Set("ajax", r.jsGet)
	_ = java.Set("get", r.jsGet)
	_ = java.Set("post", r.jsPost)
	_ = java.Set("base64Encode", func(s string) string {
		return base64.StdEncoding.EncodeToString([]byte(s))
	})
	_ = java.Set("base64Decode", func(s string) string {
		b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(s))
		if err != nil {
			return ""
		}
		return string(b)
	})
	_ = java.Set("md5Encode", func(s string) string {
		h := md5.Sum([]byte(s))
		return hex.EncodeToString(h[:])
	})
	_ = java.Set("md5Encode16", func(s string) string {
		h := md5.Sum([]byte(s))
		return hex.EncodeToString(h[:])[8:24]
	})
	_ = java.Set("encodeURI", func(s string) string { return encodeURIComponent(s) })
	_ = java.Set("encodeURIComponent", func(s string) string { return encodeURIComponent(s) })
	_ = java.Set("decodeURI", func(s string) string {
		out, err := url.QueryUnescape(s)
		if err != nil {
			return s
		}
		return out
	})
	_ = java.Set("decodeURIComponent", java.Get("decodeURI"))
	_ = java.Set("timeFormat", func(ms int64) string {
		return time.UnixMilli(ms).Format("2006/01/02 15:04")
	})
	_ = java.Set("strToBytes", func(s string) []byte { return []byte(s) })
	_ = java.Set("hexEncodeToString", func(s string) string { return hex.EncodeToString([]byte(s)) })
	_ = java.Set("hexDecodeToString", func(s string) string {
		b, err := hex.DecodeString(strings.TrimSpace(s))
		if err != nil {
			return ""
		}
		return string(b)
	})
	_ = java.Set("log", func(args ...any) {})
	_ = vm.Set("java", java)

	timer := time.AfterFunc(jsTimeout, func() { vm.Interrupt("脚本执行超时") })
	defer timer.Stop()

	val, err := vm.RunString(code)
	if err != nil {
		return "", fmt.Errorf("脚本出错: %w", err)
	}

	// Legado 的脚本两种写法都有：`result = ...`，或者直接把结果当最后一个表达式的值。
	// 先看表达式的值（`result.replace(...)` 这种不改 result 的写法靠它），
	// 再看 result（`if (...) { result = x }` 这种结尾不是表达式的写法靠它）。
	if val != nil && !goja.IsUndefined(val) && !goja.IsNull(val) {
		if s, ok := jsToString(val); ok && s != "" {
			return s, nil
		}
	}
	if v := vm.Get("result"); v != nil && !goja.IsUndefined(v) && !goja.IsNull(v) {
		if s, ok := jsToString(v); ok && s != "" {
			return s, nil
		}
	}
	return "", nil
}

// jsToString 把 JS 值转成字符串。数组按行拼接——Legado 的多值规则就是这么约定的。
func jsToString(v goja.Value) (string, bool) {
	if v == nil {
		return "", false
	}
	switch e := v.Export().(type) {
	case string:
		return e, true
	case []byte:
		return string(e), true
	case []any:
		parts := make([]string, 0, len(e))
		for _, item := range e {
			if s, ok := item.(string); ok {
				parts = append(parts, s)
				continue
			}
			if item == nil {
				continue
			}
			parts = append(parts, fmt.Sprint(item))
		}
		return strings.Join(parts, "\n"), true
	case nil:
		return "", false
	default:
		if b, err := json.Marshal(e); err == nil {
			return string(b), true
		}
		return fmt.Sprint(e), true
	}
}

func (r *JSRunner) bookObject(vm *goja.Runtime) *goja.Object {
	b := vm.NewObject()
	for k, v := range r.Book {
		_ = b.Set(k, v)
	}
	return b
}

func (r *JSRunner) srcObject(vm *goja.Runtime) *goja.Object {
	o := vm.NewObject()
	if r.Src == nil {
		return o
	}
	_ = o.Set("bookSourceUrl", r.Src.URL)
	_ = o.Set("bookSourceName", r.Src.Name)
	_ = o.Set("bookSourceGroup", r.Src.Group)
	return o
}

func (r *JSRunner) cookie() string {
	if r.Src == nil {
		return ""
	}
	for k, v := range r.Src.Header {
		if strings.EqualFold(k, "Cookie") {
			return v
		}
	}
	return ""
}

// jsGet 是 java.ajax 与 java.get。headers 可以传 JSON 字符串，也可以不传。
func (r *JSRunner) jsGet(rawURL string, headers ...string) (string, error) {
	return r.doRequest(http.MethodGet, rawURL, "", headers)
}

// jsPost 是 java.post(url, body, headers)。
func (r *JSRunner) jsPost(rawURL string, body string, headers ...string) (string, error) {
	return r.doRequest(http.MethodPost, rawURL, body, headers)
}

func (r *JSRunner) doRequest(method, rawURL, body string, headers []string) (string, error) {
	if r.Client == nil {
		return "", fmt.Errorf("脚本里发请求需要 HTTP 客户端")
	}
	full := ResolveURL(r.Base, strings.TrimSpace(rawURL))

	ctx := r.Ctx
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, jsRequestTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, method, full, strings.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", uaOf(r.Src))
	if r.Src != nil {
		for k, v := range r.Src.Header {
			if strings.EqualFold(k, "Cookie") {
				req.Header.Set("Cookie", v)
				continue
			}
			req.Header.Set(k, v)
		}
	}
	if len(headers) > 0 && strings.TrimSpace(headers[0]) != "" {
		var extra map[string]string
		if json.Unmarshal([]byte(headers[0]), &extra) == nil {
			for k, v := range extra {
				req.Header.Set(k, v)
			}
		}
	}
	if method == http.MethodPost && req.Header.Get("Content-Type") == "" {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}

	resp, err := r.Client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return "", err
	}
	if resp.StatusCode >= 400 {
		return string(raw), fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return string(raw), nil
}

func uaOf(src *Source) string {
	const fallback = "Mozilla/5.0 (Linux; Android 13) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0 Mobile Safari/537.36"
	if src == nil {
		return fallback
	}
	for k, v := range src.Header {
		if strings.EqualFold(k, "User-Agent") && strings.TrimSpace(v) != "" {
			return v
		}
	}
	return fallback
}

func encodeURIComponent(s string) string {
	return strings.ReplaceAll(url.QueryEscape(s), "+", "%20")
}

// ---------- 规则层的三种 JS 形态 ----------

// jsRuleKind 判断一条规则属于哪种 JS 形态。
func jsRuleKind(raw string) (kind, code, prefix string) {
	trimmed := strings.TrimSpace(raw)
	// @js: 有两种写法：整条规则的前缀，或者接在选择器后面当加工步骤。
	// 后者在真实书源里很常见，比如米读小说：
	//   $.book_id@js:"https://book.midukanshukan.com/book/chapter_list/100/" + result + ".txt"
	// 只认前缀的话整条规则会被当成选择器，静默返回空——书能搜到但「读这本」是灰的。
	if i := strings.Index(trimmed, "@js:"); i >= 0 {
		return "js", strings.TrimSpace(trimmed[i+len("@js:"):]), strings.TrimSpace(trimmed[:i])
	}
	if i := strings.Index(trimmed, "<js>"); i >= 0 {
		if j := strings.Index(trimmed[i:], "</js>"); j >= 0 {
			return "inline", strings.TrimSpace(trimmed[i+4 : i+j]), trimmed[:i]
		}
	}
	if strings.Contains(trimmed, "{{") && strings.Contains(trimmed, "}}") {
		return "template", trimmed, ""
	}
	return "", "", ""
}

// expandTemplate 把规则里的 {{表达式}} 求值。表达式里能用的就是 evalJS 里的那套全局变量
// （result / key / page / baseUrl / java.xxx），够覆盖 `{{java.encodeURI(key)}}` 这类常见写法。
func (r *JSRunner) expandTemplate(rule, result string) (string, error) {
	var b strings.Builder
	rest := rule
	for {
		i := strings.Index(rest, "{{")
		if i < 0 {
			b.WriteString(rest)
			break
		}
		j := strings.Index(rest[i:], "}}")
		if j < 0 {
			b.WriteString(rest)
			break
		}
		b.WriteString(rest[:i])
		expr := strings.TrimSpace(rest[i+2 : i+j])
		out, err := r.evalJS("result = ("+expr+")", result)
		if err != nil {
			return "", err
		}
		b.WriteString(out)
		rest = rest[i+j+2:]
	}
	return b.String(), nil
}
