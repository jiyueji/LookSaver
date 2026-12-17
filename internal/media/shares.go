package media

import (
	"context"
	"strings"

	"github.com/jiyueji/LookSaver/internal/store"
)

// shares 把一期已经有的“站内分享库”当成一种来源。
//
// 它不定类型（Kind 为空），因为一条分享链接只有标题，没有“这是电影还是专辑”
// 的信息。聚合阶段会按标题把它挂到同名的影视 / 音乐作品上，挂不上就丢掉——
// 书籍方向的分享由一期找书页负责，这里不重复展示。
type shares struct {
	cfg SourceConfig
	st  *store.Store
}

func newShares(cfg SourceConfig, st *store.Store) *shares { return &shares{cfg: cfg, st: st} }

func (p *shares) Name() string { return p.cfg.Name }

func (p *shares) Search(ctx context.Context, q string) ([]Item, error) {
	if p.st == nil {
		return nil, nil
	}
	rows, err := p.st.SearchShares(ctx, q, 50, 0)
	if err != nil {
		return nil, err
	}
	out := make([]Item, 0, len(rows))
	for _, r := range rows {
		note := strings.TrimSpace(r.SizeText)
		if r.Passcode != "" {
			if note != "" {
				note += " · "
			}
			note += "提取码 " + r.Passcode
		}
		out = append(out, Item{
			Title: r.Title,
			Editions: []Edition{{
				Provider:  p.cfg.Name,
				Carrier:   CarrierNetdisk,
				Quality:   driveLabel(r.DriveType),
				Note:      note,
				ShareURL:  r.URL,
				ShareCode: r.Passcode,
				DriveType: r.DriveType,
			}},
		})
	}
	return out, nil
}

func driveLabel(t string) string {
	switch strings.ToLower(strings.TrimSpace(t)) {
	case "quark", "夸克":
		return "夸克网盘"
	case "baidu", "百度":
		return "百度网盘"
	case "115":
		return "115 网盘"
	case "aliyun", "阿里":
		return "阿里云盘"
	case "123pan":
		return "123 云盘"
	case "uc":
		return "UC 网盘"
	case "weiyun":
		return "微云"
	case "189":
		return "天翼云盘"
	case "caiyun":
		return "移动云盘"
	case "lanzou":
		return "蓝奏云"
	case "xunlei":
		return "迅雷云盘"
	case "pikpak":
		return "PikPak"
	case "jianguoyun":
		return "坚果云"
	case "ctfile":
		return "城通网盘"
	case "tgfile":
		return "频道附件"
	}
	if t == "" {
		return "网盘"
	}
	return t
}

// titleMatch 判断一条分享标题是不是在说同一部作品。
// 分享标题常常带“全12集”“4K修复”“国语中字”这类尾巴，所以用包含关系而不是全等。
func titleMatch(shareTitle, workTitle string) bool {
	a, b := normTitle(shareTitle), normTitle(workTitle)
	if a == "" || b == "" {
		return false
	}
	if a == b {
		return true
	}
	long, short := a, b
	if len(short) > len(long) {
		long, short = short, long
	}
	if len([]rune(short)) < 4 {
		return false
	}
	if !strings.Contains(long, short) {
		return false
	}
	// 分享标题几乎都带尾巴（全12集 / 4K修复 / 国语中字），这种情况下
	// 长标题就是「作品名 + 尾巴」，直接认；但尾巴必须是那种尾巴，
	// 不然“三体”会把“三体前传”也吃掉。
	if strings.HasPrefix(long, short) && isTail(long[len(short):]) {
		return true
	}
	// 兜底：短标题要占长标题的大部分
	return float64(len([]rune(short)))/float64(len([]rune(long))) >= 0.6
}

// tailMarkers 是分享标题里常见的后缀标记。命中其中之一就认为后面那段是
// “集数/清晰度/语言/版本”这类附加信息，而不是作品名的一部分。
var tailMarkers = []string{
	"全", "共", "第", "更", "集", "季", "完结", "已完结",
	"国语", "粤语", "英语", "日语", "双语", "中字", "字幕", "中英",
	"4k", "2160", "1080", "720", "hd", "高清", "超清", "蓝光", "原盘",
	"修复", "未删", "导演", "加长", "完整版", "收藏版", "无删",
}

func isTail(rest string) bool {
	if rest == "" {
		return false
	}
	if r := []rune(rest)[0]; r >= '0' && r <= '9' {
		return true
	}
	for _, m := range tailMarkers {
		if strings.HasPrefix(rest, m) || strings.Contains(rest, m) {
			return true
		}
	}
	return false
}
