package media

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// 一个最小的 Jellyfin：只有 /Items、/Shows/{id}/Episodes。
func TestJellyfinSearch(t *testing.T) {
	var gotKey string
	mux := http.NewServeMux()
	mux.HandleFunc("/Items", func(w http.ResponseWriter, r *http.Request) {
		gotKey = r.URL.Query().Get("api_key")
		if r.URL.Query().Get("searchTerm") == "" {
			t.Errorf("没带 searchTerm")
		}
		_ = json.NewEncoder(w).Encode(jfList{Items: []jfItem{
			{ID: "m1", Name: "流浪地球2", Type: "Movie", ProductionYear: 2023,
				CommunityRating: 8.3, RunTimeTicks: 173 * 10_000_000,
				ImageTags: map[string]string{"Primary": "tag"}},
			{ID: "s1", Name: "漫长的季节", Type: "Series", ProductionYear: 2023,
				CommunityRating: 9.4},
		}})
	})
	mux.HandleFunc("/Shows/s1/Episodes", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(jfList{Items: []jfItem{
			{ID: "e1", Name: "第 1 集", IndexNumber: 1},
			{ID: "e2", Name: "第 2 集", IndexNumber: 2},
		}})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	p := newJellyfin(SourceConfig{Name: "我的库", Type: "jellyfin", Base: srv.URL, Token: "k-123"}, srv.Client())
	items, err := p.Search(context.Background(), "流浪")
	if err != nil {
		t.Fatal(err)
	}
	if gotKey != "k-123" {
		t.Errorf("api_key 没带上：%q", gotKey)
	}
	if len(items) != 2 {
		t.Fatalf("期望 2 个作品，得到 %d", len(items))
	}

	movie := items[0]
	if movie.Kind != KindMovie || movie.Year != 2023 {
		t.Errorf("电影字段不对：%+v", movie)
	}
	if len(movie.Editions) != 1 || len(movie.Editions[0].Episodes) != 1 {
		t.Fatalf("电影该有 1 条线路 1 集")
	}
	if !strings.Contains(movie.Editions[0].Episodes[0].URL, "/Videos/m1/stream") {
		t.Errorf("播放地址不对：%s", movie.Editions[0].Episodes[0].URL)
	}
	if movie.Editions[0].Episodes[0].Duration != 173 {
		t.Errorf("时长换算错：%d", movie.Editions[0].Episodes[0].Duration)
	}
	if !strings.Contains(movie.Poster, "api_key=k-123") {
		t.Errorf("海报没带鉴权：%s", movie.Poster)
	}

	tv := items[1]
	if tv.Kind != KindTV {
		t.Errorf("剧集 kind 不对：%s", tv.Kind)
	}
	if n := len(tv.Editions[0].Episodes); n != 2 {
		t.Fatalf("该有 2 集，得到 %d", n)
	}
	if tv.Editions[0].Episodes[1].Title != "第 2 集" {
		t.Errorf("集标题不对：%s", tv.Editions[0].Episodes[1].Title)
	}
}

// Key 不对时要给出能看懂的话，而不是把 JSON 解析错误抛给用户。
func TestJellyfinBadKey(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()

	p := newJellyfin(SourceConfig{Name: "x", Type: "jellyfin", Base: srv.URL, Token: "bad"}, srv.Client())
	_, err := p.Search(context.Background(), "x")
	if err == nil || !strings.Contains(err.Error(), "API Key") {
		t.Fatalf("期望提示 API Key 有问题，得到 %v", err)
	}
}
