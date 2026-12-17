package scrape

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// fakeTMDB 起一个假接口：/search/multi 与 /movie/{id}、/tv/{id}。
func fakeTMDB(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/search/multi", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("api_key") != "good-key" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"status_message":"invalid api key"}`))
			return
		}
		// 故意把不相干的热门片排在前面，验证排序与阈值
		_, _ = w.Write([]byte(`{"results":[
		  {"id":1,"media_type":"movie","title":"完全无关的热门片","release_date":"2024-01-01","popularity":900},
		  {"id":2,"media_type":"person","name":"某演员"},
		  {"id":3,"media_type":"tv","name":"示例剧集 · 四季","first_air_date":"2024-03-01",
		   "overview":"简介","poster_path":"/p3.jpg","backdrop_path":"/b3.jpg","vote_average":8.66,"popularity":12}
		]}`))
	})
	mux.HandleFunc("/tv/3", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"id":3,"name":"示例剧集 · 四季","overview":"完整简介","poster_path":"/p3.jpg",
		  "first_air_date":"2024-03-01","vote_average":8.66,"number_of_seasons":1,"episode_run_time":[45],
		  "genres":[{"name":"剧情"},{"name":"悬疑"}]}`))
	})
	return httptest.NewServer(mux)
}

func newTestService(t *testing.T, base, key string, enabled bool) *Service {
	t.Helper()
	dir := t.TempDir()
	s := New(filepath.Join(dir, "looksaver.db"))
	if err := s.SaveConfig(Config{Enabled: enabled, TMDBKey: key, Lang: "zh-CN", Base: base}); err != nil {
		t.Fatalf("save: %v", err)
	}
	return s
}

func TestNotConfigured(t *testing.T) {
	dir := t.TempDir()
	s := New(filepath.Join(dir, "looksaver.db"))
	if _, err := s.Search(context.Background(), "tv", "示例", 0); err != ErrNotConfigured {
		t.Fatalf("没配 key 应该返回 ErrNotConfigured，实际 %v", err)
	}
	// 关了开关也算没配
	_ = s.SaveConfig(Config{Enabled: false, TMDBKey: "good-key"})
	if _, ok := s.Ready(); ok {
		t.Fatal("enabled=false 时不该 ready")
	}
}

func TestSearchPicksRightOne(t *testing.T) {
	srv := fakeTMDB(t)
	defer srv.Close()
	s := newTestService(t, srv.URL, "good-key", true)

	list, err := s.Search(context.Background(), "tv", "示例剧集 · 四季", 2024)
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if len(list) != 2 { // person 要被滤掉
		t.Fatalf("候选数 %d，期望 2", len(list))
	}
	if list[0].MediaType != "tv" || list[0].ID != 3 {
		t.Fatalf("排序不对，第一名是 %+v", list[0])
	}
	if list[0].Year != 2024 || list[0].Poster == "" || list[0].Rating != 8.7 {
		t.Fatalf("字段没映射好: %+v", list[0])
	}
	if c, ok := Best(list, "示例剧集 · 四季", 2024); !ok || c.ID != 3 {
		t.Fatalf("Best 没挑对: %+v ok=%v", c, ok)
	}
}

func TestBestRejectsWrongTitle(t *testing.T) {
	srv := fakeTMDB(t)
	defer srv.Close()
	s := newTestService(t, srv.URL, "good-key", true)

	list, err := s.Search(context.Background(), "movie", "一部根本不存在的片子", 1999)
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if _, ok := Best(list, "一部根本不存在的片子", 1999); ok {
		t.Fatal("标题对不上却被判成匹配了")
	}
}

func TestDetail(t *testing.T) {
	srv := fakeTMDB(t)
	defer srv.Close()
	s := newTestService(t, srv.URL, "good-key", true)

	d, err := s.Detail(context.Background(), "tv", 3)
	if err != nil {
		t.Fatalf("detail: %v", err)
	}
	if d.Runtime != 45 || d.Seasons != 1 {
		t.Fatalf("时长/季数不对: %+v", d)
	}
	if d.Genres != "剧情 / 悬疑" {
		t.Fatalf("类型标签 %q", d.Genres)
	}
	if d.Overview != "完整简介" || d.Poster == "" {
		t.Fatalf("字段不全: %+v", d)
	}
}

func TestBadKey(t *testing.T) {
	srv := fakeTMDB(t)
	defer srv.Close()
	s := newTestService(t, srv.URL, "bad-key", true)
	if _, err := s.Search(context.Background(), "tv", "示例", 0); err == nil {
		t.Fatal("401 应该报错")
	}
}

func TestConfigFilePermissionsAndTrim(t *testing.T) {
	dir := t.TempDir()
	s := New(filepath.Join(dir, "looksaver.db"))
	if err := s.SaveConfig(Config{Enabled: true, TMDBKey: "  abc  "}); err != nil {
		t.Fatalf("save: %v", err)
	}
	c, err := s.LoadConfig()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if c.TMDBKey != "abc" {
		t.Fatalf("key 没去空白: %q", c.TMDBKey)
	}
	if c.Lang != "zh-CN" {
		t.Fatalf("默认语言 %q", c.Lang)
	}
	if runtime.GOOS == "windows" {
		// Windows 不看 POSIX 权限位，跳过这条断言（Linux 部署才需要它）
		return
	}
	st, err := os.Stat(s.Path())
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if st.Mode().Perm()&0o077 != 0 {
		t.Fatalf("含 key 的文件不该被其他人读到: %v", st.Mode())
	}
}
