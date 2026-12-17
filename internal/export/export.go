// 导出：把已抓到的章节拼成 TXT / EPUB。
//
// 这一层只做「结构化数据 → 文件」，不碰网络、不碰数据库，
// 抓取编排交给 api 层，好处是导出格式能单测，EPUB 也能拿去 epubcheck。
package export

import (
	"fmt"
	"html"
	"strings"
)

// Book 是导出需要的书目信息。
type Book struct {
	Title  string
	Author string
	Intro  string
	Source string
}

// Chapter 是一章成稿内容（正文已清洗，段落以 \n 分隔）。
type Chapter struct {
	Index   int
	Title   string
	Content string
}

// SafeName 把书名变成文件名：去掉路径分隔符与 Windows 保留字符。
func SafeName(title string) string {
	rep := strings.NewReplacer(
		"/", "_", "\\", "_", ":", "：", "*", "＊", "?", "？",
		"\"", "”", "<", "《", ">", "》", "|", "｜", "\n", " ", "\r", " ",
	)
	s := strings.TrimSpace(rep.Replace(title))
	if s == "" {
		s = "未命名"
	}
	// NFKC 之外的长度兜底：文件系统一般 255 字节，中文 3 字节
	r := []rune(s)
	if len(r) > 60 {
		s = string(r[:60])
	}
	return s
}

func paragraphs(content string) []string {
	lines := strings.Split(content, "\n")
	out := make([]string, 0, len(lines))
	for _, ln := range lines {
		ln = strings.TrimSpace(ln)
		if ln != "" {
			out = append(out, ln)
		}
	}
	return out
}

// TXT 生成纯文本：标题 + 作者 + 分段正文，兼容大多数阅读器与网盘预览。
func TXT(b Book, chapters []Chapter) []byte {
	var sb strings.Builder
	sb.WriteString(b.Title)
	sb.WriteString("\n")
	if b.Author != "" {
		sb.WriteString("作者：")
		sb.WriteString(b.Author)
		sb.WriteString("\n")
	}
	if b.Source != "" {
		sb.WriteString("来源：")
		sb.WriteString(b.Source)
		sb.WriteString("\n")
	}
	sb.WriteString("\n")
	if b.Intro != "" {
		sb.WriteString(strings.TrimSpace(b.Intro))
		sb.WriteString("\n\n")
	}
	for _, ch := range chapters {
		sb.WriteString(strings.TrimSpace(ch.Title))
		sb.WriteString("\n\n")
		for _, p := range paragraphs(ch.Content) {
			sb.WriteString("　　")
			sb.WriteString(p)
			sb.WriteString("\n")
		}
		sb.WriteString("\n")
	}
	return []byte(sb.String())
}

const epubCSS = `body { margin: 0 5%; line-height: 1.75; }
h1 { font-size: 1.3em; margin: 1.2em 0 0.8em; text-align: center; }
p { text-indent: 2em; margin: 0 0 0.9em; text-align: justify; }
.meta { text-indent: 0; text-align: center; color: #666; font-size: 0.9em; }
.cover { margin: 0; padding: 0; text-align: center; }
.cover img { max-width: 100%; max-height: 100%; }
`

func chapterXHTML(title string, paras []string) string {
	var sb strings.Builder
	sb.WriteString(`<?xml version="1.0" encoding="utf-8"?>
<!DOCTYPE html>
<html xmlns="http://www.w3.org/1999/xhtml" xml:lang="zh-CN" lang="zh-CN">
<head><meta charset="utf-8"/><title>`)
	sb.WriteString(html.EscapeString(title))
	sb.WriteString(`</title><link rel="stylesheet" type="text/css" href="../style.css"/></head>
<body>
<h1>`)
	sb.WriteString(html.EscapeString(title))
	sb.WriteString("</h1>\n")
	for _, p := range paras {
		sb.WriteString("<p>")
		sb.WriteString(html.EscapeString(p))
		sb.WriteString("</p>\n")
	}
	sb.WriteString("</body>\n</html>\n")
	return sb.String()
}

// ChapterFile 返回某章在 EPUB 内的文件名（1 基）。
func ChapterFile(idx int) string {
	return fmt.Sprintf("text/chap_%04d.xhtml", idx)
}
