package media

import (
	"context"
	"testing"
)

// 单仓配置：只挑出 http 的采集接口，csp_ / jar / 外部播放器一律跳过。
func TestParseTVBoxSingle(t *testing.T) {
	raw := `{
	  "sites": [
	    {"key":"a","name":"甲站","type":0,"api":"http://a.example.com/api.php/provide/vod/?ac=detail"},
	    {"key":"b","name":"乙站","type":1,"api":"https://b.example.com/api.php/provide/vod/from/bm3u8"},
	    {"key":"c","name":"自写源","type":3,"api":"csp_AppYsV2"},
	    {"key":"d","name":"播放器","type":4,"api":"http://player.example.com/"},
	    {"key":"e","name":"脚本","type":0,"api":"https://x.example.com/latest.js"},
	    {"key":"f","name":"重复甲","type":0,"api":"http://a.example.com/api.php/provide/vod"}
	  ]
	}`
	imp := TVBoxImport{}
	seen, bases := map[string]bool{}, map[string]bool{}
	parseTVBoxDoc(context.Background(), nil, []byte(raw), "", 0, &imp, seen, bases)

	if len(imp.Sites) != 2 {
		t.Fatalf("该收 2 条，实际 %d：%+v", len(imp.Sites), imp.Sites)
	}
	if imp.Sites[0].Base != "http://a.example.com/api.php/provide/vod" {
		t.Errorf("查询串没去掉：%s", imp.Sites[0].Base)
	}
	if imp.Sites[1].Base != "https://b.example.com/api.php/provide/vod/from/bm3u8" {
		t.Errorf("from 子路径该保留：%s", imp.Sites[1].Base)
	}
	// csp_、type4、.js、重复，一共跳 4 条
	if imp.Skipped != 4 {
		t.Errorf("跳过数该是 4，实际 %d", imp.Skipped)
	}
}

// 裸数组也是常见写法（就是一堆 {name, api}）。
func TestParseTVBoxArray(t *testing.T) {
	raw := `[{"name":"甲","api":"http://a.example.com/api.php/provide/vod"}]`
	imp := TVBoxImport{}
	parseTVBoxDoc(context.Background(), nil, []byte(raw), "", 0, &imp, map[string]bool{}, map[string]bool{})
	if len(imp.Sites) != 1 || imp.Sites[0].Name != "甲" {
		t.Fatalf("裸数组没解析出来：%+v", imp.Sites)
	}
}

// 多仓配置只给了仓库链接：要计数，并把仓名带进站点前缀（嵌套读网络，这里只验计数）。
func TestParseTVBoxWarehouseCount(t *testing.T) {
	raw := `{"urls":[{"name":"仓一","url":"http://127.0.0.1:1/a.json"},{"name":"仓二","url":"http://127.0.0.1:1/b.json"}]}`
	imp := TVBoxImport{}
	parseTVBoxDoc(context.Background(), nil, []byte(raw), "", 0, &imp, map[string]bool{}, map[string]bool{})
	if imp.Warehouses != 2 {
		t.Fatalf("仓数该是 2，实际 %d", imp.Warehouses)
	}
}

// GitHub 的网页地址要换成能直接取到文件的地址，否则拿回来一定是 HTML。
func TestNormalizeConfigURL(t *testing.T) {
	cases := map[string]string{
		"https://github.com/u/r/blob/main/a.json":    "https://raw.githubusercontent.com/u/r/main/a.json",
		"https://github.com/u/r":                     "https://raw.githubusercontent.com/u/r/main/tvboxmuti.json",
		"github.com/u/r":                             "https://raw.githubusercontent.com/u/r/main/tvboxmuti.json",
		"https://gitlab.com/u/r/-/blob/main/a.json":  "https://gitlab.com/u/r/-/raw/main/a.json",
		"http://api.example.com/api.php/provide/vod": "http://api.example.com/api.php/provide/vod",
	}
	for in, want := range cases {
		if got := normalizeConfigURL(in); got != want {
			t.Errorf("%s → %s，期望 %s", in, got, want)
		}
	}
}
