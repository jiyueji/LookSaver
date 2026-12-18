package media

// 下载：把「某一集 / 某一首」真正落到本地文件。
//
// 在线看是代理转发，不落盘；下载要走另一条路：
//   - 直链（mp4 / mp3）：流式拷进文件，按 Content-Length 报进度；
//   - HLS：拉清单 → 逐段下载 → 拼成一个 .ts。加密段（AES-128）边下边解；
//   - 多码率清单（#EXT-X-STREAM-INF）：先挑码率最高的一条，再按上面两条处理。
//
// 为什么不交给浏览器下载：m3u8 在浏览器里根本没有"另存为"，
// 而分段地址带Referer防盗链，绕不过去。

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
)

// EpisodeRef 是下载某一集需要的一切，避免调用方反复查缓存。
type EpisodeRef struct {
	ItemTitle string
	EpTitle   string
	// Episode 是这一集的下标（打包下载时用来排顺序、拼文件名）
	Episode  int
	Provider string
	Quality  string
	// Music 为 true 时 URL 是 "music:<songID>" 占位，要在下载时现解析直链
	Music bool
	URL   string
}

// Title 是给人看的名字（不含扩展名）。
func (r EpisodeRef) Title() string {
	ep := strings.TrimSpace(r.EpTitle)
	it := strings.TrimSpace(r.ItemTitle)
	switch {
	case ep == "" || ep == it:
		return it
	// 采集站的集名常常就是「第03集」，这时标题只需要一次
	case strings.HasPrefix(ep, "第") && strings.Contains(ep, "集"):
		return it + " " + ep
	}
	return it + " " + ep
}

// EpisodeRef 取出某一集的下载信息。
func (e *Engine) EpisodeRef(itemID string, edition, ep int) (EpisodeRef, error) {
	it, err := e.Get(itemID)
	if err != nil {
		return EpisodeRef{}, err
	}
	ed, one, err := it.episode(edition, ep)
	if err != nil {
		return EpisodeRef{}, err
	}
	return EpisodeRef{
		ItemTitle: it.Title,
		EpTitle:   one.Title,
		Episode:   ep,
		Provider:  ed.Provider,
		Quality:   ed.Quality,
		Music:     strings.HasPrefix(one.URL, "music:"),
		URL:       one.URL,
	}, nil
}

// SaveEpisode 把内容写进 w，返回扩展名（ts / mp4 / mp3 / m4a / flac）。
// progress 收到的是百分比 0–100，可能被调用很多次，调用方自己去节流。
func (e *Engine) SaveEpisode(ctx context.Context, ref EpisodeRef, w io.Writer, progress func(pct int, note string)) (string, error) {
	upstream := ref.URL
	if ref.Music {
		id := strings.TrimPrefix(ref.URL, "music:")
		direct, err := e.ResolveAudio(ctx, ref.Provider, id)
		if err != nil {
			return "", err
		}
		upstream = direct
	}
	if upstream == "" {
		return "", fmt.Errorf("这一集没有可下载的地址")
	}

	// 先探一次，决定是「整文件流式拷贝」还是「按 HLS 分片拼」
	ct, probeErr := e.probeContentType(ctx, ref.Provider, upstream)
	if probeErr == nil && !strings.Contains(ct, "mpegurl") &&
		(strings.HasPrefix(ct, "video/") || strings.HasPrefix(ct, "audio/")) {
		ext := extFromContentType(ct, upstream)
		if err := e.copyStream(ctx, upstream, ref.Provider, w, progress); err != nil {
			return "", err
		}
		return ext, nil
	}

	body, base, err := e.mediaPlaylist(ctx, upstream, ref.Provider)
	if err != nil {
		// 探不出类型、拉清单也失败：再试一次直接拷贝，至少别把能下的东西卡死
		ext := extFromContentType("", upstream)
		if err2 := e.copyStream(ctx, upstream, ref.Provider, w, progress); err2 != nil {
			return "", err
		}
		return ext, nil
	}
	if err := e.saveHLS(ctx, body, base, ref.Provider, w, progress); err != nil {
		return "", err
	}
	return "ts", nil
}

// copyStream 整文件拷贝，按 Content-Length 报进度。
func (e *Engine) copyStream(ctx context.Context, upstream, provider string, w io.Writer, progress func(int, string)) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, upstream, nil)
	if err != nil {
		return err
	}
	e.applySourceHeaders(req, provider)
	resp, err := e.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("源站返回 %d", resp.StatusCode)
	}
	total := resp.ContentLength
	buf := make([]byte, 256<<10)
	var done int64
	for {
		n, err := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return werr
			}
			done += int64(n)
			if progress != nil {
				pct := 0
				if total > 0 {
					pct = int(done * 100 / total)
					if pct > 99 {
						pct = 99
					}
				}
				progress(pct, fmt.Sprintf("%d%% · %s / %s", pct, humanSize(done), humanSize(total)))
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
	}
	if progress != nil {
		progress(100, humanSize(done))
	}
	return nil
}

// fetchText 拉个小文本（清单 / 密钥），带上源的 Referer。
func (e *Engine) fetchText(ctx context.Context, u, provider string, limit int64) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return "", err
	}
	e.applySourceHeaders(req, provider)
	resp, err := e.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return "", fmt.Errorf("源站返回 %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	if err != nil {
		return "", err
	}
	return string(b), nil
}

var bandwidthRe = regexp.MustCompile(`(?i)BANDWIDTH=(\d+)`)

// mediaPlaylist 一路往下钻：多码率清单就挑码率最高的一条，直到拿到真正的分段清单。
// 不这么做的话，hls.js 会在「点播列表」这一层再发一次请求，拿到的是没有重写过的
// 相对地址，播到第一个分段就 404。
func (e *Engine) mediaPlaylist(ctx context.Context, u, provider string) (body string, baseURL string, err error) {
	cur := u
	for depth := 0; depth < 3; depth++ {
		text, err := e.fetchText(ctx, cur, provider, 8<<20)
		if err != nil {
			return "", "", err
		}
		if !strings.HasPrefix(strings.TrimSpace(text), "#EXTM3U") {
			return "", "", fmt.Errorf("这不是 m3u8 清单")
		}
		base, perr := url.Parse(cur)
		if perr != nil {
			return "", "", perr
		}
		next, ok := pickVariant(text, base)
		if !ok {
			return text, cur, nil
		}
		cur = next
	}
	return "", "", fmt.Errorf("多码率清单嵌套过深")
}

// pickVariant 在多码率清单里挑码率最高的一条（找不到就原样返回 false）。
func pickVariant(body string, base *url.URL) (string, bool) {
	if !strings.Contains(body, "#EXT-X-STREAM-INF") {
		return "", false
	}
	lines := strings.Split(body, "\n")
	best, bestBW := "", -1
	for i, ln := range lines {
		if !strings.HasPrefix(strings.TrimSpace(ln), "#EXT-X-STREAM-INF") {
			continue
		}
		bw := 0
		if m := bandwidthRe.FindStringSubmatch(ln); m != nil {
			bw, _ = strconv.Atoi(m[1])
		}
		for j := i + 1; j < len(lines); j++ {
			v := strings.TrimSpace(lines[j])
			if v == "" || strings.HasPrefix(v, "#") {
				continue
			}
			if bw > bestBW {
				bestBW, best = bw, v
			}
			break
		}
	}
	if best == "" {
		return "", false
	}
	ref, err := url.Parse(best)
	if err != nil {
		return "", false
	}
	return base.ResolveReference(ref).String(), true
}

type hlsSegment struct {
	URL  string
	Seq  int
	Key  string // 空表示不加密
	IV   []byte // 显式 IV；空则用序号推
	Init bool
}

// parseMediaPlaylist 解析分段清单，顺便把 #EXT-X-KEY / #EXT-X-MAP 带上。
func parseMediaPlaylist(body, playlistURL string) ([]hlsSegment, error) {
	base, err := url.Parse(playlistURL)
	if err != nil {
		return nil, err
	}
	abs := func(ref string) string {
		u, err := url.Parse(strings.TrimSpace(ref))
		if err != nil {
			return ref
		}
		return base.ResolveReference(u).String()
	}

	seq := 0
	if i := strings.Index(body, "#EXT-X-MEDIA-SEQUENCE:"); i >= 0 {
		rest := body[i+len("#EXT-X-MEDIA-SEQUENCE:"):]
		if j := strings.IndexByte(rest, '\n'); j >= 0 {
			rest = rest[:j]
		}
		seq = atoiSafe(rest)
	}

	var (
		out    []hlsSegment
		keyURI string
		keyIV  []byte
		init   string
	)
	for _, ln := range strings.Split(body, "\n") {
		t := strings.TrimSpace(ln)
		switch {
		case t == "":
		case strings.HasPrefix(t, "#EXT-X-KEY:"):
			attrs := parseAttrs(t)
			if strings.EqualFold(attrs["METHOD"], "AES-128") && attrs["URI"] != "" {
				keyURI = abs(attrs["URI"])
			} else {
				keyURI = ""
			}
			keyIV = nil
			if iv, err := parseIV(attrs["IV"]); err == nil && len(iv) > 0 {
				keyIV = iv
			}
		case strings.HasPrefix(t, "#EXT-X-MAP:"):
			attrs := parseAttrs(t)
			if attrs["URI"] != "" {
				init = abs(attrs["URI"])
			}
		case strings.HasPrefix(t, "#"):
		default:
			if init != "" {
				out = append(out, hlsSegment{URL: init, Seq: seq, Key: keyURI, IV: keyIV, Init: true})
				init = ""
			}
			out = append(out, hlsSegment{URL: abs(t), Seq: seq, Key: keyURI, IV: keyIV})
			seq++
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("清单里没有任何分段")
	}
	return out, nil
}

// parseAttrs 解析 `METHOD=AES-128,URI="key.key",IV=0x00` 这种属性串。
func parseAttrs(line string) map[string]string {
	out := map[string]string{}
	if i := strings.IndexByte(line, ':'); i >= 0 {
		line = line[i+1:]
	}
	var cur strings.Builder
	flush := func() {
		s := strings.TrimSpace(cur.String())
		cur.Reset()
		if s == "" {
			return
		}
		k, v, ok := strings.Cut(s, "=")
		if !ok {
			return
		}
		out[strings.TrimSpace(k)] = strings.Trim(strings.TrimSpace(v), `"`)
	}
	inQuote := false
	for _, r := range line {
		switch {
		case r == '"':
			inQuote = !inQuote
			cur.WriteRune(r)
		case r == ',' && !inQuote:
			flush()
		default:
			cur.WriteRune(r)
		}
	}
	flush()
	return out
}

func parseIV(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, nil
	}
	s = strings.TrimPrefix(strings.TrimPrefix(s, "0x"), "0X")
	if len(s)%2 == 1 {
		s = "0" + s
	}
	return hex.DecodeString(s)
}

// saveHLS 逐段下载并拼接。加密段用清单里的 key 解，边下边解，不落中间文件。
func (e *Engine) saveHLS(ctx context.Context, body, playlistURL, provider string, w io.Writer, progress func(int, string)) error {
	segs, err := parseMediaPlaylist(body, playlistURL)
	if err != nil {
		return err
	}
	keys := map[string][]byte{}
	var written int64
	for i, seg := range segs {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		data, err := e.fetchBytes(ctx, seg.URL, provider)
		if err != nil {
			return fmt.Errorf("第 %d 段下载失败：%w", i+1, err)
		}
		if seg.Key != "" {
			key, ok := keys[seg.Key]
			if !ok {
				key, err = e.fetchBytes(ctx, seg.Key, provider)
				if err != nil {
					return fmt.Errorf("取解密密钥失败：%w", err)
				}
				if len(key) != 16 {
					return fmt.Errorf("解密密钥长度不对（%d 字节，应该是 16）", len(key))
				}
				keys[seg.Key] = key
			}
			iv := seg.IV
			if len(iv) == 0 {
				iv = make([]byte, 16)
				binary.BigEndian.PutUint64(iv[8:], uint64(seg.Seq))
			}
			data, err = decryptAES128(data, key, iv)
			if err != nil {
				return fmt.Errorf("第 %d 段解密失败：%w", i+1, err)
			}
		}
		if _, err := w.Write(data); err != nil {
			return err
		}
		written += int64(len(data))
		if progress != nil {
			pct := (i + 1) * 100 / len(segs)
			if pct > 99 {
				pct = 99
			}
			progress(pct, fmt.Sprintf("%d/%d 段 · %s", i+1, len(segs), humanSize(written)))
		}
	}
	if progress != nil {
		progress(100, humanSize(written))
	}
	return nil
}

func (e *Engine) fetchBytes(ctx context.Context, u, provider string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	e.applySourceHeaders(req, provider)
	resp, err := e.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("源站返回 %d", resp.StatusCode)
	}
	// 单个分段 64MB 上限：正常片子一段几 MB，超过这个数说明地址配错了
	return io.ReadAll(io.LimitReader(resp.Body, 64<<20))
}

func decryptAES128(data, key, iv []byte) ([]byte, error) {
	if len(data) == 0 {
		return data, nil
	}
	if len(data)%aes.BlockSize != 0 {
		return nil, fmt.Errorf("分段长度不是 16 的整数倍")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	ivb := make([]byte, aes.BlockSize)
	copy(ivb, iv)
	out := make([]byte, len(data))
	cipher.NewCBCDecrypter(block, ivb).CryptBlocks(out, data)
	// 去 PKCS#7 填充。实践里大量采集站的分段本来就没填（明文恰是 16 的倍数），
	// 无条件按末字节剥会把末字节落在 1..16 的段随机截尾（约 6%/段，表现为花屏）。
	// 只有「最后 n 字节全部等于 n」这个合法填充形状才剥。
	if n := int(out[len(out)-1]); n > 0 && n <= aes.BlockSize && n <= len(out) {
		valid := true
		for _, b := range out[len(out)-n:] {
			if int(b) != n {
				valid = false
				break
			}
		}
		if valid {
			out = out[:len(out)-n]
		}
	}
	return out, nil
}

func extFromContentType(ct, upstream string) string {
	ct = strings.ToLower(ct)
	switch {
	case strings.Contains(ct, "mpegurl"):
		return "ts"
	case strings.Contains(ct, "mp4"), strings.Contains(ct, "m4v"):
		return "mp4"
	case strings.Contains(ct, "mpeg"), strings.Contains(ct, "mp3"):
		return "mp3"
	case strings.Contains(ct, "flac"):
		return "flac"
	case strings.Contains(ct, "m4a"), strings.Contains(ct, "aac"):
		return "m4a"
	}
	if u, err := url.Parse(upstream); err == nil {
		switch e := strings.ToLower(path.Ext(u.Path)); e {
		case ".mp4":
			return "mp4"
		case ".m4a":
			return "m4a"
		case ".mp3":
			return "mp3"
		case ".flac":
			return "flac"
		case ".m3u8":
			return "ts"
		}
	}
	return "mp4"
}

func humanSize(n int64) string {
	if n <= 0 {
		return "未知大小"
	}
	const unit = 1024
	if n < unit {
		return strconv.FormatInt(n, 10) + " B"
	}
	units := []string{"KB", "MB", "GB", "TB"}
	f := float64(n)
	i := -1
	for f >= unit && i < len(units)-1 {
		f /= unit
		i++
	}
	return fmt.Sprintf("%.1f %s", f, units[i])
}
