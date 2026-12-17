package media

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

// 采集站的字段类型各家不一样：同一个 vod_score_all，有的给字符串，有的给数字。
// 严格按 string 解会让整条列表解析失败，用户只看到「不是标准采集 JSON」。
func TestCMSItemToleratesMixedTypes(t *testing.T) {
	body := `{"code":1,"list":[{
		"vod_id":101,
		"vod_name":"示例 · 三体",
		"vod_pic":"http://x/p.jpg",
		"vod_year":2024,
		"type_name":"国产剧",
		"vod_remarks":"更新至12集",
		"vod_score":9.1,
		"vod_score_all":9.1,
		"vod_total":12,
		"vod_isend":0,
		"vod_actor":"甲,乙",
		"vod_director":"丙",
		"vod_content":"<p>简介</p>",
		"vod_play_from":"m3u8",
		"vod_play_url":"第01集$http://x/1.m3u8#第02集$http://x/2.m3u8"
	}]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()

	p := newCMS(SourceConfig{Name: "混合类型", Type: "cms", Base: srv.URL}, srv.Client())
	items, err := p.Search(context.Background(), "三体")
	if err != nil {
		t.Fatalf("数字字段不该让搜索失败：%v", err)
	}
	if len(items) != 1 {
		t.Fatalf("期望 1 条，拿到 %d", len(items))
	}
	it := items[0]
	if it.Title != "示例 · 三体" || it.Year != 2024 || it.Rating != 9.1 {
		t.Fatalf("字段没解析对：%+v", it)
	}
	if len(it.Editions) != 1 || len(it.Editions[0].Episodes) != 2 {
		t.Fatalf("线路/选集没解析对：%+v", it.Editions)
	}
}

// 站点连通但返回网页时，错误要说人话，别只说 JSON 解析失败。
func TestCMSHTMLResponse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<!doctype html><html>404</html>"))
	}))
	defer srv.Close()
	p := newCMS(SourceConfig{Name: "网页", Type: "cms", Base: srv.URL}, srv.Client())
	if _, err := p.Search(context.Background(), "三体"); err == nil {
		t.Fatal("返回网页时应当报错")
	}
}
