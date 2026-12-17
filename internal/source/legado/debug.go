// 单源调试：把一次搜索完整地摊开——请求长什么样、站点回了什么、规则解析出几条。
//
// 这是书源老化问题唯一可行的排查手段：用户报告"搜不到"时，先看是站点挂了、
// 还是规则失配，别让引擎背锅。
package legado

import (
	"context"
	"strconv"
	"strings"
	"time"
)

// DebugTrace 是一次调试的完整记录。
type DebugTrace struct {
	Name        string     `json:"name"`
	SiteURL     string     `json:"siteUrl"`
	RequestURL  string     `json:"requestUrl"`
	Method      string     `json:"method"`
	Status      int        `json:"status"`
	BodyBytes   int        `json:"bodyBytes"`   // 实际收到的字节数
	BodyPreview string     `json:"bodyPreview"` // 截断后的原文预览（HTML 或 JSON）
	IsJSON      bool       `json:"isJson"`
	ItemCount   int        `json:"itemCount"` // bookList 命中的节点数（解析前）
	Books       []BookItem `json:"books"`
	Stage       string     `json:"stage"` // ok | empty | parse_miss | http_error | request_error
	Error       string     `json:"error,omitempty"`
	ElapsedMS   int64      `json:"elapsedMs"`
	Keywords    string     `json:"keyword"`
}

// DebugSearch 用真实关键词跑一次搜索，并把中间结果全部带回来。
// 不写库、不缓存，纯诊断。
func (e *Engine) DebugSearch(ctx context.Context, src *Source, keyword string) DebugTrace {
	start := time.Now()
	tr := DebugTrace{Name: src.Name, SiteURL: src.URL, Keywords: keyword}

	spec, err := buildRequest(src, src.SearchURL, keyword, 1)
	if err != nil {
		tr.Stage = "request_error"
		tr.Error = err.Error()
		tr.ElapsedMS = time.Since(start).Milliseconds()
		return tr
	}
	tr.RequestURL = spec.url
	tr.Method = spec.method
	if strings.TrimSpace(src.SearchURL) == "" {
		tr.Stage = "request_error"
		tr.Error = "书源没有 searchUrl，无法从搜索进入"
		tr.ElapsedMS = time.Since(start).Milliseconds()
		return tr
	}

	req, err := e.newRequest(ctx, spec.method, spec.url, spec.body, src, keyword, 1)
	if err != nil {
		tr.Stage = "request_error"
		tr.Error = err.Error()
		tr.ElapsedMS = time.Since(start).Milliseconds()
		return tr
	}

	resp, err := e.Client.Do(req)
	if err != nil {
		tr.Stage = "request_error"
		tr.Error = err.Error()
		tr.ElapsedMS = time.Since(start).Milliseconds()
		return tr
	}
	raw, _, readErr := e.readBody(resp)
	tr.Status = resp.StatusCode
	tr.BodyBytes = len(raw)
	tr.ElapsedMS = time.Since(start).Milliseconds()
	if readErr != nil {
		tr.Stage = "http_error"
		tr.Error = readErr.Error()
		return tr
	}

	doc := e.jsDoc(ctx, raw, src, resp.Request.URL.String(), keyword, 1)
	tr.IsJSON = doc.IsJSON()
	tr.BodyPreview = preview(raw, 6000)

	if rule := src.Rules[GroupSearch]["bookList"]; strings.TrimSpace(rule) != "" {
		tr.ItemCount = len(doc.SelectNodes(rule))
	}
	tr.Books = e.ParseSearchDoc(doc, src)

	switch {
	case len(tr.Books) > 0:
		tr.Stage = "ok"
	case tr.ItemCount == 0:
		tr.Stage = "parse_miss"
		tr.Error = "bookList 规则一个节点都没选中，通常是站点改版或规则写错"
	default:
		tr.Stage = "empty"
		tr.Error = "选中了列表节点，但书名/链接取不出来"
	}
	tr.ElapsedMS = time.Since(start).Milliseconds()
	return tr
}

// preview 截断原文，避免把几 MB 的页面塞进接口返回。
func preview(raw []byte, limit int) string {
	if len(raw) <= limit {
		return string(raw)
	}
	cut := limit
	// 别把 UTF-8 字符切断
	for cut > 0 && cut < len(raw) && raw[cut]&0xC0 == 0x80 {
		cut--
	}
	return string(raw[:cut]) + "\n…（已截断，共 " + strconv.Itoa(len(raw)) + " 字节）"
}
