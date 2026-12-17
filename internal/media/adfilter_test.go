package media

import (
	"strings"
	"testing"
)

// 一条典型的「正片 + 贴片」playlist：前 5 秒塞了一条 ad0.ts，
// 中间还有一条 1 秒的 /gg/ bumper。
const adPlaylist = `#EXTM3U
#EXT-X-VERSION:3
#EXT-X-TARGETDURATION:6
#EXT-X-MEDIA-SEQUENCE:0
#EXTINF:5.000,
https://cdn.example.com/hls/ad0.ts
#EXTINF:6.000,
https://cdn.example.com/hls/0001.ts
#EXTINF:1.000,
https://cdn.example.com/hls/gg/bumper.ts
#EXTINF:6.000,
https://cdn.example.com/hls/0002.ts
#EXTINF:6.000,
https://cdn.example.com/hls/adams_park_01.ts
#EXT-X-ENDLIST
`

func TestStripAdSegments(t *testing.T) {
	out, dropped := stripAdSegments(adPlaylist)
	if dropped != 2 {
		t.Fatalf("应摘掉 2 条广告，实际 %d 条", dropped)
	}
	for _, bad := range []string{"ad0.ts", "bumper.ts"} {
		if strings.Contains(out, bad) {
			t.Fatalf("广告分段 %s 没被摘掉", bad)
		}
	}
	// 正片必须一条不少，而且 #EXT-X-ENDLIST 要留着（否则被当成直播）
	for _, keep := range []string{"0001.ts", "0002.ts", "adams_park_01.ts", "#EXT-X-ENDLIST"} {
		if !strings.Contains(out, keep) {
			t.Fatalf("正片内容 %s 被误删", keep)
		}
	}
	// 摘掉广告后 #EXTINF 不能多出来：4 条正片 = 4 条 EXTINF
	if n := strings.Count(out, "#EXTINF:"); n != 3 {
		t.Fatalf("EXTINF 数量不对：%d", n)
	}
}

func TestStripAdSegmentsKeepsCleanPlaylist(t *testing.T) {
	src := "#EXTM3U\n#EXTINF:6,\nhttps://a/1.ts\n#EXTINF:6,\nhttps://a/2.ts\n#EXT-X-ENDLIST"
	out, dropped := stripAdSegments(src)
	if dropped != 0 {
		t.Fatalf("干净的清单不该有摘除，实际 %d", dropped)
	}
	if strings.Count(out, "1.ts") != 1 || strings.Count(out, "2.ts") != 1 {
		t.Fatalf("干净清单被改动：%s", out)
	}
}
