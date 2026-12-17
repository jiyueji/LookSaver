package media

import (
	"testing"
	"time"
)

const sampleM3U = `#EXTM3U
#EXTINF:-1 tvg-id="cctv1" tvg-logo="https://logo/1.png" group-title="央视",CCTV-1 综合
https://live.example.com/cctv1.m3u8
#EXTINF:-1 tvg-id="hunan" group-title="卫视",湖南卫视
https://live.example.com/hunan.m3u8
#EXTINF:-1,只有名字
https://live.example.com/other.m3u8
`

func TestParseM3U(t *testing.T) {
	list := ParseM3U(sampleM3U)
	if len(list) != 3 {
		t.Fatalf("应解析出 3 个频道，实际 %d", len(list))
	}
	if list[0].ID != "cctv1" || list[0].Name != "CCTV-1 综合" || list[0].Group != "央视" {
		t.Fatalf("第一个频道解析不对：%+v", list[0])
	}
	if list[0].Logo != "https://logo/1.png" {
		t.Fatalf("logo 没解析出来：%+v", list[0])
	}
	// 没有 tvg-id 时退到频道名，节目单才能靠名字对上
	if list[1].ID != "hunan" || list[1].URL == "" {
		t.Fatalf("第二个频道解析不对：%+v", list[1])
	}
	if list[2].Name != "只有名字" {
		t.Fatalf("第三个频道名字不对：%+v", list[2])
	}
}

func TestParseLiveTXT(t *testing.T) {
	raw := `央视频道,#genre#
CCTV-1 综合,http://live.example.com/cctv1.m3u8
CCTV-2,http://a.example.com/cctv2.m3u8#http://b.example.com/cctv2.m3u8
# 这行是注释，跳过
地方频道,#genre#
湖南卫视,http://live.example.com/hunan.m3u8
没有地址的频道,
`
	list := ParseLiveTXT(raw)
	if len(list) != 3 {
		t.Fatalf("应解析出 3 个频道，实际 %d：%+v", len(list), list)
	}
	if list[0].Name != "CCTV-1 综合" || list[0].Group != "央视频道" {
		t.Fatalf("第一个频道不对：%+v", list[0])
	}
	// 多地址只取第一个，否则播放器会拿到一串带 # 的假地址
	if list[1].URL != "http://a.example.com/cctv2.m3u8" {
		t.Fatalf("多地址没取第一个：%+v", list[1])
	}
	if list[2].Group != "地方频道" || list[2].Name != "湖南卫视" {
		t.Fatalf("分组切换后不对：%+v", list[2])
	}
}

func TestParseLivePlaylistDetectsFormat(t *testing.T) {
	// 同一个入口按内容自动判断，用户不需要先选格式
	if got := ParseLivePlaylist(sampleM3U); len(got) != 3 {
		t.Fatalf("M3U 内容应按 M3U 解析，实际 %d 条", len(got))
	}
	txt := "央视,#genre#\nCCTV-1,http://x.example.com/1.m3u8\n"
	if got := ParseLivePlaylist(txt); len(got) != 1 || got[0].Group != "央视" {
		t.Fatalf("TXT 内容应按 TXT 解析，实际 %+v", got)
	}
}

func TestParseXMLTVAndNowNext(t *testing.T) {
	raw := []byte(`<?xml version="1.0"?>
<tv>
  <programme start="20261211200000 +0800" stop="20261211210000 +0800" channel="cctv1">
    <title>新闻联播</title>
  </programme>
  <programme start="20261211210000 +0800" stop="20261211220000 +0800" channel="cctv1">
    <title>焦点访谈</title>
  </programme>
</tv>`)
	epg, err := parseXMLTV(raw)
	if err != nil {
		t.Fatalf("解析失败：%v", err)
	}
	list := epg["cctv1"]
	if len(list) != 2 {
		t.Fatalf("应解析 2 条节目，实际 %d", len(list))
	}
	// 20:30 时应该在播新闻联播、接下来焦点访谈，进度 50%
	at := time.Date(2026, 12, 11, 20, 30, 0, 0, time.FixedZone("CST", 8*3600))
	nn := NowNext(list, at)
	if nn.Now == nil || nn.Now.Title != "新闻联播" {
		t.Fatalf("正在播的节目不对：%+v", nn.Now)
	}
	if nn.Next == nil || nn.Next.Title != "焦点访谈" {
		t.Fatalf("下一个节目不对：%+v", nn.Next)
	}
	if nn.Progress < 0.49 || nn.Progress > 0.51 {
		t.Fatalf("进度算错了：%v", nn.Progress)
	}
}