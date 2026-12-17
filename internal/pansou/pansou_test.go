package pansou

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const sampleBody = `{"code":0,"message":"success","data":{"total":3,
 "merged_by_type":{
  "quark":[{"url":"https://pan.quark.cn/s/abc","password":"4f2a","note":"胜意昭华（2026）4K S01E01 E15","datetime":"2026-12-15","source":"tg:Quark_Movies"}],
  "baidu":[{"url":"https://pan.baidu.com/s/1xyz","password":"","note":"单身情歌 无损 FLAC 专辑","datetime":"2026-12-14","source":"tg:Music"}],
  "magnet":[{"url":"magnet:?xt=urn:btih:deadbeef","password":"","note":"同一个片子 磁力"}]}}}`

func TestSearchParsesMergedByType(t *testing.T) {
	var gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/search" {
			t.Errorf("路径不对：%s", r.URL.Path)
		}
		gotQuery = r.URL.Query().Get("kw")
		_, _ = w.Write([]byte(sampleBody))
	}))
	defer srv.Close()

	c := New(srv.URL, srv.Client())
	items, err := c.Search(context.Background(), "胜意昭华")
	if err != nil {
		t.Fatalf("搜索失败：%v", err)
	}
	if gotQuery != "胜意昭华" {
		t.Fatalf("关键词没传对：%q", gotQuery)
	}
	// 磁力链不是网盘，应该被丢掉
	if len(items) != 2 {
		t.Fatalf("想要 2 条，拿到 %d 条：%+v", len(items), items)
	}
	byDrive := map[string]Item{}
	for _, it := range items {
		byDrive[it.Drive] = it
	}
	q, ok := byDrive["quark"]
	if !ok {
		t.Fatalf("夸克那条丢了：%+v", items)
	}
	if q.Passcode != "4f2a" || q.Source != "tg:Quark_Movies" {
		t.Fatalf("夸克字段不对：%+v", q)
	}
	if !strings.Contains(q.Title, "胜意昭华") {
		t.Fatalf("标题没取到：%q", q.Title)
	}
	if !strings.HasPrefix(byDrive["baidu"].Title, "单身情歌") {
		t.Fatalf("百度标题不对：%q", byDrive["baidu"].Title)
	}
}

func TestSearchCachesResult(t *testing.T) {
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		_, _ = w.Write([]byte(sampleBody))
	}))
	defer srv.Close()

	c := New(srv.URL, srv.Client())
	for i := 0; i < 3; i++ {
		if _, err := c.Search(context.Background(), "三体"); err != nil {
			t.Fatalf("第 %d 次失败：%v", i+1, err)
		}
	}
	if hits != 1 {
		t.Fatalf("同一关键词应该只打一次上游，实际 %d 次", hits)
	}
}

func TestSearchReportsErrorCode(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"code":7,"message":"关键词太短"}`))
	}))
	defer srv.Close()

	_, err := New(srv.URL, srv.Client()).Search(context.Background(), "a")
	if err == nil || !strings.Contains(err.Error(), "关键词太短") {
		t.Fatalf("应该把上游错误带出来，实际：%v", err)
	}
}

func TestGuessKind(t *testing.T) {
	cases := []struct{ title, want string }{
		{"胜意昭华（2026）4K S01E01", "tv"},
		{"某电影 1080p 蓝光原盘", "tv"},
		{"林志炫 单身情歌 无损 FLAC", "music"},
		{"周杰伦 专辑 全集", "music"},
		{"三体 全集 epub mobi", "book"},
		{"", "book"},
	}
	for _, c := range cases {
		if got := GuessKind(c.title); got != c.want {
			t.Errorf("GuessKind(%q) = %q，想要 %q", c.title, got, c.want)
		}
	}
}
