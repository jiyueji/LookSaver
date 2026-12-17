package plimport

import "testing"

func TestParseNeteasePlaylist(t *testing.T) {
	text := `{"playlist":{"name":"夜里开车听","trackCount":2,"tracks":[
	  {"name":"晴天","ar":[{"name":"周杰伦"}],"al":{"name":"叶惠美"},"dt":269000},
	  {"name":"稻香","ar":[{"name":"周杰伦"}],"al":{"name":"魔杰座"},"dt":223000}
	]}}`
	res, skips, err := Parse(text)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if len(skips) != 0 {
		t.Fatalf("不该有 skip: %+v", skips)
	}
	if res.Name != "夜里开车听" || res.Source != "netease" {
		t.Fatalf("名字/来源不对: %+v", res)
	}
	if len(res.Tracks) != 2 {
		t.Fatalf("曲目数 %d", len(res.Tracks))
	}
	if res.Tracks[0].Title != "晴天" || res.Tracks[0].Artist != "周杰伦" {
		t.Fatalf("第一首不对: %+v", res.Tracks[0])
	}
	if res.Tracks[0].Duration != 269 { // 毫秒要换成秒
		t.Fatalf("时长 %d", res.Tracks[0].Duration)
	}
	if res.Tracks[0].Album != "叶惠美" {
		t.Fatalf("专辑 %q", res.Tracks[0].Album)
	}
}

func TestParseBilibiliFav(t *testing.T) {
	text := `{"code":0,"data":{"info":{"title":"我的收藏夹"},"medias":[
	  {"title":"[4K] 城市夜景","upper":{"name":"某UP"},"duration":612},
	  {"title":"钢琴串烧","upper":{"name":"另一个UP"},"duration":3600}
	]}}`
	res, _, err := Parse(text)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if res.Source != "bilibili" || res.Name != "我的收藏夹" {
		t.Fatalf("%+v", res)
	}
	if len(res.Tracks) != 2 || res.Tracks[0].Artist != "某UP" || res.Tracks[0].Duration != 612 {
		t.Fatalf("%+v", res.Tracks)
	}
}

func TestParseGenericArray(t *testing.T) {
	text := `[{"title":"A","artist":"B","album":"C","duration":200},
	         {"name":"D","singer":"E","url":"https://example.com/d.mp3"}]`
	res, _, err := Parse(text)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if len(res.Tracks) != 2 {
		t.Fatalf("%d", len(res.Tracks))
	}
	if res.Tracks[1].Artist != "E" || res.Tracks[1].URL == "" {
		t.Fatalf("%+v", res.Tracks[1])
	}
}

func TestParsePlainText(t *testing.T) {
	text := `# 这是注释
01. 晴天 - 周杰伦
稻香 | 周杰伦
七里香	周杰伦
孤勇者
晴天 - 周杰伦`
	res, skips, err := Parse(text)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if len(skips) != 0 {
		t.Fatalf("skip: %+v", skips)
	}
	if len(res.Tracks) != 4 { // 最后一行与第一行重复，去重
		t.Fatalf("曲目数 %d: %+v", len(res.Tracks), res.Tracks)
	}
	if res.Tracks[0].Title != "晴天" || res.Tracks[0].Artist != "周杰伦" {
		t.Fatalf("序号没去干净: %+v", res.Tracks[0])
	}
	if res.Tracks[3].Title != "孤勇者" || res.Tracks[3].Artist != "" {
		t.Fatalf("%+v", res.Tracks[3])
	}
}

func TestParseEmptyAndJunk(t *testing.T) {
	if _, _, err := Parse("   "); err == nil {
		t.Fatal("空内容应该报错")
	}
	if _, _, err := Parse(`{"foo":1}`); err == nil {
		t.Fatal("没有曲目的 JSON 应该报错")
	}
	if _, _, err := Parse("{\"playlist\":{\"tracks\":[]}}"); err == nil {
		t.Fatal("空曲目应该报错")
	}
}

func TestParseSkipsTrackWithoutTitle(t *testing.T) {
	res, skips, err := Parse(`[{"name":"有歌名"},{"artist":"只有歌手"}]`)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if len(res.Tracks) != 1 || len(skips) != 1 {
		t.Fatalf("tracks=%d skips=%d", len(res.Tracks), len(skips))
	}
}
