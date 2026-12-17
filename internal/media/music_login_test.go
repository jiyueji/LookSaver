package media

// 音乐源的登录态：Cookie 要真的进到请求里，不然扫码/填写都只是存了个字符串。

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/jiyueji/LookSaver/internal/config"
)

// 兼容 NeteaseCloudMusicApi 的服务：这里只关心它有没有收到 Cookie
func TestMusicResolveSendsCookie(t *testing.T) {
	var gotCookie, gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotCookie = r.Header.Get("Cookie")
		gotPath = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":200,"data":[{"id":"186016","url":"http://example.com/a.mp3","br":320000}]}`))
	}))
	defer srv.Close()

	dir := t.TempDir()
	cfg := &config.Config{DBPath: filepath.Join(dir, "looksaver.db")}
	e := &Engine{cfg: cfg, client: srv.Client()}
	if err := e.SaveSources([]SourceConfig{{
		Name: "网易云", Type: "music", Base: srv.URL,
		Level: "exhigh", Enabled: true, Cookie: "MUSIC_U=abc123; __csrf=def",
	}}); err != nil {
		t.Fatalf("写入源配置失败: %v", err)
	}

	u, err := e.ResolveAudio(context.Background(), "网易云", "186016")
	if err != nil {
		t.Fatalf("解析直链失败: %v", err)
	}
	if u != "http://example.com/a.mp3" {
		t.Fatalf("直链不对: %s", u)
	}
	if gotPath != "/song/url/v1" {
		t.Fatalf("请求路径不对: %s", gotPath)
	}
	if gotCookie != "MUSIC_U=abc123; __csrf=def" {
		t.Fatalf("登录态没带过去，实际 Cookie=%q", gotCookie)
	}
}

// 没配 Cookie 时不要凭空造一个空的 Cookie 头
func TestMusicResolveNoCookieWhenUnset(t *testing.T) {
	var gotCookie string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotCookie = r.Header.Get("Cookie")
		_, _ = w.Write([]byte(`{"code":200,"data":[{"url":"http://example.com/b.mp3"}]}`))
	}))
	defer srv.Close()

	dir := t.TempDir()
	cfg := &config.Config{DBPath: filepath.Join(dir, "looksaver.db")}
	e := &Engine{cfg: cfg, client: srv.Client()}
	if err := e.SaveSources([]SourceConfig{{
		Name: "网易云", Type: "music", Base: srv.URL, Enabled: true,
	}}); err != nil {
		t.Fatalf("写入源配置失败: %v", err)
	}
	if _, err := e.ResolveAudio(context.Background(), "网易云", "1"); err != nil {
		t.Fatalf("解析直链失败: %v", err)
	}
	if gotCookie != "" {
		t.Fatalf("没登录却发了 Cookie=%q", gotCookie)
	}
}

// 二维码：网易那两个接口形状固定，这里守住「拿不到 key 要说人话」
func TestNeteaseQRNewRejectsEmptyKey(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"code":500,"unikey":""}`))
	}))
	defer srv.Close()

	e := &Engine{client: srv.Client()}
	// 直接打本地服务，绕开写死的网易域名
	if _, err := e.neteaseQRNewAt(context.Background(), srv.URL); err == nil {
		t.Fatal("空 unikey 应该报错")
	}
}

// 二维码状态：803 且响应里带 cookie 时要把 cookie 交出来
func TestNeteaseQRCheckConfirmedCookie(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/login/qrcode/client/login" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"code":803,"message":"授权登陆成功","cookie":"MUSIC_U=xyz; __csrf=1"}`))
	}))
	defer srv.Close()

	e := &Engine{client: srv.Client()}
	st, err := e.neteaseQRCheckAt(context.Background(), srv.URL, "k1")
	if err != nil {
		t.Fatalf("查询状态失败: %v", err)
	}
	if st.State != "confirmed" || st.Cookie != "MUSIC_U=xyz; __csrf=1" {
		t.Fatalf("状态不对: %+v", st)
	}
}
