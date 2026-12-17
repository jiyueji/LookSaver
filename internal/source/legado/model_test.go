package legado

import (
	"encoding/json"
	"testing"
)

const sampleOne = `{
  "bookSourceName": "示例站",
  "bookSourceUrl": "https://www.example-novel.com",
  "bookSourceGroup": "示例",
  "enabled": "true",
  "bookSourceType": "0",
  "searchUrl": "/search?q={{key}}&page={{page}}",
  "header": "{\"User-Agent\":\"Mozilla/5.0\"}",
  "ruleSearch": {"bookList": "@css:.item", "name": "@css:h3@text", "bookUrl": "@css:h3>a@href"},
  "ruleBookInfo": {"name": "@css:h1@text", "tocUrl": "@css:a.toc@href"},
  "ruleToc": {"chapterList": "@css:#list a", "chapterName": "@text", "chapterUrl": "@href"},
  "ruleContent": {"content": "@css:#content@textNodes##<br>"}
}`

func TestParseEntryNormalizesTypes(t *testing.T) {
	srcs, err := DecodeAll([]byte(sampleOne))
	if err != nil {
		t.Fatalf("DecodeAll: %v", err)
	}
	if len(srcs) != 1 {
		t.Fatalf("期望 1 条，得到 %d", len(srcs))
	}
	s := srcs[0]
	if s.Name != "示例站" || s.URL != "https://www.example-novel.com" {
		t.Fatalf("基础字段解析错误: %+v", s)
	}
	if !s.Enabled {
		t.Fatal("enabled=\"true\" 应解析为 true")
	}
	if s.Header["User-Agent"] != "Mozilla/5.0" {
		t.Fatalf("header 字符串未解析: %+v", s.Header)
	}
	if s.Rules[GroupToc]["chapterName"] != "@text" {
		t.Fatalf("目录规则丢失: %+v", s.Rules[GroupToc])
	}
}

func TestAnalyzeTiers(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{"纯选择器", sampleOne, TierL1},
		{"含 JS 标签", `{"bookSourceName":"a","bookSourceUrl":"https://a.com","ruleSearch":{"bookList":"@css:.x","name":"@css:a@text","bookUrl":"<js>result</js>"},"ruleBookInfo":{"name":"@css:h1@text"},"ruleToc":{"chapterList":"@css:a","chapterName":"@text","chapterUrl":"@href"},"ruleContent":{"content":"@css:#c@text"}}`, TierL2},
		{"含 JS 表达式", `{"bookSourceName":"b","bookSourceUrl":"https://b.com","ruleSearch":{"bookList":"@css:.x","name":"@css:a@text","bookUrl":"@css:a@href"},"ruleBookInfo":{"name":"@css:h1@text"},"ruleToc":{"chapterList":"@css:a","chapterName":"@text","chapterUrl":"@href"},"ruleContent":{"content":"@css:#c@text","replaceRegex":"##{{java.encodeURI(result)}}"}}`, TierL2},
		{"变量占位不算 JS", `{"bookSourceName":"c","bookSourceUrl":"https://c.com","searchUrl":"/s?q={{key}}&p={{page}}","ruleSearch":{"bookList":"@css:.x","name":"@css:a@text","bookUrl":"@css:a@href"},"ruleBookInfo":{"name":"@css:h1@text"},"ruleToc":{"chapterList":"@css:a","chapterName":"@text","chapterUrl":"@href"},"ruleContent":{"content":"@css:#c@text"}}`, TierL1},
		{"缺正文规则", `{"bookSourceName":"d","bookSourceUrl":"https://d.com","ruleSearch":{"bookList":"@css:.x","name":"@css:a@text","bookUrl":"@css:a@href"}}`, TierIncomplete},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			srcs, err := DecodeAll([]byte(c.raw))
			if err != nil {
				t.Fatalf("解析失败: %v", err)
			}
			if got := srcs[0].Analyze().Tier; got != c.want {
				t.Fatalf("tier = %s，期望 %s", got, c.want)
			}
		})
	}
}

func TestParseRejectsMissingFields(t *testing.T) {
	for _, raw := range []string{
		`{"bookSourceUrl":"https://x.com"}`,
		`{"bookSourceName":"x"}`,
		`{"bookSourceName":"x","bookSourceUrl":"not a url"}`,
	} {
		if _, err := DecodeAll([]byte(raw)); err == nil {
			t.Fatalf("应当报错: %s", raw)
		}
	}
}

func TestDecodeAllAcceptsBOMAndObject(t *testing.T) {
	data := append([]byte{0xEF, 0xBB, 0xBF}, []byte(sampleOne)...)
	if _, err := DecodeAll(data); err != nil {
		t.Fatalf("带 BOM 的对象应可解析: %v", err)
	}
	var one any
	if err := json.Unmarshal([]byte(sampleOne), &one); err != nil {
		t.Fatal(err)
	}
}
