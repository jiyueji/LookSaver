package store

// 综合频道的自动分类。
//
// 有些电报频道什么书影音都发：今天推小说 epub，明天推 4K 电影，后天推无损专辑。
// 登记时只能选「综合」，抓取时按每条帖子的标题猜它到底是哪一类。
//
// 猜错代价：只会落错分区（书架/影库/音仓），不会丢数据；
// 所以宁可保守——判不出来就归书，跟改造之前的行为一致。

import (
	"context"
	"regexp"
	"strings"
	"time"
)

// 分享类型只有三档：book / tv / music。
// 影库内部还细分为 movie / variety / anime，但一条帖子标题看不出这个粒度，
// 统一记 tv，和 ShareKindOfChannel 的约定一致。

// 有声书是「音频形态的书」：出现这些词就直接归书，
// 否则标题里的 mp3 / m4a 会把整套有声书塞进音仓。
var audiobookWords = []string{"有声书", "有聲書", "听书", "聽書", "audiobook"}

// 这些词看着像音乐，实际是视频。
var stageVideoWords = []string{"音乐剧", "音樂劇", "演唱会", "演唱會"}

var musicStrongCN = []string{
	"无损", "無損", "专辑", "專輯", "单曲", "單曲", "歌单", "歌單",
	"原声带", "原聲帶", "黑胶", "黑膠", "母带", "母帶",
	"网易云", "網易雲", "qq音乐", "qq音樂", "酷狗", "酷我", "spotify", "apple music",
}
var musicStrongEN = []string{"flac", "ape", "wav", "dsd", "hi-res", "hires", "soundtrack"}

var musicWeakCN = []string{
	"伴奏", "翻唱", "歌词", "歌詞", "歌曲", "情歌", "演唱", "音乐", "音樂",
	"纯音乐", "純音樂", "轻音乐", "輕音樂", "合集", "精选", "精選",
}
var musicWeakEN = []string{"mp3", "m4a", "aac", "ost", "mv", "ep", "lp"}

var videoStrongCN = []string{
	"电影", "電影", "电视剧", "電視劇", "剧集", "劇集", "美剧", "美劇", "韩剧", "韓劇",
	"日剧", "日劇", "国剧", "國劇", "港剧", "港劇", "泰剧", "泰劇", "英剧", "英劇",
	"动漫", "動漫", "番剧", "番劇", "综艺", "綜藝", "纪录片", "紀錄片",
	"剧场版", "劇場版", "字幕组", "字幕組", "蓝光", "藍光", "片源", "影视", "影視",
}
var videoStrongEN = []string{"4k", "2160p", "1080p", "bluray", "blu-ray", "web-dl", "webrip", "hdtv", "remux"}

var videoWeakCN = []string{
	"中字", "双语", "雙語", "预告", "預告", "花絮", "导演", "導演", "主演",
	"动画", "動畫", "国漫", "國漫", "完结", "完結",
}
var videoWeakEN = []string{"720p", "hdr", "hevc", "x265", "x264"}

// 中文和英文分开放：同一个词在两张表里出现会重复计分。
var bookStrongCN = []string{
	"电子书", "電子書", "小说", "小說", "文集", "丛书", "叢書", "出版社", "典藏",
}
var bookStrongEN = []string{"epub", "mobi", "azw3", "azw", "isbn"}

var bookWeakCN = []string{"出版", "作者", "套装", "套裝", "全集", "书", "書", "阅读", "閱讀"}
var bookWeakEN = []string{"pdf", "txt", "docx"}

// 结构型信号用正则：第 3 季、全 40 集、S01E02。
var (
	reSeason  = regexp.MustCompile(`第\s*[0-9一二三四五六七八九十百]+\s*季`)
	reAllEp   = regexp.MustCompile(`全\s*[0-9]+\s*集|[0-9]+\s*集\s*全`)
	reSE      = regexp.MustCompile(`\bs[0-9]{1,2}\s*e[0-9]{1,3}\b`)
	enWordREs = buildWordREs()
)

// buildWordREs 给短英文词加词边界：只按 Contains 判断的话，
// 「ape」会命中 shape / escape，「ep」会命中 step。
func buildWordREs() map[string]*regexp.Regexp {
	all := make([]string, 0, 64)
	for _, group := range [][]string{musicStrongEN, musicWeakEN, videoStrongEN, videoWeakEN, bookStrongEN, bookWeakEN} {
		all = append(all, group...)
	}
	out := make(map[string]*regexp.Regexp, len(all))
	for _, w := range all {
		if _, dup := out[w]; dup {
			continue
		}
		// 连字符词（web-dl / hi-res）单独转义，其余靠 \b 卡边界。
		out[w] = regexp.MustCompile(`(?i)(^|[^a-z0-9])` + regexp.QuoteMeta(w) + `([^a-z0-9]|$)`)
	}
	return out
}

func hitEN(s, w string) bool {
	if re, ok := enWordREs[w]; ok {
		return re.MatchString(s)
	}
	return strings.Contains(s, w)
}

func hitAnyCN(s string, words []string) (string, bool) {
	for _, w := range words {
		if strings.Contains(s, w) {
			return w, true
		}
	}
	return "", false
}

// scoreWords 统计一组词的命中数，返回命中次数。
func scoreWords(s string, cn []string, en []string) int {
	n := 0
	for _, w := range cn {
		if strings.Contains(s, w) {
			n++
		}
	}
	for _, w := range en {
		if hitEN(s, w) {
			n++
		}
	}
	return n
}

// GuessShareKind 按标题猜这条分享是什么：book / tv / music。
//
// 打分而不是「命中第一个关键词就返回」：帖子里经常混着多种词
// （「电影原声带 FLAC」既有电影又有无损），按命中次数投票更稳。
// 打平时归 book——这是默认分区，也是猜错代价最小的地方。
func GuessShareKind(title, note string) string {
	t := strings.ToLower(strings.TrimSpace(title + " " + note))
	if t == "" {
		return "book"
	}
	if _, ok := hitAnyCN(t, audiobookWords); ok {
		return "book"
	}
	if _, ok := hitAnyCN(t, stageVideoWords); ok {
		return "tv"
	}

	// 强信号 3 分、弱信号 1 分；同一类多词命中会累加。
	music := 3*scoreWords(t, musicStrongCN, musicStrongEN) + scoreWords(t, musicWeakCN, musicWeakEN)
	video := 3*scoreWords(t, videoStrongCN, videoStrongEN) + scoreWords(t, videoWeakCN, videoWeakEN)
	book := 3*scoreWords(t, bookStrongCN, bookStrongEN) + scoreWords(t, bookWeakCN, bookWeakEN)

	if reSeason.MatchString(t) {
		video++
	}
	if reSE.MatchString(t) {
		video += 2
	}
	if reAllEp.MatchString(t) {
		video += 2
	}

	switch {
	case music > video && music > book:
		return "music"
	case video > music && video > book:
		return "tv"
	default:
		return "book"
	}
}

// ApplyChannelKind 把频道分类应用到「这个频道已经抓下来的分享」。
// 综合频道没有统一分类，逐条按标题判断；固定分类就是一句 UPDATE。
func (s *Store) ApplyChannelKind(ctx context.Context, source, channelKind string) (int64, error) {
	if NormalizeChannelKind(channelKind) == ChannelMixed {
		return s.reclassifyAuto(ctx, source)
	}
	return s.ReclassifySharesBySource(ctx, source, ShareKindOfChannel(channelKind))
}

// reclassifyAuto 给综合频道用：读标题 → 猜类型 → 只改猜得不一样的。
func (s *Store) reclassifyAuto(ctx context.Context, source string) (int64, error) {
	source = strings.TrimSpace(source)
	if source == "" {
		return 0, nil
	}
	rows, err := s.rdb.QueryContext(ctx, `
		SELECT id, title, COALESCE(note,''), COALESCE(kind,'book')
		FROM share_links
		WHERE source = ? OR note LIKE ?`, source, "%@"+source+"%")
	if err != nil {
		return 0, err
	}
	type pending struct {
		id        int64
		want, had string
	}
	changes := make([]pending, 0, 32)
	for rows.Next() {
		var id int64
		var title, note, had string
		if err := rows.Scan(&id, &title, &note, &had); err != nil {
			rows.Close()
			return 0, err
		}
		want := GuessShareKind(title, note)
		if NormalizeKind(want) != NormalizeKind(had) {
			changes = append(changes, pending{id: id, want: want, had: had})
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	if len(changes) == 0 {
		return 0, nil
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	now := time.Now().Unix()
	for _, c := range changes {
		if _, err := tx.ExecContext(ctx,
			`UPDATE share_links SET kind = ?, updated_at = ? WHERE id = ?`,
			NormalizeKind(c.want), now, c.id); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return int64(len(changes)), nil
}
