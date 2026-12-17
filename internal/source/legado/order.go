package legado

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

// 目录顺序的坑：正经站点是「第一章 → 最后一章」，但也有站点把最新章节倒着排在最前
// （尤其是「最新章节列表」当目录用的站）。顺序反了会影响两件事：
//   - 阅读进度（第 1 章其实是最后一章）
//   - 缺章缝合（按索引对齐时全错位）
//
// 这里按章节名里的序号判断，整本倒序就整体反过来。
const (
	orderSampleSize = 12  // 采样多少个有编号的章节来判断
	orderMinSamples = 5   // 少于这么多个有序号的章节就不敢下结论
	orderDescRatio  = 0.7 // 相邻对里递减的比例超过这个就认为倒了
)

// reorderIfDescending 检测并修正倒序目录。
func reorderIfDescending(chs []Chapter) []Chapter {
	if len(chs) < orderMinSamples {
		return chs
	}
	ords := make([]int, 0, orderSampleSize)
	for _, ch := range chs {
		if n, ok := chapterOrdinal(ch.Name); ok {
			ords = append(ords, n)
			if len(ords) >= orderSampleSize {
				break
			}
		}
	}
	if len(ords) < orderMinSamples {
		return chs
	}
	desc, inc := 0, 0
	for i := 1; i < len(ords); i++ {
		switch {
		case ords[i] < ords[i-1]:
			desc++
		case ords[i] > ords[i-1]:
			inc++
		}
	}
	if desc+inc == 0 || float64(desc)/float64(desc+inc) < orderDescRatio {
		return chs
	}
	// 整本反转会改变调用方拿到的索引含义，所以只在副本上做，调用方重新取
	rev := make([]Chapter, len(chs))
	for i, ch := range chs {
		rev[len(chs)-1-i] = ch
	}
	return rev
}

// 章节号的常见写法：「第12章」「第十二节」「第 1205 回」。先按这个模式抓，
// 抓不到才退回「标题里最后一组数字」——因为「第3章 2002年的第一场雪」这种标题，
// 取最后一个数字会拿到 2002，判断顺序时就全乱了。
var (
	reChapterOrdinalA = regexp.MustCompile(`第\s*([0-9]+)\s*[章节回话集卷]`)
	reChapterOrdinalC = regexp.MustCompile(`第\s*([〇零一二三四五六七八九十百千万]+)\s*[章节回话集卷]`)
)

// chapterOrdinal 从章节名里抠出序号：「第12章」12、「第十二节」12、「1205」1205。
func chapterOrdinal(name string) (int, bool) {
	if m := reChapterOrdinalA.FindStringSubmatch(name); len(m) == 2 {
		if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
			return n, true
		}
	}
	if m := reChapterOrdinalC.FindStringSubmatch(name); len(m) == 2 {
		if n, ok := parseCJKNumber(m[1]); ok && n > 0 {
			return n, true
		}
	}

	var (
		bestNum  string
		bestKind byte // 'a' 阿拉伯，'c' 中文
	)
	var cur []rune
	var kind byte
	flush := func() {
		if len(cur) == 0 {
			return
		}
		bestNum, bestKind = string(cur), kind
		cur, kind = nil, 0
	}
	for _, r := range name {
		switch {
		case unicode.IsDigit(r):
			if kind == 'c' {
				flush()
			}
			kind = 'a'
			cur = append(cur, r)
		case isCJKDigit(r):
			if kind == 'a' {
				flush()
			}
			kind = 'c'
			cur = append(cur, r)
		default:
			// 中文数字里允许「十」「百」这类单位字符连在一起，普通字符断开
			if kind != 0 && r != '零' && r != '〇' {
				flush()
			}
		}
	}
	flush()
	if bestNum == "" {
		return 0, false
	}
	if bestKind == 'a' {
		n, err := strconv.Atoi(bestNum)
		if err != nil || n <= 0 {
			return 0, false
		}
		return n, true
	}
	n, ok := parseCJKNumber(bestNum)
	if !ok || n <= 0 {
		return 0, false
	}
	return n, true
}

func isCJKDigit(r rune) bool {
	switch r {
	case '零', '〇', '一', '二', '三', '四', '五', '六', '七', '八', '九', '十', '百', '千', '万':
		return true
	}
	return false
}

// parseCJKNumber 解析「一百二十三」这类写法，够覆盖章节号（基本不会超过万）。
func parseCJKNumber(s string) (int, bool) {
	digit := map[rune]int{'零': 0, '〇': 0, '一': 1, '二': 2, '三': 3, '四': 4,
		'五': 5, '六': 6, '七': 7, '八': 8, '九': 9}
	unit := map[rune]int{'十': 10, '百': 100, '千': 1000, '万': 10000}
	total, section, num, seen := 0, 0, 0, false
	for _, r := range s {
		if d, ok := digit[r]; ok {
			num = d
			seen = true
			continue
		}
		u, ok := unit[r]
		if !ok {
			return 0, false
		}
		seen = true
		if u == 10000 {
			section = (section + num) * u
			total += section
			section, num = 0, 0
			continue
		}
		if num == 0 {
			num = 1 // 「十二」的「十」前面没有数字，算 1
		}
		section += num * u
		num = 0
	}
	if !seen {
		return 0, false
	}
	return total + section + num, true
}

// LooksDescending 是给测试和调试用的轻量判断，不参与抓取逻辑。
func LooksDescending(names []string) bool {
	chs := make([]Chapter, len(names))
	for i, n := range names {
		chs[i] = Chapter{Name: strings.TrimSpace(n)}
	}
	out := reorderIfDescending(chs)
	return len(out) > 1 && out[0].Name == names[len(names)-1]
}
