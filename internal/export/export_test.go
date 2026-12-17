package export

import (
	"archive/zip"
	"bytes"
	"io"
	"strings"
	"testing"
)

func sample() (Book, []Chapter) {
	return Book{Title: "测试书", Author: "某某", Intro: "简介", Source: "某站"},
		[]Chapter{
			{Index: 1, Title: "第一章 开端", Content: "第一段。\n第二段。"},
			{Index: 2, Title: "第二章 <危险> & 符号", Content: "正文"},
		}
}

func TestTXT(t *testing.T) {
	b, chs := sample()
	out := string(TXT(b, chs))
	for _, want := range []string{"测试书", "作者：某某", "来源：某站", "第一章 开端", "　　第一段。", "　　第二段。"} {
		if !strings.Contains(out, want) {
			t.Fatalf("TXT 缺少 %q\n%s", want, out)
		}
	}
	// 段首必须是全角缩进，不能被 trim 掉
	if strings.Contains(out, "\n第一段。") {
		t.Fatal("段落缩进丢了")
	}
}

func TestSafeName(t *testing.T) {
	cases := map[string]string{
		"诡秘之主":         "诡秘之主",
		"a/b\\c:d*e?f": "a_b_c：d＊e？f",
		`书名"带引号"`:      "书名”带引号”",
		"":             "未命名",
		"   ":          "未命名",
	}
	for in, want := range cases {
		if got := SafeName(in); got != want {
			t.Fatalf("SafeName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestEPUBStructure(t *testing.T) {
	b, chs := sample()
	var buf bytes.Buffer
	if err := EPUB(&buf, b, chs); err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	if len(zr.File) == 0 {
		t.Fatal("空包")
	}
	// mimetype 必须是第一个且不压缩，否则大量阅读器直接拒收
	first := zr.File[0]
	if first.Name != "mimetype" {
		t.Fatalf("第一个条目是 %q，必须是 mimetype", first.Name)
	}
	if first.Method != zip.Store {
		t.Fatalf("mimetype 必须 Store，实际 %d", first.Method)
	}
	rc, _ := first.Open()
	data, _ := io.ReadAll(rc)
	_ = rc.Close()
	if string(data) != "application/epub+zip" {
		t.Fatalf("mimetype 内容错: %q", data)
	}

	files := map[string]*zip.File{}
	for _, f := range zr.File {
		files[f.Name] = f
	}
	for _, name := range []string{
		"META-INF/container.xml", "OEBPS/content.opf", "OEBPS/nav.xhtml",
		"OEBPS/toc.ncx", "OEBPS/style.css", "OEBPS/" + ChapterFile(1), "OEBPS/" + ChapterFile(2),
	} {
		if files[name] == nil {
			t.Fatalf("缺文件 %s", name)
		}
	}

	opf := readZip(t, files["OEBPS/content.opf"])
	if !strings.Contains(opf, "<dc:title>测试书</dc:title>") {
		t.Fatalf("opf 缺书名\n%s", opf)
	}
	if !strings.Contains(opf, `idref="c2"`) {
		t.Fatal("opf spine 缺第二章")
	}

	// 标题里的尖括号必须转义，否则 XML 直接坏掉
	chap2 := readZip(t, files["OEBPS/"+ChapterFile(2)])
	if strings.Contains(chap2, "<危险>") || !strings.Contains(chap2, "&lt;危险&gt;") {
		t.Fatalf("章节标题未转义\n%s", chap2)
	}
	n := strings.Count(chap2, "<p>")
	if n != 1 {
		t.Fatalf("第二章应有 1 个段落，实际 %d", n)
	}
}

func readZip(t *testing.T, f *zip.File) string {
	t.Helper()
	rc, err := f.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	b, err := io.ReadAll(rc)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
