// Package scrape 把影库里的条目对到 TMDB，取回海报、简介、年份、评分。
//
// 三条原则：
//  1. 默认关闭。没填 key 就一个字都不发出去——不填 key 也能正常用影库，只是没有海报；
//  2. 只认「用户自己的 key」。仓库里不带 key，也不代理任何人的 key；
//  3. 匹配不确定就不写。候选里没有把握的那条宁可留空（scrape_state=failed），
//     也不要张冠李戴——错的海报比没有海报更难受，而且会污染后面的手动匹配。
package scrape

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Config 是 data/scrape.json 的内容。字段少是故意的：能配的东西越少，越不容易配错。
type Config struct {
	Enabled bool   `json:"enabled"`
	TMDBKey string `json:"tmdbKey"`
	// Lang 决定简介用哪种语言，默认 zh-CN
	Lang string `json:"lang"`
	// Base 是 TMDB 的接口根地址，留空用官方地址；自建反代时才改
	Base string `json:"base"`
	// DiscoverSource 决定「发现页」的数据从哪来：douban（默认，不用配置）/ tmdb / off
	// 影库刮削始终走 TMDB，跟这个开关无关
	DiscoverSource string `json:"discoverSource"`
}

// Candidate 是一个可能的匹配结果，前端拿它做「手动匹配」列表。
type Candidate struct {
	ID        int     `json:"id"`
	MediaType string  `json:"mediaType"` // movie | tv
	Title     string  `json:"title"`
	Original  string  `json:"originalTitle"`
	Year      int     `json:"year"`
	Overview  string  `json:"overview"`
	Poster    string  `json:"poster"`
	Backdrop  string  `json:"backdrop"`
	Rating    float64 `json:"rating"`
	Popular   float64 `json:"popularity"`

	// score 是内部匹配分，不对外暴露
	score float64
}

// Detail 是落到库条目上的最终字段。
type Detail struct {
	Candidate
	// Runtime 分钟，TV 取单集时长
	Runtime int
	Seasons int
	// Genres 逗号分隔，塞进 subtitle 后面给详情页做补充信息
	Genres string
}

// Service 管配置与 TMDB 请求。
type Service struct {
	path string
	hc   *http.Client

	// 发现页的进程内缓存：榜单变化很慢，没必要每次都问 TMDB
	dmu    sync.Mutex
	dcache map[string]discoverCache
}

// New 返回一个刮削服务，path 是配置文件位置（和 db 放一起）。
func New(dbPath string) *Service {
	dir := filepath.Dir(dbPath)
	if dir == "" {
		dir = "."
	}
	return &Service{
		path: filepath.Join(dir, "scrape.json"),
		hc:   &http.Client{Timeout: 12 * time.Second},
	}
}

// Path 给前端显示「配置存在哪」。
func (s *Service) Path() string { return s.path }

/* ---------- 发现页：最近流行什么 ---------- */

// DiscoverItem 是首页「发现」卡片。字段刻意和 Candidate 保持一致，
// 前端一套渲染逻辑就能同时吃搜索候选和发现列表。
type DiscoverItem struct {
	ID        int     `json:"id"`
	MediaType string  `json:"mediaType"`
	Title     string  `json:"title"`
	Year      int     `json:"year"`
	Overview  string  `json:"overview"`
	Poster    string  `json:"poster"`
	Backdrop  string  `json:"backdrop"`
	Rating    float64 `json:"rating"`
}

type discoverCache struct {
	items []DiscoverItem
	at    time.Time
}

// discoverTTL：TMDB 的趋势榜每小时才换一次，缓存 6 小时足够，
// 也让「一进首页就 20 个请求」变成 0 个请求。
const discoverTTL = 6 * time.Hour

// Discover 拉「最近流行」。kind: all / movie / tv。
//
// 默认走豆瓣（不用任何配置，装上就有内容）；配了 TMDB key 的用户
// 可以在设置里切回 TMDB，或者豆瓣临时抽风时自动回退一次。
// 结果按「源 + kind + 页」缓存，进程内一份就够——这是给人看的榜单，不需要持久化。
func (s *Service) Discover(ctx context.Context, kind string, page int) ([]DiscoverItem, bool, error) {
	cfg, _ := s.LoadConfig()
	switch kind {
	case "movie", "tv":
	default:
		kind = "all"
	}
	if page < 1 {
		page = 1
	}
	src := strings.TrimSpace(cfg.DiscoverSource)
	if src == "" {
		src = "douban"
	}
	key := fmt.Sprintf("%s|%s|%d|%s|%s", src, kind, page, cfg.Lang, cfg.Base)

	s.dmu.Lock()
	if c, hit := s.dcache[key]; hit && time.Since(c.at) < discoverTTL {
		out := c.items
		s.dmu.Unlock()
		return out, true, nil
	}
	s.dmu.Unlock()

	var out []DiscoverItem
	var err error
	switch src {
	case "off":
		return nil, false, ErrDiscoverOff
	case "tmdb":
		out, err = s.discoverTMDB(ctx, cfg, kind, page)
	default:
		out, err = s.discoverDouban(ctx, kind, page)
		if err != nil {
			// 豆瓣挂了：有 TMDB key 就悄悄顶上，没有就把错误交给上层显示空态
			if _, ok := s.Ready(); ok {
				out, err = s.discoverTMDB(ctx, cfg, kind, page)
			}
		}
	}
	if err != nil {
		return nil, false, err
	}
	if len(out) == 0 {
		return nil, false, ErrDiscoverEmpty
	}

	s.dmu.Lock()
	if s.dcache == nil {
		s.dcache = map[string]discoverCache{}
	}
	// 只留最近 12 份，够覆盖几种源 × 3 种 kind × 2 页，不会把内存吃掉
	if len(s.dcache) > 12 {
		s.dcache = map[string]discoverCache{}
	}
	s.dcache[key] = discoverCache{items: out, at: time.Now()}
	s.dmu.Unlock()
	return out, false, nil
}

// discoverTMDB 是原来那条 TMDB 榜单逻辑，抽出来给回退用。
func (s *Service) discoverTMDB(ctx context.Context, cfg Config, kind string, page int) ([]DiscoverItem, error) {
	path := "/trending/all/week"
	if kind == "movie" {
		path = "/movie/popular"
	} else if kind == "tv" {
		path = "/tv/popular"
	}
	q := url.Values{}
	q.Set("page", strconv.Itoa(page))
	var r tmdbMulti
	if err := s.getJSON(ctx, cfg, path, q, &r); err != nil {
		return nil, err
	}

	out := make([]DiscoverItem, 0, len(r.Results))
	for _, it := range r.Results {
		if it.MediaType != "movie" && it.MediaType != "tv" {
			continue
		}
		title := firstNonEmpty(it.Title, it.Name, it.OriginalTit, it.OriginalName)
		if title == "" {
			continue
		}
		out = append(out, DiscoverItem{
			ID:        it.ID,
			MediaType: it.MediaType,
			Title:     title,
			Year:      yearOf(firstNonEmpty(it.ReleaseDate, it.FirstAir)),
			Overview:  it.Overview,
			Poster:    imgURL(it.PosterPath, "w342"),
			Backdrop:  imgURL(it.BackdropPath, "w780"),
			Rating:    round1(it.VoteAverage),
		})
	}
	return out, nil
}

// LoadConfig 每次读盘：改完不用重启。
func (s *Service) LoadConfig() (Config, error) {
	raw, err := os.ReadFile(s.path)
	if err != nil {
		if os.IsNotExist(err) {
			return Config{Lang: "zh-CN", DiscoverSource: "douban"}, nil
		}
		return Config{}, err
	}
	var c Config
	if err := json.Unmarshal(raw, &c); err != nil {
		return Config{}, fmt.Errorf("解析 %s 失败: %w", s.path, err)
	}
	if strings.TrimSpace(c.Lang) == "" {
		c.Lang = "zh-CN"
	}
	if strings.TrimSpace(c.DiscoverSource) == "" {
		c.DiscoverSource = "douban"
	}
	return c, nil
}

// SaveConfig 整份覆盖写，并顺手把多余空白去掉（key 经常被粘成 " xxx "）。
func (s *Service) SaveConfig(c Config) error {
	c.TMDBKey = strings.TrimSpace(c.TMDBKey)
	c.Lang = strings.TrimSpace(c.Lang)
	if c.Lang == "" {
		c.Lang = "zh-CN"
	}
	c.Base = strings.TrimSpace(c.Base)
	switch c.DiscoverSource {
	case "tmdb", "off":
	default:
		c.DiscoverSource = "douban"
	}
	raw, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(s.path, raw, 0o600) // 里面有 key，只给属主读
}

// Ready 判断能不能发请求：开着 + 有 key。
func (s *Service) Ready() (Config, bool) {
	c, err := s.LoadConfig()
	if err != nil {
		return c, false
	}
	return c, c.Enabled && strings.TrimSpace(c.TMDBKey) != ""
}

// ErrNotConfigured 是「没填 key」的统一错误，接口层据此回一句人话。
var ErrNotConfigured = errors.New("还没配置 TMDB key：设置 → 刮削 里填一个再用")

// ErrDiscoverOff 表示用户主动关了发现页。
var ErrDiscoverOff = errors.New("发现页已关闭")

// ErrDiscoverEmpty 表示源通了但一条都没返回（豆瓣偶尔会这样）。
var ErrDiscoverEmpty = errors.New("这个榜单暂时没有条目")

func (s *Service) base(cfg Config) string {
	if b := strings.TrimRight(cfg.Base, "/"); b != "" {
		return b
	}
	return "https://api.themoviedb.org/3"
}

func (s *Service) getJSON(ctx context.Context, cfg Config, path string, q url.Values, dst any) error {
	if q == nil {
		q = url.Values{}
	}
	q.Set("api_key", cfg.TMDBKey)
	q.Set("language", cfg.Lang)
	u := s.base(cfg) + path + "?" + q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := s.hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode == http.StatusUnauthorized {
		return errors.New("TMDB 说这个 key 不对（401），检查是不是复制少了字符")
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("TMDB 返回 %d", resp.StatusCode)
	}
	return json.Unmarshal(body, dst)
}

// tmdbMulti 是 /search/multi 的返回。
type tmdbMulti struct {
	Results []struct {
		ID           int     `json:"id"`
		MediaType    string  `json:"media_type"`
		Title        string  `json:"title"`
		Name         string  `json:"name"`
		OriginalName string  `json:"original_name"`
		OriginalTit  string  `json:"original_title"`
		ReleaseDate  string  `json:"release_date"`
		FirstAir     string  `json:"first_air_date"`
		Overview     string  `json:"overview"`
		PosterPath   string  `json:"poster_path"`
		BackdropPath string  `json:"backdrop_path"`
		VoteAverage  float64 `json:"vote_average"`
		Popularity   float64 `json:"popularity"`
	} `json:"results"`
}

// Search 按标题搜候选。kind 只用来给候选排序加权（影片优先 movie、剧优先 tv），
// 不硬过滤——很多条目的类型在采集站上就是标错的。
func (s *Service) Search(ctx context.Context, kind, title string, year int) ([]Candidate, error) {
	cfg, ok := s.Ready()
	if !ok {
		return nil, ErrNotConfigured
	}
	title = strings.TrimSpace(title)
	if title == "" {
		return nil, errors.New("标题是空的，没法搜")
	}
	q := url.Values{}
	q.Set("query", title)
	if year > 0 {
		q.Set("year", strconv.Itoa(year))
	}
	var r tmdbMulti
	if err := s.getJSON(ctx, cfg, "/search/multi", q, &r); err != nil {
		return nil, err
	}
	out := make([]Candidate, 0, len(r.Results))
	for _, it := range r.Results {
		if it.MediaType != "movie" && it.MediaType != "tv" {
			continue // person / episode 这些不是作品
		}
		c := Candidate{
			ID:        it.ID,
			MediaType: it.MediaType,
			Title:     firstNonEmpty(it.Title, it.Name),
			Original:  firstNonEmpty(it.OriginalTit, it.OriginalName),
			Year:      yearOf(firstNonEmpty(it.ReleaseDate, it.FirstAir)),
			Overview:  it.Overview,
			Poster:    imgURL(it.PosterPath, "w500"),
			Backdrop:  imgURL(it.BackdropPath, "w1280"),
			Rating:    round1(it.VoteAverage),
			Popular:   it.Popularity,
		}
		c.score = matchScore(c, kind, title, year)
		out = append(out, c)
	}
	sortCandidates(out)
	return out, nil
}

// Detail 取一条候选的完整信息（时长、季数、类型标签）。
func (s *Service) Detail(ctx context.Context, mediaType string, id int) (Detail, error) {
	cfg, ok := s.Ready()
	if !ok {
		return Detail{}, ErrNotConfigured
	}
	if mediaType != "movie" && mediaType != "tv" {
		return Detail{}, errors.New("mediaType 只能是 movie 或 tv")
	}
	var raw struct {
		ID           int     `json:"id"`
		Title        string  `json:"title"`
		Name         string  `json:"name"`
		Overview     string  `json:"overview"`
		PosterPath   string  `json:"poster_path"`
		BackdropPath string  `json:"backdrop_path"`
		ReleaseDate  string  `json:"release_date"`
		FirstAir     string  `json:"first_air_date"`
		VoteAverage  float64 `json:"vote_average"`
		Runtime      int     `json:"runtime"`
		EpisodeRun   []int   `json:"episode_run_time"`
		Seasons      int     `json:"number_of_seasons"`
		Genres       []struct {
			Name string `json:"name"`
		} `json:"genres"`
	}
	if err := s.getJSON(ctx, cfg, "/"+mediaType+"/"+strconv.Itoa(id), nil, &raw); err != nil {
		return Detail{}, err
	}
	d := Detail{
		Candidate: Candidate{
			ID:        raw.ID,
			MediaType: mediaType,
			Title:     firstNonEmpty(raw.Title, raw.Name),
			Year:      yearOf(firstNonEmpty(raw.ReleaseDate, raw.FirstAir)),
			Overview:  raw.Overview,
			Poster:    imgURL(raw.PosterPath, "w500"),
			Backdrop:  imgURL(raw.BackdropPath, "w1280"),
			Rating:    round1(raw.VoteAverage),
		},
		Runtime: raw.Runtime,
		Seasons: raw.Seasons,
	}
	if d.Runtime == 0 && len(raw.EpisodeRun) > 0 {
		d.Runtime = raw.EpisodeRun[0]
	}
	names := make([]string, 0, len(raw.Genres))
	for _, g := range raw.Genres {
		if g.Name != "" {
			names = append(names, g.Name)
		}
	}
	d.Genres = strings.Join(names, " / ")
	return d, nil
}

// Best 在候选里挑一条够格的：同名且年份接近。
// 返回 ok=false 表示「都不够像」，调用方应当保留原样并标成待人工匹配。
func Best(list []Candidate, title string, year int) (Candidate, bool) {
	for _, c := range list {
		if c.score >= 0.72 {
			return c, true
		}
	}
	return Candidate{}, false
}

// ---------- 小工具 ----------

var imgBase = "https://image.tmdb.org/t/p/"

func imgURL(path, size string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return ""
	}
	// 自建反代经常直接把完整的图片地址给回来，别再拼一次前缀
	if strings.HasPrefix(path, "http://") || strings.HasPrefix(path, "https://") {
		return path
	}
	return imgBase + size + path
}

func yearOf(date string) int {
	if len(date) < 4 {
		return 0
	}
	y, err := strconv.Atoi(date[:4])
	if err != nil {
		return 0
	}
	return y
}

func round1(v float64) float64 {
	return float64(int(v*10+0.5)) / 10
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// norm 去掉空格与标点再比，采集站的标题常带「HD」「国语」这种尾巴，
// 也常把空格写成全角。
func norm(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	r := strings.NewReplacer(" ", "", "　", "", "·", "", ":", "", "：", "", "-", "", "—", "",
		"(", "", ")", "", "（", "", "）", "", "《", "", "》", "")
	return r.Replace(s)
}

func matchScore(c Candidate, kind, title string, year int) float64 {
	t := norm(title)
	got := norm(c.Title)
	orig := norm(c.Original)

	score := 0.0
	switch {
	case got == t || (orig != "" && orig == t):
		score = 0.9
	case strings.Contains(got, t) || strings.Contains(t, got):
		score = 0.75
	case t != "" && got != "" && commonPrefix(got, t) >= 2:
		score = 0.5
	default:
		score = 0.1
	}

	// 年份差 1 年内加分，差得越多越可疑
	if year > 0 && c.Year > 0 {
		switch d := abs(year - c.Year); {
		case d == 0:
			score += 0.1
		case d == 1:
			score += 0.03
		default:
			score -= 0.25
		}
	}

	// 类型对得上再加一点
	want := kind
	if want == "tv" || want == "variety" || want == "anime" {
		want = "tv"
	} else if want == "movie" {
		want = "movie"
	}
	if want == c.MediaType {
		score += 0.05
	}
	// 热度只当极小的打破平局因素，别让热门片抢走冷门片的匹配
	score += min(c.Popular/2000, 0.02)
	return score
}

func sortCandidates(list []Candidate) {
	for i := 1; i < len(list); i++ {
		for j := i; j > 0 && list[j].score > list[j-1].score; j-- {
			list[j], list[j-1] = list[j-1], list[j]
		}
	}
}

func commonPrefix(a, b string) int {
	n := 0
	for n < len(a) && n < len(b) && a[n] == b[n] {
		n++
	}
	return n
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
