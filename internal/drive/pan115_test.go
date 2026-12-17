package drive

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func new115Fixture(t *testing.T) (*pan115, *httptest.Server) {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/files", func(w http.ResponseWriter, r *http.Request) {
		cid := r.URL.Query().Get("cid")
		switch cid {
		case "0":
			// 根目录下有一个「书库」目录：fid=0、cid 是它自己的 id
			w.Write([]byte(`{"state":true,"data":[{"fid":0,"cid":"11","file_name":"书库","is_dir":1}]}`))
		case "11":
			w.Write([]byte(`{"state":true,"data":[{"fid":0,"cid":"12","file_name":"新书","is_dir":1}]}`))
		default:
			w.Write([]byte(`{"state":true,"data":[]}`))
		}
	})
	mux.HandleFunc("/user/space_info", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"state":true,"data":{"all_total":{"size":1099511627776},"all_use":{"size":10995116277}}}`))
	})
	mux.HandleFunc("/share/snap", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"state":true,"data":{"share_id":555,"share_title":"诡秘之主",
"receive_id":888,
"file_list":[{"fid":1001,"file_name":"诡秘之主.txt","file_size":"1024","is_dir":0},
{"fid":1002,"file_name":"诡秘之主 2.txt","file_size":"2048","is_dir":0}]}}`))
	})
	mux.HandleFunc("/share/receive", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.Form.Get("share_id") == "" || r.Form.Get("file_id") == "" || r.Form.Get("receive_id") == "" {
			w.Write([]byte(`{"state":false,"error":"参数错误","errno":2}`))
			return
		}
		w.Write([]byte(`{"state":true}`))
	})
	mux.HandleFunc("/files/add", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"state":true,"cid":"99"}`))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	p := new115("UID=1; CID=2; SEID=3; KID=4")
	p.base = srv.URL
	return p, srv
}

func Test115Check(t *testing.T) {
	p, _ := new115Fixture(t)
	info, err := p.Check(context.Background())
	if err != nil {
		t.Fatalf("Check 失败：%v", err)
	}
	if info.Total != 1099511627776 || info.Used != 10995116277 {
		t.Fatalf("容量不对：%+v", info)
	}
}

func Test115Share(t *testing.T) {
	p, _ := new115Fixture(t)
	sh, err := p.Share(context.Background(), "https://115.com/s/sw123abc?password=4k2m", "4k2m")
	if err != nil {
		t.Fatalf("Share 失败：%v", err)
	}
	if sh.PwdID != "555" {
		t.Fatalf("share_id 不对：%q", sh.PwdID)
	}
	if len(sh.Items) != 2 || sh.Items[0].FID != "1001" {
		t.Fatalf("文件解析不对：%+v", sh.Items)
	}
	if sh.Items[0].Token != "888" {
		t.Fatalf("receive_id 没带进 Token：%+v", sh.Items[0])
	}
}

func Test115ShareInvalid(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/share/snap", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"state":false,"error":"分享已失效","errno":4100003}`))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	p := new115("UID=1")
	p.base = srv.URL

	_, err := p.Share(context.Background(), "https://115.com/s/sw123abc", "")
	if e, ok := err.(*Error); !ok || e.Code != CodeShareInvalid {
		t.Fatalf("应该是分享失效，实际：%v", err)
	}
}

func Test115SaveWithNestedDir(t *testing.T) {
	p, _ := new115Fixture(t)
	n, err := p.Save(context.Background(), "https://115.com/s/sw123abc", "4k2m", "/书库/新书", nil)
	if err != nil {
		t.Fatalf("Save 失败：%v", err)
	}
	if n != 2 {
		t.Fatalf("保存条数不对：%d", n)
	}
	// 两次目录查询都应该命中已有目录，不该再建
	if cid, ok := p.dirCache["/书库/新书"]; !ok || cid != "12" {
		t.Fatalf("目录缓存不对：%v", p.dirCache)
	}
}

func Test115ListDirs(t *testing.T) {
	p, _ := new115Fixture(t)
	dirs, err := p.ListDirs(context.Background(), "/")
	if err != nil {
		t.Fatalf("ListDirs 失败：%v", err)
	}
	if len(dirs) != 1 || dirs[0].Name != "书库" || dirs[0].FID != "/书库" {
		t.Fatalf("目录不对：%+v", dirs)
	}
}

func Test115ShareCode(t *testing.T) {
	for in, want := range map[string]string{
		"https://115.com/s/sw123abc":               "sw123abc",
		"https://115.com/s/sw123abc?password=1x2y": "sw123abc",
		"https://115cdn.com/s/swxyz":               "swxyz",
	} {
		got, err := pan115ShareCode(in)
		if err != nil || got != want {
			t.Fatalf("%s → %q, %v（期望 %q）", in, got, err, want)
		}
	}
	if _, err := pan115ShareCode("https://pan.baidu.com/s/1abc"); err == nil {
		t.Fatalf("百度链接应该被拒")
	}
}
