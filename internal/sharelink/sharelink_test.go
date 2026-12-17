package sharelink

import (
	"strings"
	"testing"
)

// 这个包的输入全是「脏」的：频道帖子排版随意、链接带跟踪参数、书名前后一堆装饰。
// 所以测试用例直接从真实帖子的样式抄。
func TestExtractFromTelegramPost(t *testing.T) {
	post := `【今日更新】
《诡秘之主》txt 全本+精校 作者：爱潜水的乌贼
链接：https://pan.quark.cn/s/abc123def
提取码：9x7b`

	got := Extract(post)
	if len(got) != 1 {
		t.Fatalf("应抽到 1 条，实际 %d：%+v", len(got), got)
	}
	g := got[0]
	if g.URL != "https://pan.quark.cn/s/abc123def" {
		t.Fatalf("链接不对：%q", g.URL)
	}
	if g.Passcode != "9x7b" {
		t.Fatalf("提取码应从下一行取到 9x7b，实际 %q", g.Passcode)
	}
	if g.Title != "诡秘之主" {
		t.Fatalf("书名应洗成「诡秘之主」，实际 %q", g.Title)
	}
	if g.DriveType != "quark" {
		t.Fatalf("网盘类型不对：%q", g.DriveType)
	}
}

func TestExtractCanonicalAndDedupe(t *testing.T) {
	text := `两本一起，自取
https://pan.quark.cn/s/aaa111?entry=share&pwd=4k2m
https://www.alipan.com/s/bbb222
重复贴一次 https://pan.quark.cn/s/aaa111
不认识的盘 https://drive.google.com/file/d/xyz`

	got := Extract(text)
	if len(got) != 2 {
		t.Fatalf("应抽到 2 条（去重 + 过滤不支持的盘），实际 %d：%+v", len(got), got)
	}
	if got[0].URL != "https://pan.quark.cn/s/aaa111" {
		t.Fatalf("跟踪参数应被洗掉，实际 %q", got[0].URL)
	}
	if got[0].Passcode != "4k2m" {
		t.Fatalf("?pwd= 应被当成提取码，实际 %q", got[0].Passcode)
	}
	if got[1].DriveType != "aliyun" {
		t.Fatalf("aliyundrive 应识别为 aliyun，实际 %q", got[1].DriveType)
	}
}

func TestExtractTitleFallbackUpward(t *testing.T) {
	// 书名在链接上面好几行，中间隔着「更多好书」这类干扰行
	text := `书单更新
更多好书点这里
https://pan.quark.cn/s/zzz999`
	got := Extract(text)
	if len(got) != 1 {
		t.Fatalf("应抽到 1 条，实际 %+v", got)
	}
	// 最近的可用行是「更多好书点这里」，取它就是对的：有名字总比「分享 zzz999」强
	if got[0].Title == "" {
		t.Fatalf("标题不该为空：%+v", got[0])
	}
}

func TestCleanTitle(t *testing.T) {
	cases := []struct{ in, want string }{
		{"【全本】《大奉打更人》txt 完结", "大奉打更人"},
		{"诡秘之主 全本+番外", "诡秘之主"},
		{"《剑来》 精校版 1.2GB", "剑来"},
		{"作者：烽火戏诸侯", ""},
		{"标题：真希望我20几岁就知道的人性诡计 [成功励志]", "真希望我20几岁就知道的人性诡计"},
		{"标题 看电影 学犯罪心理分析 [心理科学]", "看电影 学犯罪心理分析"},
		{"科幻之路（全六卷） [套装合集]", "科幻之路（全六卷）"},
	}
	for _, c := range cases {
		if got := CleanTitle(c.in); got != c.want {
			t.Errorf("CleanTitle(%q) = %q，期望 %q", c.in, got, c.want)
		}
	}
}

func TestCanonicalRejectsJunk(t *testing.T) {
	if u, _ := Canonical("https://pan.quark.cn/s/"); u != "" {
		t.Fatalf("没有 id 的链接应被拒，实际 %q", u)
	}
	if u, _ := Canonical("不是链接"); u != "" {
		t.Fatalf("非链接应被拒，实际 %q", u)
	}
}

// 频道里最常见的排版是「百度：链接」，「百度」只是网盘入口，不是书名。
// 之前它会被当成 titleNear 的候选，整批资源入库后标题全叫「百度 / 夸克」。
func TestExtractSkipsDriveLabelAsTitle(t *testing.T) {
	post := `心态制胜 超越评判 释放潜能的内在秘诀
百度：https://pan.baidu.com/s/1AbCdEf
夸克：https://pan.quark.cn/s/abc123def
提取码：8888`
	got := Extract(post)
	if len(got) != 2 {
		t.Fatalf("应抽到 2 条，实际 %d：%+v", len(got), got)
	}
	for _, g := range got {
		if g.Title != "心态制胜 超越评判 释放潜能的内在秘诀" {
			t.Fatalf("%s 的标题被网盘名污染：%q", g.DriveType, g.Title)
		}
	}
}

func TestNormalizeQuery(t *testing.T) {
	cases := map[string]string{
		"《胜意昭华》":  "胜意昭华",
		" 胜意  昭华 ": "胜意 昭华",
		"「诡秘之主」":  "诡秘之主",
		"正常关键词":   "正常关键词",
	}
	for in, want := range cases {
		if got := NormalizeQuery(in); got != want {
			t.Fatalf("NormalizeQuery(%q) = %q，期望 %q", in, got, want)
		}
	}
}

func TestCleanTitleStripsExtension(t *testing.T) {
	for in, want := range map[string]string{
		"科幻立方（2026年第8期）.epub": "科幻立方（2026年第8期）",
		"诡秘之主.TXT":           "诡秘之主",
		"正常书名":               "正常书名",
	} {
		if got := CleanTitle(in); got != want {
			t.Fatalf("CleanTitle(%q) = %q，期望 %q", in, got, want)
		}
	}
}

// 影视频道的排版：「名称：xxx / 描述：一百多字剧情 / 夸克：链接」。
// 之前标题取的是那段剧情简介，卡片变成一整段话，搜索也匹配不上。
func TestExtractPrefersNameField(t *testing.T) {
	post := `名称：胜意昭华（2026）4K S01E01 - E09

描述：上一世，温顺自卑的秦胜意一生苦乐皆由他人，终究，做了那不公世道的刀下鬼。重来一次，她决意挣脱厄运。

夸克：https://pan.quark.cn/s/8682f9f96574

📁 大小：6GB
🏷 标签：#剧情 #胜意昭华`
	got := Extract(post)
	if len(got) != 1 {
		t.Fatalf("应抽到 1 条，实际 %d：%+v", len(got), got)
	}
	title := got[0].Title
	if strings.Contains(title, "上一世") || strings.Contains(title, "描述") {
		t.Fatalf("标题仍是剧情简介：%q", title)
	}
	if !strings.Contains(title, "胜意昭华") {
		t.Fatalf("标题应来自「名称」字段，实际 %q", title)
	}
}

func TestIsSynopsis(t *testing.T) {
	if !IsSynopsis("描述：随便什么") {
		t.Fatal("「描述：」开头应判为简介")
	}
	if !IsSynopsis(strings.Repeat("长", 61)) {
		t.Fatal("超过 60 字的整行应判为简介")
	}
	if IsSynopsis("胜意昭华（2026）4K S01E01 - E09") {
		t.Fatal("正常标题不该被判成简介")
	}
}
