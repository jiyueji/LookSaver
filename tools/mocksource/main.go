// 开发用的假源：一个进程同时冒充「影视采集站」「音乐接口」「Navidrome」。
//
// 为什么要放在仓库里：
//
//	真源要么是你自己的 Jellyfin / Navidrome，要么是别人的采集站——后者既涉及版权，
//	也不能当成测试依赖。想验证「搜索 → 详情 → 选集 → 在线看 → 下载」这条链路，
//	起这个就够了：里面全是编的数据和几个短的假视频片段。
//
// 用法：
//
//	go run ./tools/mocksource            # 默认 127.0.0.1:19099
//	go run ./tools/mocksource -addr :19100
//
// 然后在「来源 → 影视源」里加一条：
//
//	名字 随便写 / 类型 采集站 / 地址 http://127.0.0.1:19099
//
// 「音乐源」同理，类型选「音乐接口」，地址还是这个（它同时实现了 /search）。
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"strings"
)

type vod struct {
	ID       string  `json:"vod_id"`
	Name     string  `json:"vod_name"`
	Pic      string  `json:"vod_pic"`
	Year     int     `json:"vod_year"`
	TypeName string  `json:"type_name"`
	Remarks  string  `json:"vod_remarks"`
	Score    float64 `json:"vod_score"`
	Actor    string  `json:"vod_actor"`
	Director string  `json:"vod_director"`
	Content  string  `json:"vod_content"`
	PlayFrom string  `json:"vod_play_from"`
	PlayURL  string  `json:"vod_play_url"`
}

// base 由 -addr 推出，用来拼假片段的绝对地址。
var base = "http://127.0.0.1:19099"

func catalog() []vod {
	return []vod{
		{
			ID: "1001", Name: "示例剧集 · 四季", Year: 2024, TypeName: "国产剧",
			Remarks: "全 4 集", Score: 9.1, Actor: "示例演员甲,示例演员乙", Director: "示例导演",
			Content:  "<p>这是假源里的示例条目，用来验证选集、在线看与整季打包。</p>",
			PlayFrom: "m3u8",
			PlayURL: fmt.Sprintf("第01集$%s/hls/01.m3u8#第02集$%s/hls/02.m3u8#第03集$%s/hls/broken.m3u8#第04集$%s/hls/04.m3u8",
				base, base, base, base),
		},
		{
			ID: "1002", Name: "示例电影 · 一段路", Year: 2023, TypeName: "剧情片",
			Remarks: "HD", Score: 8.0, Actor: "示例演员丙", Director: "示例导演",
			Content:  "<p>单集条目，用来验证「在线看」和「下载本集」。</p>",
			PlayFrom: "mp4",
			PlayURL:  fmt.Sprintf("正片$%s/media/movie.mp4", base),
		},
		{
			ID: "1003", Name: "示例纪录片 · 山海", Year: 2022, TypeName: "纪录片",
			Remarks: "共 1 集", Score: 8.8,
			Content:  "<p>只有网盘线路的条目：用来验证「可转存」筛选和转存弹窗。</p>",
			PlayFrom: "netdisk",
			PlayURL:  fmt.Sprintf("第01集$%s/media/movie.mp4", base),
		},
	}
}

func handleVod(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	kw := strings.TrimSpace(q.Get("wd"))
	list := catalog()
	if kw != "" {
		kept := make([]vod, 0, len(list))
		for _, v := range list {
			if strings.Contains(v.Name, kw) {
				kept = append(kept, v)
			}
		}
		list = kept
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"code": 1, "msg": "数据列表", "page": 1, "pagecount": 1, "total": len(list), "list": list,
	})
}

// handleMusic 冒充 NeteaseCloudMusicApi 的两个只读接口（/search、/song/url/v1）。
func handleMusic(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	switch {
	case strings.HasPrefix(r.URL.Path, "/search"):
		kw := r.URL.Query().Get("keywords")
		songs := []map[string]any{}
		for i, name := range []string{"示例曲目 一", "示例曲目 二"} {
			if kw != "" && !strings.Contains(name, kw) {
				continue
			}
			songs = append(songs, map[string]any{
				"id":       fmt.Sprintf("s%d", i+1),
				"name":     name,
				"artists":  []map[string]any{{"name": "示例歌手"}},
				"album":    map[string]any{"name": "示例专辑", "picUrl": ""},
				"duration": 180000,
			})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 200, "result": map[string]any{"songs": songs, "songCount": len(songs)},
		})
	case strings.HasPrefix(r.URL.Path, "/song/url"):
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 200,
			"data": []map[string]any{{"id": "s1", "url": base + "/media/song.mp3", "type": "mp3"}},
		})
	default:
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"code":404}`))
	}
}

// ---------- 假 TMDB：没有真 key 也能把「刮削 → 选候选 → 写回」跑一遍 ----------

type mockTitle struct {
	id        int
	mediaType string
	title     string
	year      int
	rating    float64
	popular   float64
	overview  string
	genres    []string
	runtime   int
	seasons   int
}

func mockTitles() []mockTitle {
	return []mockTitle{
		{
			id: 90001, mediaType: "tv", title: "示例剧集 · 四季", year: 2024,
			rating: 9.1, popular: 88.4,
			overview: "这是假 TMDB 里的条目，用来验证「刮削 → 候选 → 写回海报简介」这条链路，不是真剧。",
			genres:   []string{"剧情", "悬疑"}, seasons: 1,
		},
		{
			id: 90002, mediaType: "movie", title: "示例电影 · 一段路", year: 2023,
			rating: 8.0, popular: 61.2,
			overview: "假 TMDB 条目：一段路的同名片。",
			genres:   []string{"剧情"}, runtime: 112,
		},
		{
			id: 90003, mediaType: "movie", title: "示例电影 · 另一段路", year: 2023,
			rating: 6.4, popular: 12.0,
			overview: "重名干扰项：故意放一部名字很像、评分更低的，用来看候选排序对不对。",
			genres:   []string{"喜剧"}, runtime: 96,
		},
	}
}

func matchMock(q string) []mockTitle {
	q = strings.ToLower(strings.TrimSpace(q))
	out := make([]mockTitle, 0, 3)
	for _, t := range mockTitles() {
		if q == "" || strings.Contains(strings.ToLower(t.title), q) {
			out = append(out, t)
		}
	}
	return out
}

func handleMockTMDB(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	// 与官方一致：key 不对就 401，好顺带验证前端的错误文案
	if r.URL.Query().Get("api_key") == "" {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"status_code":7,"status_message":"Invalid API key"}`))
		return
	}
	p := strings.TrimPrefix(r.URL.Path, "/3/")
	switch {
	case p == "search/multi":
		hits := matchMock(r.URL.Query().Get("query"))
		items := make([]string, 0, len(hits))
		for _, t := range hits {
			titleKey, dateKey := "title", "release_date"
			if t.mediaType == "tv" {
				titleKey, dateKey = "name", "first_air_date"
			}
			items = append(items, fmt.Sprintf(
				`{"id":%d,"media_type":%q,%q:%q,%q:"%d-01-01","overview":%q,"poster_path":"","backdrop_path":"","vote_average":%v,"popularity":%v}`,
				t.id, t.mediaType, titleKey, t.title, dateKey, t.year, t.overview, t.rating, t.popular))
		}
		fmt.Fprintf(w, `{"page":1,"results":[%s],"total_results":%d}`, strings.Join(items, ","), len(items))

	case strings.HasPrefix(p, "movie/"), strings.HasPrefix(p, "tv/"):
		var id int
		if _, err := fmt.Sscanf(strings.SplitN(p, "/", 2)[1], "%d", &id); err != nil {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"status_message":"not found"}`))
			return
		}
		for _, t := range mockTitles() {
			if t.id != id {
				continue
			}
			gs := make([]string, 0, len(t.genres))
			for _, g := range t.genres {
				gs = append(gs, fmt.Sprintf(`{"name":%q}`, g))
			}
			if t.mediaType == "tv" {
				fmt.Fprintf(w, `{"id":%d,"name":%q,"first_air_date":"%d-01-01","overview":%q,"poster_path":"","vote_average":%v,"episode_run_time":[45],"number_of_seasons":%d,"genres":[%s]}`,
					t.id, t.title, t.year, t.overview, t.rating, t.seasons, strings.Join(gs, ","))
			} else {
				fmt.Fprintf(w, `{"id":%d,"title":%q,"release_date":"%d-01-01","overview":%q,"poster_path":"","vote_average":%v,"runtime":%d,"genres":[%s]}`,
					t.id, t.title, t.year, t.overview, t.rating, t.runtime, strings.Join(gs, ","))
			}
			return
		}
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"status_message":"not found"}`))

	default:
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"status_message":"not found"}`))
	}
}

func main() {
	addr := flag.String("addr", "127.0.0.1:19099", "监听地址")
	flag.Parse()
	base = "http://" + strings.TrimPrefix(*addr, ":")

	mux := http.NewServeMux()
	// 苹果CMS v10 的搜索与详情都走这一个入口
	mux.HandleFunc("/api.php/provide/vod", handleVod)
	mux.HandleFunc("/api.php/provide/vod/", handleVod)
	// 音乐接口（NeteaseCloudMusicApi 兼容）
	mux.HandleFunc("/search", handleMusic)
	mux.HandleFunc("/song/url/v1", handleMusic)
	// 假 TMDB（刮削）：「设置 → 刮削」里接口地址填 http://127.0.0.1:19099/3，key 随便填一串
	mux.HandleFunc("/3/", handleMockTMDB)

	// 假的 HLS：master → 两条码率；03 故意坏掉，用来看「哪几集没下下来」
	mux.HandleFunc("/hls/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		switch strings.TrimPrefix(r.URL.Path, "/hls/") {
		case "01.m3u8", "04.m3u8":
			fmt.Fprintf(w, "#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-TARGETDURATION:4\n#EXTINF:4.0,\nseg1.ts\n#EXTINF:4.0,\nseg2.ts\n#EXT-X-ENDLIST\n")
		case "02.m3u8":
			fmt.Fprintf(w, "#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-TARGETDURATION:4\n#EXTINF:4.0,\nseg1.ts\n#EXT-X-ENDLIST\n")
		case "broken.m3u8":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprint(w, "<!doctype html><html><body>该集已下架</body></html>")
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	// 假片段 / 假歌曲：给一段能播的静音 MP3 头 + 少量字节，够验证链路
	mux.HandleFunc("/media/", func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, ".m3u8"):
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			fmt.Fprintf(w, "#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-TARGETDURATION:4\n#EXTINF:4.0,\n../hls/seg1.ts\n#EXT-X-ENDLIST\n")
		case strings.HasSuffix(r.URL.Path, ".mp3"):
			w.Header().Set("Content-Type", "audio/mpeg")
			w.Header().Set("Accept-Ranges", "bytes")
			_, _ = w.Write([]byte("ID3\x04\x00\x00\x00\x00\x00\x00"))
		default:
			w.Header().Set("Content-Type", "video/mp4")
			w.Header().Set("Accept-Ranges", "bytes")
			_, _ = w.Write([]byte("MOCK-MP4-BODY"))
		}
	})
	mux.HandleFunc("/hls/seg1.ts", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "video/mp2t")
		_, _ = w.Write([]byte("MOCK-SEGMENT-1"))
	})
	mux.HandleFunc("/hls/seg2.ts", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "video/mp2t")
		_, _ = w.Write([]byte("MOCK-SEGMENT-2"))
	})

	log.Printf("假源已启动：%s（影视采集站 + 音乐接口共用这个地址）", base)
	log.Fatal(http.ListenAndServe(*addr, mux))
}
