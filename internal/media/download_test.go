package media

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jiyueji/LookSaver/internal/config"
)

func pkcs7(data []byte, block int) []byte {
	n := block - len(data)%block
	return append(data, bytes.Repeat([]byte{byte(n)}, n)...)
}

func encryptAES128(t *testing.T, plain, key, iv []byte) []byte {
	t.Helper()
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	in := pkcs7(plain, aes.BlockSize)
	out := make([]byte, len(in))
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(out, in)
	return out
}

// 加密的分段要能解开，解错了表现是「下下来能播 1 秒就花屏」。
func TestDecryptAES128(t *testing.T) {
	key := []byte("0123456789abcdef")
	iv := make([]byte, 16)
	plain := []byte("MOCK-SEGMENT-CONTENT-0123456789")
	enc := encryptAES128(t, plain, key, iv)

	got, err := decryptAES128(enc, key, iv)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, plain) {
		t.Fatalf("解密结果 = %q，想要 %q", got, plain)
	}
}

func TestParseMediaPlaylist(t *testing.T) {
	body := strings.Join([]string{
		"#EXTM3U",
		"#EXT-X-TARGETDURATION:6",
		`#EXT-X-KEY:METHOD=AES-128,URI="key.bin",IV=0x000102030405060708090a0b0c0d0e0f`,
		"#EXTINF:6.0,",
		"seg0.ts",
		"#EXTINF:6.0,",
		"https://cdn.example.com/abs/seg1.ts",
	}, "\n")
	segs, err := parseMediaPlaylist(body, "https://cdn.example.com/hls/movie/index.m3u8")
	if err != nil {
		t.Fatal(err)
	}
	if len(segs) != 2 {
		t.Fatalf("分段数 = %d，想要 2", len(segs))
	}
	if segs[0].URL != "https://cdn.example.com/hls/movie/seg0.ts" {
		t.Errorf("相对分段没解析成绝对地址：%s", segs[0].URL)
	}
	if segs[0].Key != "https://cdn.example.com/hls/movie/key.bin" {
		t.Errorf("密钥地址 = %q", segs[0].Key)
	}
	if len(segs[1].IV) != 16 {
		t.Errorf("显式 IV 没解析出来：%v", segs[1].IV)
	}
	if segs[1].Seq != 1 {
		t.Errorf("序号 = %d，想要 1（默认 IV 靠它推）", segs[1].Seq)
	}
}

// 多码率清单要挑码率最高的一条，否则用户明明能看 4K，下下来是 360p。
func TestPickVariantPrefersHighestBandwidth(t *testing.T) {
	body := strings.Join([]string{
		"#EXTM3U",
		"#EXT-X-STREAM-INF:BANDWIDTH=400000,RESOLUTION=640x360",
		"low/index.m3u8",
		"#EXT-X-STREAM-INF:BANDWIDTH=4000000,RESOLUTION=1920x1080",
		"high/index.m3u8",
	}, "\n")
	base := mustURL("https://cdn.example.com/hls/movie/master.m3u8")
	got, ok := pickVariant(body, base)
	if !ok {
		t.Fatal("没认出多码率清单")
	}
	if got != "https://cdn.example.com/hls/movie/high/index.m3u8" {
		t.Errorf("挑中的是 %q", got)
	}
}

// 端到端：多码率 → 加密分片 → 拼成一个文件，内容要与原始明文一致。
func TestSaveEpisodeHLS(t *testing.T) {
	key := []byte("abcdefghijklmnop")
	iv := make([]byte, 16)
	if _, err := rand.Read(iv); err != nil {
		t.Fatal(err)
	}
	parts := [][]byte{
		[]byte("SEGMENT-ZERO-CONTENT"),
		[]byte("SEGMENT-ONE-CONTENT-LONGER"),
	}
	enc := make([][]byte, len(parts))
	for i, p := range parts {
		enc[i] = encryptAES128(t, p, key, iv)
	}

	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	defer srv.Close()

	mux.HandleFunc("/master.m3u8", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		_, _ = w.Write([]byte("#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=400000\nlow.m3u8\n#EXT-X-STREAM-INF:BANDWIDTH=3000000\nhigh.m3u8\n"))
	})
	mux.HandleFunc("/high.m3u8", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		_, _ = w.Write([]byte("#EXTM3U\n#EXT-X-TARGETDURATION:6\n" +
			`#EXT-X-KEY:METHOD=AES-128,URI="key.bin",IV=0x` + hex.EncodeToString(iv) + "\n" +
			"#EXTINF:6.0,\nseg0.ts\n#EXTINF:6.0,\nseg1.ts\n#EXT-X-ENDLIST\n"))
	})
	mux.HandleFunc("/key.bin", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(key) })
	mux.HandleFunc("/seg0.ts", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(enc[0]) })
	mux.HandleFunc("/seg1.ts", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(enc[1]) })
	mux.HandleFunc("/low.m3u8", func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })

	e := &Engine{cfg: &config.Config{}, client: srv.Client()}
	var buf bytes.Buffer
	ext, err := e.SaveEpisode(context.Background(), EpisodeRef{
		ItemTitle: "漫长的季节", EpTitle: "第01集", Provider: "测试源",
		URL: srv.URL + "/master.m3u8",
	}, &buf, nil)
	if err != nil {
		t.Fatal(err)
	}
	if ext != "ts" {
		t.Errorf("扩展名 = %q，想要 ts", ext)
	}
	want := append(append([]byte{}, parts[0]...), parts[1]...)
	if !bytes.Equal(buf.Bytes(), want) {
		t.Fatalf("拼出来的内容不对：%q", buf.String())
	}
}

func TestEpisodeRefTitle(t *testing.T) {
	cases := []struct{ item, ep, want string }{
		{"漫长的季节", "第01集", "漫长的季节 第01集"},
		{"晴天", "晴天", "晴天"},
		{"流浪地球2", "", "流浪地球2"},
		{"漫长的季节", "第01集 上", "漫长的季节 第01集 上"},
	}
	for _, c := range cases {
		if got := (EpisodeRef{ItemTitle: c.item, EpTitle: c.ep}).Title(); got != c.want {
			t.Errorf("Title(%q,%q) = %q，想要 %q", c.item, c.ep, got, c.want)
		}
	}
}
