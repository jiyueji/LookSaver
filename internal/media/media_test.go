package media

import (
	"strings"
	"testing"

	"github.com/jiyueji/LookSaver/internal/config"
)

// 采集站的 vod_play_url 就是 $$$ 分线路、# 分集、$ 分集名与地址。
// 这几条分隔符解析错了，表现是整部剧只有一集或者一集都点不开。
func TestSplitPlayList(t *testing.T) {
	in := "第01集$https://v.qq.com/a.m3u8#第02集$https://v.qq.com/b.m3u8" +
		"$$$第01集$https://v2.qq.com/a.m3u8"
	got := splitPlayList(in)
	if len(got) != 2 {
		t.Fatalf("线路数 = %d，想要 2", len(got))
	}
	if len(got[0]) != 2 || len(got[1]) != 1 {
		t.Fatalf("集数 = %d/%d，想要 2/1", len(got[0]), len(got[1]))
	}
	if got[0][1].URL != "https://v.qq.com/b.m3u8" {
		t.Errorf("第 2 集地址 = %q", got[0][1].URL)
	}
	if got[0][1].Title != "第02集" {
		t.Errorf("第 2 集标题 = %q", got[0][1].Title)
	}
}

// 没写 http 的、只有集名没地址的，都应该丢掉而不是生成一条点开就 500 的集。
func TestSplitPlayListDropsBadEntries(t *testing.T) {
	got := splitPlayList("#第01集$#第02集$ftp://x/a.m3u8#第03集$https://ok/a.m3u8")
	if len(got) != 1 || len(got[0]) != 1 {
		t.Fatalf("got %+v，想要只剩 1 条可用线路", got)
	}
	if got[0][0].URL != "https://ok/a.m3u8" {
		t.Errorf("留下的地址 = %q", got[0][0].URL)
	}
}

func TestGuessKind(t *testing.T) {
	cases := []struct {
		typ, remarks string
		want         Kind
	}{
		{"综艺", "", KindVariety},
		{"动漫", "", KindAnime},
		{"动画片", "", KindAnime},
		{"动作片", "", KindMovie},
		{"电影", "", KindMovie},
		{"国产剧", "更新至12集", KindTV},
	}
	for _, c := range cases {
		if got := guessKind(c.typ, c.remarks); got != c.want {
			t.Errorf("guessKind(%q,%q) = %q，想要 %q", c.typ, c.remarks, got, c.want)
		}
	}
}

func TestQualityOf(t *testing.T) {
	cases := map[string]string{
		"4K 国语中字": "4K",
		"1080P":   "1080P",
		"更新至12集":  "原画",
		"":        "原画",
	}
	for in, want := range cases {
		if got := qualityOf(in); got != want {
			t.Errorf("qualityOf(%q) = %q，想要 %q", in, got, want)
		}
	}
}

func TestRewriteURIAttrs(t *testing.T) {
	wrap := func(s string) string { return "W(" + s + ")" }
	got := rewriteURIAttrs(`#EXT-X-KEY:METHOD=AES-128,URI="key.bin",IV=0x1`, wrap)
	want := `#EXT-X-KEY:METHOD=AES-128,URI="W(key.bin)",IV=0x1`
	if got != want {
		t.Errorf("got %q\nwant %q", got, want)
	}
}

// 相对路径必须按 playlist 自己的地址解析，否则分段全落到服务自己的路径上。
func TestRewritePlaylistResolvesRelative(t *testing.T) {
	e := &Engine{cfg: &config.Config{}}
	src := strings.Join([]string{
		"#EXTM3U",
		`#EXT-X-KEY:METHOD=AES-128,URI="key.key"`,
		"#EXTINF:4.0,",
		"seg0.ts",
		"#EXTINF:4.0,",
		"https://cdn.example.com/abs/seg1.ts",
	}, "\n")
	out := e.rewritePlaylist(src, "https://cdn.example.com/hls/movie/index.m3u8", "星辰影视")

	if strings.Contains(out, "\nseg0.ts") {
		t.Fatal("相对分段没被改写")
	}
	if strings.Contains(out, `URI="key.key"`) {
		t.Fatal("KEY 的相对地址没被改写")
	}
	for _, want := range []string{
		B64("https://cdn.example.com/hls/movie/seg0.ts"),
		B64("https://cdn.example.com/hls/movie/key.key"),
		B64("https://cdn.example.com/abs/seg1.ts"),
	} {
		if !strings.Contains(out, want) {
			t.Errorf("输出里找不到 %q", want)
		}
	}
	// 每一段都得带 rf，缺了验签就 403（这条以前踩过）
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "/api/v1/play/seg?") && !strings.Contains(line, "&rf=") {
			t.Errorf("分段地址缺 rf：%s", line)
		}
	}
}

// 聚合时不能把同一部的第二条线路当成重复砍掉，否则用户少一条备线。
func TestDedupeEditionsKeepsDifferentLines(t *testing.T) {
	sameURL := "https://a/1.m3u8"
	in := []Edition{
		{Provider: "星辰", Quality: "4K", Carrier: CarrierLive, Episodes: []Episode{{Idx: 1, URL: sameURL}}},
		{Provider: "星辰", Quality: "4K", Carrier: CarrierLive, Episodes: []Episode{{Idx: 1, URL: sameURL}}},
		{Provider: "星辰", Quality: "4K", Carrier: CarrierLive, Episodes: []Episode{{Idx: 1, URL: "https://b/1.m3u8"}}},
	}
	if got := dedupeEditions(in); len(got) != 2 {
		t.Fatalf("去重后 = %d 条，想要 2 条（完全一样的那条才该合并）", len(got))
	}
}

func TestTitleMatch(t *testing.T) {
	if !titleMatch("漫长的季节 全12集 4K修复", "漫长的季节") {
		t.Error("带尾巴的分享标题应该能匹配上同名作品")
	}
	if titleMatch("漫", "漫长的季节") {
		t.Error("太短的标题不该匹配，避免把不相干的东西挂上去")
	}
}

// 签名载荷的字段顺序一旦变了，旧的播放链接会全废，所以钉住格式。
func TestPlayPayloadFormat(t *testing.T) {
	if got := PlayPayload("3fGRgP2BDhAA", 1, 7); got != "manifest|3fGRgP2BDhAA|1|7" {
		t.Errorf("got %q", got)
	}
	if got := audioPayload("3fGRgP2BDhAA", 0, 3); got != "audio|3fGRgP2BDhAA|0|3" {
		t.Errorf("got %q", got)
	}
}
