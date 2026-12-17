package drive

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const baiduShareHTML = `<!DOCTYPE html><html><head><title>《诡秘之主》- 百度网盘</title></head>
<body><script>
window.yunData = {"shareid":123456,"share_uk":"98765","randsk":"RANDSK123",
"file_list":[{"fs_id":111,"server_filename":"诡秘之主.txt","isdir":0,"size":1024,"path":"/诡秘之主.txt"},
{"fs_id":222,"server_filename":"诡秘之主 精校版.txt","isdir":0,"size":2048,"path":"/诡秘之主 精校版.txt"}]};
</script></body></html>`

func newBaiduFixture(t *testing.T) (*baidu, *httptest.Server) {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/quota", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"errno":0,"total":2199023255552,"used":1099511627776}`))
	})
	mux.HandleFunc("/rest/2.0/xpan/nas", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"errno":0,"baidu_name":"测试号"}`))
	})
	mux.HandleFunc("/s/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write([]byte(baiduShareHTML))
	})
	// 提取码校验：真实百度只认这一步发的 randsk（再带在 Cookie 里打开分享页），
	// 以前把 pwd 拼在 URL 上，页面永远停在「请输入提取码」。
	mux.HandleFunc("/share/verify", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.Form.Get("pwd") != "4k2m" {
			w.Write([]byte(`{"errno":190,"errmsg":"提取码错误"}`))
			return
		}
		w.Write([]byte(`{"errno":0,"randsk":"RANDSK_FROM_VERIFY"}`))
	})
	mux.HandleFunc("/api/gettemplatevariable", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"errno":0,"result":{"bdstoken":"TOKEN123"}}`))
	})
	mux.HandleFunc("/api/list", func(w http.ResponseWriter, r *http.Request) {
		dir := r.URL.Query().Get("dir")
		if dir == "/" {
			w.Write([]byte(`{"errno":0,"list":[{"fs_id":9,"server_filename":"书库","isdir":1,"path":"/书库"}]}`))
			return
		}
		// 中文路径必须带前导斜杠才认（真实百度对「我的资源」不带斜杠会回 errno=-7）
		if dir == "/我的资源" {
			w.Write([]byte(`{"errno":0,"list":[{"fs_id":10,"server_filename":"小说","isdir":1,"path":"/我的资源/小说"}]}`))
			return
		}
		w.Write([]byte(`{"errno":0,"list":[]}`))
	})
	mux.HandleFunc("/api/create", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"errno":0}`))
	})
	mux.HandleFunc("/share/transfer", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.Form.Get("fsidlist") == "" || r.Form.Get("path") == "" {
			w.Write([]byte(`{"errno":2,"errmsg":"参数错误"}`))
			return
		}
		w.Write([]byte(`{"errno":0}`))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	b := newBaidu("BDUSS=abc; STOKEN=def")
	b.base = srv.URL
	return b, srv
}

func TestBaiduCheck(t *testing.T) {
	b, _ := newBaiduFixture(t)
	info, err := b.Check(context.Background())
	if err != nil {
		t.Fatalf("Check 失败：%v", err)
	}
	if info.Total != 2199023255552 || info.Used != 1099511627776 {
		t.Fatalf("容量不对：%+v", info)
	}
	if info.Nickname != "测试号" {
		t.Fatalf("昵称不对：%q", info.Nickname)
	}
}

func TestBaiduShareParsesPage(t *testing.T) {
	b, _ := newBaiduFixture(t)
	sh, err := b.Share(context.Background(), "https://pan.baidu.com/s/1abcDEF?pwd=4k2m", "4k2m")
	if err != nil {
		t.Fatalf("Share 失败：%v", err)
	}
	if sh.PwdID != "123456" {
		t.Fatalf("shareid 不对：%q", sh.PwdID)
	}
	if len(sh.Items) != 2 {
		t.Fatalf("条目数不对：%d", len(sh.Items))
	}
	if sh.Items[0].FID != "111" || sh.Items[0].Name != "诡秘之主.txt" {
		t.Fatalf("条目解析不对：%+v", sh.Items[0])
	}
	if sh.Items[0].Token != "98765" {
		t.Fatalf("uk 没带进 Token：%+v", sh.Items[0])
	}
	if sh.Title != "诡秘之主" {
		t.Fatalf("标题没从书名号里取出来：%q", sh.Title)
	}
	if sh.Stoken != "RANDSK123" {
		t.Fatalf("randsk 不对：%q", sh.Stoken)
	}
}

func TestBaiduSharePasscodeNeeded(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/s/", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`<html><body>请输入提取码</body></html>`))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	b := newBaidu("BDUSS=abc")
	b.base = srv.URL

	_, err := b.Share(context.Background(), "https://pan.baidu.com/s/1abc", "")
	if e, ok := err.(*Error); !ok || e.Code != CodePasscodeNeeded {
		t.Fatalf("应该是要提取码，实际：%v", err)
	}
}

func TestBaiduSaveTransfers(t *testing.T) {
	b, _ := newBaiduFixture(t)
	n, err := b.Save(context.Background(), "https://pan.baidu.com/s/1abcDEF", "4k2m", "/书库/新书", []string{"111"})
	if err != nil {
		t.Fatalf("Save 失败：%v", err)
	}
	if n != 1 {
		t.Fatalf("保存条数不对：%d", n)
	}
}

func TestBaiduListDirs(t *testing.T) {
	b, _ := newBaiduFixture(t)
	dirs, err := b.ListDirs(context.Background(), "/")
	if err != nil {
		t.Fatalf("ListDirs 失败：%v", err)
	}
	if len(dirs) != 1 || dirs[0].Name != "书库" || dirs[0].FID != "/书库" {
		t.Fatalf("目录不对：%+v", dirs)
	}
}

// 接口里的路径统一是「无前导斜杠」，百度却只认带斜杠的 dir。
// 真机上不带斜杠会回 errno=-7，前端表现成「点选目录就报 502」。
func TestBaiduListDirsAddsLeadingSlash(t *testing.T) {
	b, _ := newBaiduFixture(t)
	dirs, err := b.ListDirs(context.Background(), "我的资源")
	if err != nil {
		t.Fatalf("中文目录列不出来：%v", err)
	}
	if len(dirs) != 1 || dirs[0].Name != "小说" || dirs[0].FID != "/我的资源/小说" {
		t.Fatalf("子目录不对：%+v", dirs)
	}
}

func TestBaiduSurl(t *testing.T) {
	cases := map[string]string{
		"https://pan.baidu.com/s/1abcDEF":         "1abcDEF",
		"https://pan.baidu.com/s/1abcDEF?pwd=x":   "1abcDEF",
		"https://pan.baidu.com/share/init?surl=1": "",
	}
	for in, want := range cases {
		got, err := baiduSurl(in)
		if want == "" {
			if err == nil {
				t.Fatalf("%s 应该被拒", in)
			}
			continue
		}
		if err != nil || got != want {
			t.Fatalf("%s → %q, %v（期望 %q）", in, got, err, want)
		}
	}
	if _, err := baiduSurl("https://pan.quark.cn/s/abc"); err == nil || !strings.Contains(err.Error(), "不是百度") {
		t.Fatalf("夸克链接应该被拒：%v", err)
	}
}
