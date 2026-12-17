package store

import "testing"

// 综合频道的自动分类全靠标题猜，这批用例是「猜错就会落错分区」的守门线。
// 真实电报帖标题长这样：带花名、带网盘名、带提取码，中英混排。
func TestGuessShareKind(t *testing.T) {
	cases := []struct {
		title, note, want string
	}{
		// —— 音乐 ——
		{"林志炫單身情歌超炫精選", "", "music"},
		{"12.追寻(林志炫演唱)", "", "music"},
		{"周杰伦 - 范特西 FLAC 无损 专辑", "", "music"},
		{"[音乐] 陈奕迅 十年 320K MP3", "", "music"},
		{"电影原声带 OST FLAC 整轨", "", "music"},
		{"网易云 2026 年度歌单 打包", "", "music"},
		{"某歌手 新单曲 [夸克]", "提取码 ab12", "music"},

		// —— 影视 ——
		{"沙丘2 2160P 蓝光 中字", "", "tv"},
		{"权力的游戏 第8季 全73集 WEB-DL", "", "tv"},
		{"[电视剧] 漫长的季节 全12集 1080P", "", "tv"},
		{"名侦探柯南 剧场版 合集", "", "tv"},
		{"某剧 S01E02 720P HDR", "", "tv"},
		{"周杰伦 无与伦比演唱会 1080P", "", "tv"},
		{"国产动漫 凡人修仙传 更新至140集", "", "tv"},

		// —— 书籍 ——
		{"三体全集（epub+mobi+azw3）", "", "book"},
		{"《诡秘之主》小说 txt 精校版", "", "book"},
		{"某某 有声书 mp3 合集", "", "book"},
		{"理想国 译丛 出版社 正版", "", "book"},
		{"真本事", "", "book"},
		{"", "", "book"},

		// 判不出来时归书：这是默认分区，猜错代价最小
		{"今日更新 3 个资源", "链接在评论区", "book"},
	}

	for _, c := range cases {
		got := GuessShareKind(c.title, c.note)
		if got != c.want {
			t.Errorf("GuessShareKind(%q, %q) = %q, want %q", c.title, c.note, got, c.want)
		}
	}
}

// 短英文词必须带词边界，否则 shape 里的 ape、step 里的 ep 都会把书判成音乐。
func TestGuessShareKindNoFalsePositive(t *testing.T) {
	for _, title := range []string{
		"shape of water 电影 1080P",
		"step by step 英语教材 pdf",
		"escape room 密室 蓝光",
	} {
		if got := GuessShareKind(title, ""); got == "music" {
			t.Errorf("GuessShareKind(%q) = music，短词误判", title)
		}
	}
}
