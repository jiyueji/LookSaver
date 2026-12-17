package media

// 广告分片过滤。
//
// 为什么要在代理层做，而不是让前端跳：
//   - 广告是插在 m3u8 里的**分段**，不是视频里的一段轨道，前端只能看到
//     「总时长多了 15 秒」，分不清哪几秒是广告；
//   - 采集站的广告分段几乎都有特征（路径里带 ad / gg / guanggao，
//     或者是 1 秒以内的贴片），在 playlist 重写时直接摘掉最干净；
//   - 摘掉之后时间轴自然连续，用户拖进度条也不会拖回广告里。
//
// 判定必须保守：宁可漏掉一条广告，也不能把正片分段删掉。
// 所以只认「URL 里有明确的广告词」+「贴片级时长」两种信号，且都要求
// 命中关键词。纯靠时长（比如「所有 0.5 秒的分段」）会误杀片头动画。

import (
	"strconv"
	"strings"
)

// adTokens 是路径里出现就基本能确定是广告的词。全部按小写比对。
// 只放不会和正片文件名撞车的词：ad / adv / gg 这类短词要求两侧是分隔符。
var adTokens = []string{"advert", "guanggao", "preroll", "midroll", "sponsor", "/ads/", "广告"}

// adShortTokens 需要左右是边界（/ _ - . 数字 或结尾）才算命中，
// 免得 "ad" 把 "adams.mp4" 这种正片名干掉。
var adShortTokens = []string{"ad", "ads", "adv", "gg"}

// stripAdSegments 摘掉 playlist 里的广告分段，返回新文本与摘掉的条数。
// 只处理分段层（点播列表），多码率清单在调用前就已经钻到底了。
func stripAdSegments(src string) (string, int) {
	lines := strings.Split(src, "\n")
	out := make([]string, 0, len(lines))
	// pending 是「上一个分段之后、这个分段之前」的标签（#EXTINF / #EXT-X-DISCONTINUITY …）。
	// 删分段时必须连它的 #EXTINF 一起删，否则播放器会把下一条分段的时长读错。
	pending := make([]string, 0, 8)
	dur := 0.0
	dropped := 0

	for _, line := range lines {
		t := strings.TrimSpace(line)
		if t == "" {
			continue
		}
		if strings.HasPrefix(t, "#EXTINF:") {
			dur = parseExtinf(t)
		}
		if strings.HasPrefix(t, "#") {
			pending = append(pending, line)
			continue
		}

		if isAdURI(t, dur) {
			dropped++
			pending = pending[:0]
			dur = 0
			continue
		}
		out = append(out, pending...)
		pending = pending[:0]
		out = append(out, line)
		dur = 0
	}
	// 收尾的 #EXT-X-ENDLIST 之类必须留着，否则 hls.js 认为是直播流
	out = append(out, pending...)
	return strings.Join(out, "\n"), dropped
}

// parseExtinf 解析 #EXTINF:12.345, 里的秒数，解析不出来当 0。
func parseExtinf(line string) float64 {
	s := strings.TrimPrefix(line, "#EXTINF:")
	if i := strings.IndexAny(s, ","); i >= 0 {
		s = s[:i]
	}
	v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil {
		return 0
	}
	return v
}

// isAdURI 判断一个分段地址是不是广告。
// dur 是它自己的时长：广告贴片通常 0.5~3 秒，正片分段很少低于 4 秒，
// 所以「时长很短 + 命中关键词」是最稳的组合；只命中关键词时也摘，
// 因为像 /ad/15s.mp4 这种关键词已经足够明确。
func isAdURI(uri string, dur float64) bool {
	low := strings.ToLower(uri)
	// 只看路径部分，域名里的 "ad" 不算（比如 ad.cdn.com 是 CDN 名）
	if i := strings.Index(low, "://"); i >= 0 {
		if j := strings.Index(low[i+3:], "/"); j >= 0 {
			low = low[i+3+j:]
		}
	}
	for _, tok := range adTokens {
		if strings.Contains(low, tok) {
			return true
		}
	}
	for _, tok := range adShortTokens {
		if hasToken(low, tok) {
			return true
		}
	}
	// 兜底：极短分段（<1 秒）且文件名里带数字广告位常见前缀 "ad0" "ad1"
	if dur > 0 && dur < 1.2 && (strings.Contains(low, "ad0") || strings.Contains(low, "ad1")) {
		return true
	}
	return false
}

// hasToken 判断 tok 是否作为一个独立片段出现（被分隔符或数字包住）。
func hasToken(s, tok string) bool {
	from := 0
	for {
		i := strings.Index(s[from:], tok)
		if i < 0 {
			return false
		}
		i += from
		before := byte('/')
		if i > 0 {
			before = s[i-1]
		}
		end := i + len(tok)
		after := byte('/')
		if end < len(s) {
			after = s[end]
		}
		if isBoundary(before) && isBoundary(after) {
			return true
		}
		from = end
		if from >= len(s) {
			return false
		}
	}
}

func isBoundary(c byte) bool {
	switch c {
	case '/', '_', '-', '.', '?', '&', '=', ' ', '\t':
		return true
	}
	return c >= '0' && c <= '9'
}
