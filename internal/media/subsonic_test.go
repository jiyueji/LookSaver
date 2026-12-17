package media

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type subsonicTestResp struct {
	SubsonicResponse struct {
		Status        string `json:"status"`
		SearchResult3 *struct {
			Song []subsonicSong `json:"song"`
		} `json:"searchResult3,omitempty"`
		Error *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error,omitempty"`
	} `json:"subsonic-response"`
}

// 一个最小的 Navidrome：校验 token 认证，返回两首歌。
func TestSubsonicSearch(t *testing.T) {
	const pass = "p@ss"
	var sawToken, sawUser string
	mux := http.NewServeMux()
	mux.HandleFunc("/rest/search3", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		sawUser = q.Get("u")
		sawToken = q.Get("t")
		// Subsonic 的规矩：t = md5(密码 + 盐)
		if q.Get("t") != md5Hex(pass+q.Get("s")) {
			var e subsonicTestResp
			e.SubsonicResponse.Status = "failed"
			e.SubsonicResponse.Error = &struct {
				Code    int    `json:"code"`
				Message string `json:"message"`
			}{40, "Wrong username or password"}
			_ = json.NewEncoder(w).Encode(e)
			return
		}
		var resp subsonicTestResp
		resp.SubsonicResponse.Status = "ok"
		resp.SubsonicResponse.SearchResult3 = &struct {
			Song []subsonicSong `json:"song"`
		}{Song: []subsonicSong{
			{ID: "s-1", Title: "晴天", Artist: "周杰伦", Album: "叶惠美",
				Duration: 269, CoverArt: "al-1", Suffix: "flac", BitRate: 900},
			{ID: "s-2", Title: "十万嬉皮", Artist: "万能青年旅店", Duration: 300, Suffix: "mp3", BitRate: 320},
		}}
		_ = json.NewEncoder(w).Encode(resp)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	p := newSubsonic(SourceConfig{
		Name: "我的歌库", Type: "subsonic", Base: srv.URL + "/", User: "me", Password: pass,
	}, srv.Client())

	items, err := p.Search(context.Background(), "晴天")
	if err != nil {
		t.Fatal(err)
	}
	if sawUser != "me" || sawToken == "" {
		t.Fatalf("认证参数没带上：u=%q t=%q", sawUser, sawToken)
	}
	if len(items) != 2 {
		t.Fatalf("期望 2 首，得到 %d", len(items))
	}

	s := items[0]
	if s.Kind != KindMusic {
		t.Errorf("kind 不对：%s", s.Kind)
	}
	if !strings.Contains(s.Sub, "周杰伦") || !strings.Contains(s.Sub, "叶惠美") {
		t.Errorf("副标题该有歌手和专辑：%q", s.Sub)
	}
	ed := s.Editions[0]
	if ed.Quality != "FLAC" {
		t.Errorf("无损该标 FLAC，得到 %s", ed.Quality)
	}
	if !strings.Contains(ed.Episodes[0].URL, "/rest/stream") || !strings.Contains(ed.Episodes[0].URL, "id=s-1") {
		t.Errorf("播放地址不对：%s", ed.Episodes[0].URL)
	}
	if items[1].Editions[0].Quality != "320k" {
		t.Errorf("320 该标 320k，得到 %s", items[1].Editions[0].Quality)
	}
	if !strings.Contains(s.Poster, "/rest/getCoverArt") {
		t.Errorf("封面地址不对：%s", s.Poster)
	}
}

func TestSubsonicWrongPassword(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var e subsonicTestResp
		e.SubsonicResponse.Status = "failed"
		e.SubsonicResponse.Error = &struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		}{40, "Wrong username or password"}
		_ = json.NewEncoder(w).Encode(e)
	}))
	defer srv.Close()

	p := newSubsonic(SourceConfig{Name: "x", Type: "subsonic", Base: srv.URL, User: "u", Password: "bad"}, srv.Client())
	_, err := p.Search(context.Background(), "x")
	if err == nil || !strings.Contains(err.Error(), "用户名或密码") {
		t.Fatalf("期望提示账号密码错误，得到 %v", err)
	}
}

// 用户可能填 http://host:4533/rest，也可能不带 /rest，两种都要能拼对。
func TestSubsonicBaseNormalize(t *testing.T) {
	cases := map[string]string{
		"http://h:4533":         "http://h:4533/rest",
		"http://h:4533/":        "http://h:4533/rest",
		"http://h:4533/rest":    "http://h:4533/rest",
		"http://h:4533/rest/":   "http://h:4533/rest",
		"https://music.example": "https://music.example/rest",
	}
	for in, want := range cases {
		p := newSubsonic(SourceConfig{Base: in}, http.DefaultClient)
		if got := p.base(); got != want {
			t.Errorf("%s → %s，期望 %s", in, got, want)
		}
	}
}
