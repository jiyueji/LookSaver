// Package sharelink 从「一段随便什么文本」里抠出网盘分享。
//
// 输入可能是 Telegram 频道的一条帖子、群里转发的三行式书单、别人贴的
// 「《书名》+链接+提取码」，输出是一条条 {链接, 提取码, 书名, 网盘类型}。
// 这里只做抽取，不做入库：能收不能收、收进哪张表由上层决定。
package sharelink

import (
	"net/url"
	"regexp"
	"strings"
)

// URLRe 认国内常见的网盘分享链接。
//
// 以前这里只列了夸克/百度/阿里/115 四种，其它盘（123、UC、天翼、微云……）
// 的链接在抽取阶段就被丢掉了——用户搜到的其实是全网资源，不该替他筛。
// 转存不了没关系，卡片上给链接和提取码，让他自己去保存。
var URLRe = regexp.MustCompile(`https?://(?:pan\.quark\.cn|pan\.baidu\.com|eyun\.baidu\.com|www\.aliyundrive\.com|www\.alipan\.com|115\.com|115cdn\.com|www\.123pan\.com|www\.123684\.com|www\.123865\.com|drive\.uc\.cn|share\.weiyun\.com|cloud\.189\.cn|caiyun\.139\.com|yun\.139\.com|[a-z0-9-]+\.lanzou[a-z]?\.com|pan\.xunlei\.com|mypikpak\.com|www\.jianguoyun\.com|url\d*\.ctfile\.com|www\.ctfile\.com)/[^\s"'<>，。、）)】]+`)

// QuarkURLRe 单独给「手工导入只收夸克」那条路径用。
var QuarkURLRe = regexp.MustCompile(`https?://pan\.quark\.cn/s/[A-Za-z0-9_\-]+(?:\?[^\s"'<>，。、）)】]*)?`)

var (
	pathIDRe   = regexp.MustCompile(`^/s/([A-Za-z0-9_\-]+)`)
	passcodeRe = regexp.MustCompile(`(?:提取码|访问码|提取碼|密码|code)\s*[:：=]?\s*([A-Za-z0-9]{4,8})`)
)

// Found 是一条抽出来的分享。
type Found struct {
	URL       string
	Passcode  string
	DriveType string
	Title     string
	Raw       string // 命中的那几行，出问题时能对着日志说清是哪个帖子
}

// DriveOf 按域名判断网盘类型，不认识的返回空。
func DriveOf(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return ""
	}
	h := strings.ToLower(u.Host)
	switch {
	case strings.Contains(h, "quark.cn"):
		return "quark"
	case strings.Contains(h, "baidu.com"):
		return "baidu"
	case strings.Contains(h, "aliyundrive.com"), strings.Contains(h, "alipan.com"):
		return "aliyun"
	case strings.Contains(h, "115.com"), strings.Contains(h, "115cdn.com"):
		return "115"
	case strings.Contains(h, "123pan.com"), strings.Contains(h, "123684.com"), strings.Contains(h, "123865.com"):
		return "123pan"
	case strings.Contains(h, "drive.uc.cn"), h == "uc.cn":
		return "uc"
	case strings.Contains(h, "weiyun.com"):
		return "weiyun"
	case strings.Contains(h, "189.cn"):
		return "189"
	case strings.Contains(h, "139.com"):
		return "caiyun"
	case strings.Contains(h, "lanzou"):
		return "lanzou"
	case strings.Contains(h, "xunlei.com"):
		return "xunlei"
	case strings.Contains(h, "pikpak.com"):
		return "pikpak"
	case strings.Contains(h, "jianguoyun.com"):
		return "jianguoyun"
	case strings.Contains(h, "ctfile.com"):
		return "ctfile"
	}
	return ""
}

// Transferable 判断这个网盘有没有接转存驱动。没接的照样能搜到、能看链接，
// 只是不能让程序替他存，得自己复制去保存。
func Transferable(drive string) bool {
	switch drive {
	case "quark", "baidu", "115":
		return true
	}
	return false
}

// Canonical 把链接洗成「只留 /s/<id>」的形态，顺带吃掉 ?pwd=/password= 里的提取码。
// 频道里的链接普遍带一堆跟踪参数（entry、share_token），不洗掉就会同一份文件
// 被当成好几条不同分享。
func Canonical(raw string) (string, string) {
	u := strings.TrimRight(strings.TrimSpace(raw), ".,，。;；)）]】\"'、")
	parsed, err := url.Parse(u)
	if err != nil || parsed.Host == "" {
		return "", ""
	}
	q := parsed.Query()
	pwd := firstNonEmpty(q.Get("pwd"), q.Get("password"), q.Get("passcode"), q.Get("code"))
	m := pathIDRe.FindStringSubmatch(parsed.Path)
	if m != nil {
		parsed.Path = "/s/" + m[1]
		parsed.RawQuery = ""
		parsed.Fragment = ""
		parsed.RawPath = ""
		return parsed.String(), pwd
	}
	// 123 云盘、天翼、微云这些不是 /s/<id> 的结构，路径本身就带分享 id。
	// 只清掉跟踪参数，路径保持原样，别把 id 洗没了。
	seg := strings.Trim(parsed.Path, "/")
	if i := strings.LastIndex(seg, "/"); i >= 0 {
		seg = seg[i+1:]
	}
	if len(seg) < 3 { // 只有 /s/ 这种没 id 的地址不算分享
		return "", ""
	}
	clean := url.Values{}
	for k, v := range q {
		switch strings.ToLower(k) {
		case "entry", "share_token", "from", "spm", "utm_source", "utm_medium", "_t",
			"pwd", "password", "passcode", "code":
			continue
		}
		clean[k] = v
	}
	parsed.RawQuery = clean.Encode()
	parsed.Fragment = ""
	parsed.RawPath = ""
	return parsed.String(), pwd
}

// Extract 扫一遍文本，返回所有能认出来的分享（按链接去重，保留首次出现的顺序）。
//
// 提取码和书名的取法，按「越近越可信」排：
//   - 提取码：链接自带 ?pwd= > 同一行 > 后面两行里「提取码: xxxx」
//   - 书名：《书名》> 同一行链接左侧的文字 > 上面最近的标题行
func Extract(text string) []Found {
	text = normalizeText(text)
	if strings.TrimSpace(text) == "" {
		return nil
	}
	lines := strings.Split(text, "\n")
	seen := make(map[string]bool, 4)
	var out []Found

	for i, line := range lines {
		idxs := URLRe.FindAllStringIndex(line, -1)
		for _, idx := range idxs {
			raw := line[idx[0]:idx[1]]
			link, pwd := Canonical(raw)
			if link == "" || seen[link] {
				continue
			}
			drive := DriveOf(link)
			if drive == "" {
				continue
			}
			seen[link] = true

			rest := strings.TrimSpace(line[:idx[0]] + " " + line[idx[1]:])
			f := Found{URL: link, DriveType: drive, Passcode: pwd}
			if f.Passcode == "" {
				if _, code := SplitTitleCode(rest); code != "" {
					f.Passcode = code
				}
			}
			if f.Passcode == "" {
				f.Passcode = passcodeNear(lines, i)
			}
			f.Title = titleNear(lines, i, rest)
			f.Raw = Trim(joinNear(lines, i))
			out = append(out, f)
		}
	}
	return out
}

// titleLabels 是频道帖里「字段名：值」式的标题字段。
// 影视频道的排版几乎固定成「名称：xxx\n描述：剧情…\n夸克：链接」，
// 按「往上找最近一行文字」的老办法取到的会是那段 100 多字的剧情简介。
var titleLabels = []string{"资源名称", "文件名称", "名称", "书名", "片名", "剧名", "标题", "资源名"}

// synopsisLabels 是剧情/简介类字段：再长也不能当标题。
var synopsisLabels = []string{"描述", "简介", "内容简介", "剧情简介", "剧情", "概要", "简评"}

// LabelValue 判断一行是不是「名称：xxx」，是就返回 xxx。
func LabelValue(s string) (string, bool) {
	t := strings.TrimSpace(s)
	for _, lab := range titleLabels {
		for _, sep := range []string{"：", ":", " ", "　"} {
			pre := lab + sep
			if strings.HasPrefix(t, pre) {
				v := strings.TrimSpace(strings.TrimPrefix(t, pre))
				v = strings.Trim(v, " 　-—|｜·")
				if v != "" {
					return v, true
				}
			}
		}
	}
	return "", false
}

// IsSynopsis 判断一行是不是剧情简介/超长描述。
// 书名很少超过 40 字，超过 60 字的整行基本都是一段简介。
func IsSynopsis(s string) bool {
	t := strings.TrimSpace(s)
	if len([]rune(t)) > 60 {
		return true
	}
	for _, lab := range synopsisLabels {
		for _, sep := range []string{"：", ":"} {
			if strings.HasPrefix(t, lab+sep) {
				return true
			}
		}
	}
	return false
}

// titleNear 找书名。先看同一行剩下的文字，再往上找《》，再往上取最近一行像标题的。
func titleNear(lines []string, i int, rest string) string {
	// 帖子里写了「名称：xxx」就直接用：比任何猜测都准
	for j := i; j >= 0 && j >= i-10; j-- {
		if v, ok := LabelValue(lines[j]); ok && !IsDriveLabel(v) && !IsSynopsis(v) {
			return CleanTitle(v)
		}
	}
	// 同一行剩下的常常只是「百度：」，那不是书名，得继续往上找
	if t := CleanTitle(rest); t != "" && !isNoiseLine(t) && !IsDriveLabel(t) && !IsSynopsis(t) {
		return t
	}
	// 往上找带《》的（帖子习惯把书名放第一行，链接放后面）
	for j := i; j >= 0 && j >= i-8; j-- {
		if k := strings.Index(lines[j], "《"); k >= 0 {
			if t := CleanTitle(lines[j]); t != "" && !IsDriveLabel(t) && !IsSynopsis(t) {
				return t
			}
		}
	}
	for j := i - 1; j >= 0 && j >= i-4; j-- {
		l := strings.TrimSpace(lines[j])
		if l == "" || URLRe.MatchString(l) || passcodeRe.MatchString(l) || isNoiseLine(l) {
			continue
		}
		if IsDriveLabel(l) || IsSynopsis(l) {
			continue
		}
		if t := CleanTitle(l); t != "" && !isNoiseLine(t) {
			return t
		}
	}
	return ""
}

// passcodeNear 在链接后面两行里找「提取码：xxxx」。
func passcodeNear(lines []string, i int) string {
	for j := i; j < len(lines) && j <= i+2; j++ {
		if m := passcodeRe.FindStringSubmatch(lines[j]); m != nil {
			return m[1]
		}
	}
	return ""
}

func joinNear(lines []string, i int) string {
	from, to := i-1, i+2
	if from < 0 {
		from = 0
	}
	if to > len(lines)-1 {
		to = len(lines) - 1
	}
	return strings.Join(lines[from:to+1], " / ")
}

// IsDriveLabel 判断一段文字是不是「只表示网盘入口」的短标签。
//
// 频道最常见的排版是「百度：https://pan.baidu.com/s/xxx」，同一行剩下的
// 文字就是「百度」。把它当书名，入库标题会变成「百度 / 夸克 / 阿里」，
// 搜索按书名匹配就永远搜不到这些资源——用户看到的是一堆叫「百度」的卡片。
func IsDriveLabel(s string) bool {
	t := strings.TrimSpace(s)
	t = strings.Trim(t, "：: 　[]【】()（）·|｜-—")
	if t == "" {
		return false
	}
	switch strings.ToLower(t) {
	case "百度", "百度网盘", "百度云", "baidu", "pan.baidu",
		"夸克", "夸克网盘", "夸克云盘", "quark",
		"阿里", "阿里云盘", "阿里云", "aliyun", "alipan",
		"115", "115网盘", "115盘",
		"迅雷", "迅雷云盘", "xunlei",
		"uc", "uc网盘", "123", "123云盘", "123pan",
		"天翼", "天翼云盘", "189", "微云", "weiyun", "移动", "移动云盘",
		"蓝奏", "蓝奏云", "lanzou", "城通", "ctfile", "谷歌", "google drive", "onedrive":
		return true
	}
	return false
}

// NormalizeQuery 把用户输入的关键词洗成能匹配的形式。
//
// 用户习惯带着书名号搜「《胜意昭华》」，而库里存的是「胜意昭华」，
// 直接 LIKE '%《胜意昭华》%' 一条也匹配不到；t.me 的搜索同理。
// 所以书名号、引号一律剥掉，全角空格折成普通空格。
func NormalizeQuery(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	s = strings.NewReplacer(
		"《", " ", "》", " ",
		"〈", " ", "〉", " ",
		"「", " ", "」", " ",
		"『", " ", "』", " ",
		"“", " ", "”", " ",
		"‘", " ", "’", " ",
		"\"", " ",
		"\u3000", " ",
	).Replace(s)
	return strings.Join(strings.Fields(s), " ")
}

// CleanTitle 把「【今日更新】《诡秘之主》txt 全本+精校 作者：乌贼」洗成「诡秘之主」。
// 搜索是靠书名匹配的，标题里带一堆后缀就会和书源结果对不上、变成两张卡。
func CleanTitle(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	// 「科幻立方（2026年第8期）.epub」这种带扩展名的，扩展名不是书名
	for _, ext := range []string{".epub", ".txt", ".pdf", ".mobi", ".azw3", ".zip", ".rar", ".7z"} {
		if len(s) > len(ext) && strings.EqualFold(s[len(s)-len(ext):], ext) {
			s = strings.TrimSpace(s[:len(s)-len(ext)])
			break
		}
	}
	// 频道里常见的排版是「标题：xxx [分类]」：前缀和尾部方括号都不是书名。
	// 不剥的话，入库标题会变成「标题 真希望我20几岁就知道的人性诡计 [成功励志]」，
	// 卡片上难看，和书源并卡时也更容易错位。
	if strings.HasPrefix(s, "标题") {
		s = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(s[len("标题"):]), "：: 　"))
		if i := strings.LastIndex(s, "["); i > 0 && strings.HasSuffix(strings.TrimSpace(s), "]") {
			if len([]rune(s[i:])) <= 12 { // 只认短的分类标签，别切掉书名里真正的方括号段
				s = strings.TrimSpace(s[:i])
			}
		}
	}
	// 行尾的短方括号基本都是分类标签：「[小说文学]」「[套装合集]」，不是书名的一部分。
	// 只在「短」才剥，避免把书名里真正的方括号段切掉。
	if i := strings.LastIndex(s, "["); i > 0 && strings.HasSuffix(strings.TrimSpace(s), "]") {
		if len([]rune(s[i:])) <= 12 {
			s = strings.TrimSpace(s[:i])
		}
	}
	// 整行都是元信息（「作者：乌贼」「大小：120MB」），不是书名
	for _, p := range []string{"作者", "大小", "简介", "格式", "标签", "分类"} {
		if strings.HasPrefix(s, p) {
			return ""
		}
	}
	// 「名称：xxx」「片名：xxx」留下值，字段名不是书名的一部分
	if v, ok := LabelValue(s); ok {
		s = v
	}
	// 「描述：…」这种是剧情简介，永远不是标题
	if IsSynopsis(s) {
		return ""
	}
	if i, j := strings.Index(s, "《"), strings.LastIndex(s, "》"); i >= 0 && j > i {
		s = s[i+len("《") : j]
	}
	// 去掉行首的装饰括号（可能叠好几层）
	for k := 0; k < 3; k++ {
		t := strings.TrimSpace(s)
		trimmed := false
		for _, pair := range [][2]string{{"【", "】"}, {"[", "]"}} {
			if strings.HasPrefix(t, pair[0]) {
				if end := strings.Index(t, pair[1]); end > 0 {
					s = strings.TrimSpace(t[end+len(pair[1]):])
					trimmed = true
					break
				}
			}
		}
		if !trimmed {
			break
		}
	}
	noise := map[string]bool{
		"txt": true, "epub": true, "pdf": true, "mobi": true, "azw3": true,
		"下载": true, "完结": true, "全本": true, "全集": true, "精校": true,
		"番外": true, "无删减": true, "格式": true, "链接": true, "更新": true,
		"完整版": true, "免费": true, "合集": true, "整理": true,
	}
	fields := strings.FieldsFunc(s, func(r rune) bool {
		switch r {
		case ' ', '\t', '\u3000', '+', '|', '｜', '·', '/', '，', ',', '、', ':', '：', '-', '_', '～', '~':
			return true
		}
		return false
	})
	keep := make([]string, 0, len(fields))
	for _, f := range fields {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}
		lf := strings.ToLower(f)
		if noise[lf] {
			continue
		}
		// 「作者：乌贼」「大小：120MB」这类元信息不是书名
		if strings.HasPrefix(lf, "作者") || strings.HasPrefix(lf, "大小") ||
			strings.HasPrefix(lf, "格式") || strings.HasPrefix(lf, "简介") {
			continue
		}
		if isSizeToken(lf) {
			continue
		}
		keep = append(keep, f)
	}
	out := strings.TrimSpace(strings.Join(keep, " "))
	out = strings.Trim(out, " -_|｜·,，.。:：")
	return Trim(out)
}

// SplitTitleCode 从「书名 提取码 abcd」「书名 | abcd」这类文字里拆出书名和提取码。
func SplitTitleCode(s string) (string, string) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", ""
	}
	parts := strings.FieldsFunc(s, func(r rune) bool {
		return r == '|' || r == '\t' || r == '，' || r == ',' || r == '｜'
	})
	clean := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			clean = append(clean, p)
		}
	}
	code := ""
	if n := len(clean); n > 1 {
		if last := clean[n-1]; IsPasscode(last) {
			code = last
			clean = clean[:n-1]
		}
	}
	title := strings.Join(clean, " ")
	if m := passcodeRe.FindStringSubmatch(title); m != nil {
		code = m[1]
		title = strings.TrimSpace(strings.Replace(title, m[0], "", 1))
	}
	return strings.TrimSpace(title), code
}

// IsPasscode 判断一段文字像不像提取码：4–8 位纯字母数字。
func IsPasscode(s string) bool {
	if len(s) < 4 || len(s) > 8 {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9') {
			return false
		}
	}
	return true
}

// TitleFromURL 没找到书名时的兜底：拿链接 id 拼一个，至少不是空标题。
func TitleFromURL(raw string) string {
	u, _ := url.Parse(strings.TrimSpace(raw))
	if u != nil {
		if m := pathIDRe.FindStringSubmatch(u.Path); m != nil {
			return "分享 " + m[1]
		}
	}
	return "未命名分享"
}

// Trim 截断过长的文本，用于落库或日志。
func Trim(s string) string {
	s = strings.TrimSpace(s)
	if len([]rune(s)) > 120 {
		return string([]rune(s)[:120]) + "…"
	}
	return s
}

func isNoiseLine(s string) bool {
	t := strings.TrimSpace(s)
	if t == "" {
		return true
	}
	// 「链接」「下载地址」这种纯标签行
	t = strings.TrimRight(t, "：: ")
	switch t {
	case "链接", "地址", "下载", "提取码", "书名", "书名：", "点击", "点此":
		return true
	}
	// 「#杂志」「#心理学 #成长」这种是话题标签，不是书名
	if strings.HasPrefix(t, "#") && !strings.Contains(t, "《") {
		return true
	}
	return len([]rune(t)) < 2
}

func isSizeToken(s string) bool {
	if len(s) < 3 {
		return false
	}
	unit := ""
	switch {
	case strings.HasSuffix(s, "mb"), strings.HasSuffix(s, "gb"), strings.HasSuffix(s, "kb"):
		unit = s[len(s)-2:]
	case strings.HasSuffix(s, "m"), strings.HasSuffix(s, "g"):
		unit = s[len(s)-1:]
	}
	if unit == "" {
		return false
	}
	num := s[:len(s)-len(unit)]
	num = strings.TrimRight(num, " ")
	for _, r := range num {
		if !(r >= '0' && r <= '9' || r == '.' || r == '～' || r == '~') {
			return false
		}
	}
	return num != ""
}

func normalizeText(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	s = strings.ReplaceAll(s, "\u00a0", " ")
	s = strings.ReplaceAll(s, "\u200b", "")
	return s
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
