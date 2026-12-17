package media

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// 采集站后台给的是一整条接口地址，本站要按「站根」拼；
// 两种写法都得落到同一个请求上，否则用户粘对了反而搜不到。
func TestCMSSearchURL(t *testing.T) {
	cases := []struct{ base, want string }{
		// 只填站根
		{"http://a.example.com", "http://a.example.com/api.php/provide/vod/?ac=detail&pg=1&wd=%E4%B8%89%E4%BD%93"},
		{"http://a.example.com/", "http://a.example.com/api.php/provide/vod/?ac=detail&pg=1&wd=%E4%B8%89%E4%BD%93"},
		// 直接粘后台的完整接口（最常踩的坑）
		{"http://a.example.com/api.php/provide/vod", "http://a.example.com/api.php/provide/vod/?ac=detail&pg=1&wd=%E4%B8%89%E4%BD%93"},
		{"http://a.example.com/api.php/provide/vod/", "http://a.example.com/api.php/provide/vod/?ac=detail&pg=1&wd=%E4%B8%89%E4%BD%93"},
		// 带播放器过滤的
		{"http://a.example.com/api.php/provide/vod/from/lzm3u8", "http://a.example.com/api.php/provide/vod/from/lzm3u8/?ac=detail&pg=1&wd=%E4%B8%89%E4%BD%93"},
		// 带子目录部署
		{"http://a.example.com/api/api.php/provide/vod", "http://a.example.com/api/api.php/provide/vod/?ac=detail&pg=1&wd=%E4%B8%89%E4%BD%93"},
		// 粘进来时带了查询串
		{"http://a.example.com/api.php/provide/vod?ac=list", "http://a.example.com/api.php/provide/vod/?ac=detail&pg=1&wd=%E4%B8%89%E4%BD%93"},
	}
	for _, c := range cases {
		if got := cmsSearchURL(c.base, "三体"); got != c.want {
			t.Errorf("base=%q\n got %q\nwant %q", c.base, got, c.want)
		}
	}
}

func TestCMSFeedParts(t *testing.T) {
	root, extra := cmsFeed("http://a.example.com/api.php/provide/vod/from/lzm3u8")
	if root != "http://a.example.com" || extra != "from/lzm3u8" {
		t.Fatalf("root=%q extra=%q", root, extra)
	}
	if root, extra := cmsFeed("https://b.example.com:8443"); root != "https://b.example.com:8443" || extra != "" {
		t.Fatalf("纯站根解析错了：root=%q extra=%q", root, extra)
	}
}

// 填完整接口地址时，服务端应当只收到一次正确路径的请求。
func TestCMSSearchWithFullAPIToken(t *testing.T) {
	var paths []string
	var query string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		query = r.URL.RawQuery
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":1,"list":[{"vod_id":1,"vod_name":"示例 · 三体","vod_play_from":"m3u8","vod_play_url":"第1集$http://x/1.m3u8"}]}`))
	}))
	defer srv.Close()

	p := newCMS(SourceConfig{Name: "t", Type: "cms", Base: srv.URL + "/api.php/provide/vod"}, srv.Client())
	items, err := p.Search(context.Background(), "三体")
	if err != nil {
		t.Fatalf("搜索失败：%v", err)
	}
	if len(items) != 1 {
		t.Fatalf("期望 1 条，拿到 %d 条", len(items))
	}
	if len(paths) != 1 || paths[0] != "/api.php/provide/vod/" {
		t.Fatalf("请求路径不对：%v", paths)
	}
	if !strings.Contains(query, "ac=detail") || !strings.Contains(query, "wd=%E4%B8%89%E4%BD%93") {
		t.Fatalf("查询串不对：%s", query)
	}
}

// 保存源的校验：脚本地址、缺 key 这些要在保存那一刻就报出来。
func TestValidateSource(t *testing.T) {
	bad := []SourceConfig{
		{Name: "", Type: "cms", Base: "http://a.example.com"},
		{Name: "无协议", Type: "cms", Base: "a.example.com"},
		{Name: "脚本当接口", Type: "music", Base: "https://gh-proxy.org/raw.githubusercontent.com/x/y/main/changqing/latest.js"},
		{Name: "缺 key", Type: "jellyfin", Base: "http://a.example.com"},
		{Name: "缺账号", Type: "subsonic", Base: "http://a.example.com"},
		{Name: "未知类型", Type: "ftp", Base: "http://a.example.com"},
	}
	for _, s := range bad {
		if err := ValidateSource(s); err == nil {
			t.Errorf("这种配置本该被挡下来：%+v", s)
		}
	}
	good := []SourceConfig{
		{Name: "采集站", Type: "cms", Base: "http://a.example.com/api.php/provide/vod"},
		{Name: "音乐接口", Type: "music", Base: "http://127.0.0.1:3000", Level: "lossless"},
		{Name: "Jellyfin", Type: "jellyfin", Base: "http://a.example.com:8096", Token: "k"},
		{Name: "Navidrome", Type: "subsonic", Base: "http://a.example.com", User: "u", Password: "p"},
		{Name: "分享库", Type: "shares"},
	}
	for _, s := range good {
		if err := ValidateSource(s); err != nil {
			t.Errorf("这种配置应当通过：%+v → %v", s, err)
		}
	}
}

func TestMusicScriptDetected(t *testing.T) {
	p := newMusic(SourceConfig{Name: "x", Type: "music", Base: "https://example.com/a/latest.js"}, http.DefaultClient)
	if _, err := p.Search(context.Background(), "晴天"); err != ErrMusicScript {
		t.Fatalf("期望 ErrMusicScript，拿到 %v", err)
	}
}
