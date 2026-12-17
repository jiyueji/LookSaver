package scrape

// 豆瓣发现页。
//
// 豆瓣没有开放 API，这里用的是移动站自己的 JSON 接口（m.douban.com/rexxar）。
// 它只要求一个正常的 UA 和 Referer，返回的是结构化榜单，比抓 HTML 稳得多。
// 代价是有频率限制，所以进程内缓存 6 小时；失败时静默降级，不让首页弹红字。
//
// 这条链路是「发现页」专用的：影库刮削仍然只走 TMDB（要海报、简介、剧集结构，
// 豆瓣那几个字段不够），两件事别混在一起。

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const doubanAPI = "https://m.douban.com/rexxar/api/v2/subject_collection/%s/items"

// 豆瓣对 UA 比较敏感，桌面 UA 有时会被要求跳登录，移动端 UA 更稳。
const doubanUA = "Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) " +
	"AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Mobile/15E148 Safari/604.1"

type doubanResp struct {
	Items []struct {
		ID     json.RawMessage `json:"id"`
		Title  string          `json:"title"`
		Type   string          `json:"type"`
		Year   string          `json:"year"`
		Rating struct {
			Value float64 `json:"value"`
		} `json:"rating"`
		Cover struct {
			URL string `json:"url"`
		} `json:"cover"`
		// 剧集没有 cover，海报在 pic 里（电影是 cover.url），两个都得认
		Pic struct {
			Normal string `json:"normal"`
			Large  string `json:"large"`
		} `json:"pic"`
		CardSubtitle string `json:"card_subtitle"`
		Intro        string `json:"intro"`
		// 剧集的简介在 comment 里，电影在 intro 里
		Comment string `json:"comment"`
	} `json:"subject_collection_items"`
}

// discoverDouban 按 kind 取豆瓣榜单。
// movie 用「热门电影」，tv 用「热门剧集」，all 各取一半交错排。
func (s *Service) discoverDouban(ctx context.Context, kind string, page int) ([]DiscoverItem, error) {
	const perPage = 18
	start := (page - 1) * perPage
	switch kind {
	case "movie":
		return s.doubanCollection(ctx, "movie_hot_gaia", start, perPage)
	case "tv":
		return s.doubanCollection(ctx, "tv_hot", start, perPage)
	default:
		// 两个请求串行：豆瓣对并发不友好，而且这里本来就有 6 小时缓存
		mov, errMov := s.doubanCollection(ctx, "movie_hot_gaia", start, perPage/2)
		tv, errTv := s.doubanCollection(ctx, "tv_hot", start, perPage/2)
		if errMov != nil && errTv != nil {
			return nil, errMov
		}
		out := make([]DiscoverItem, 0, len(mov)+len(tv))
		for i := 0; i < len(mov) || i < len(tv); i++ {
			if i < len(mov) {
				out = append(out, mov[i])
			}
			if i < len(tv) {
				out = append(out, tv[i])
			}
		}
		return out, nil
	}
}

func (s *Service) doubanCollection(ctx context.Context, collection string, start, count int) ([]DiscoverItem, error) {
	if count <= 0 {
		count = 18
	}
	u := fmt.Sprintf(doubanAPI, collection) +
		"?start=" + strconv.Itoa(start) +
		"&count=" + strconv.Itoa(count) +
		"&items_only=1"

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", doubanUA)
	req.Header.Set("Referer", "https://m.douban.com/")
	req.Header.Set("Accept", "application/json")

	// 豆瓣慢的时候会拖很久，单独给 8 秒，不跟着 TMDB 那个 12 秒的 client 等
	cli := &http.Client{Timeout: 8 * time.Second}
	resp, err := cli.Do(req)
	if err != nil {
		return nil, fmt.Errorf("连不上豆瓣：%w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("豆瓣返回 %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	var r doubanResp
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, fmt.Errorf("豆瓣返回的不是榜单：%w", err)
	}

	out := make([]DiscoverItem, 0, len(r.Items))
	for _, it := range r.Items {
		title := strings.TrimSpace(it.Title)
		if title == "" {
			continue
		}
		mt := "movie"
		if it.Type == "tv" {
			mt = "tv"
		}
		out = append(out, DiscoverItem{
			ID:        rawInt(it.ID),
			MediaType: mt,
			Title:     title,
			Year:      atoiLoose(it.Year),
			Overview:  strings.TrimSpace(firstNonEmpty(it.Intro, it.Comment)),
			Poster:    firstNonEmpty(it.Cover.URL, it.Pic.Normal, it.Pic.Large),
			Rating:    round1(it.Rating.Value),
		})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("豆瓣这个榜单里没有条目")
	}
	return out, nil
}

// rawInt 兼容豆瓣把 id 写成数字或字符串两种情况。
func rawInt(raw json.RawMessage) int {
	s := strings.Trim(strings.TrimSpace(string(raw)), `"`)
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0
	}
	return n
}

// atoiLoose 把 "2024" 这种年份转成整数，转不动就 0。
func atoiLoose(s string) int {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0
	}
	return n
}