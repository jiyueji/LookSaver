package media

// jellyfin 对接用户自己跑的 Jellyfin / Emby 媒体库。
//
// 为什么二期要加这个，而不是只留采集站：
//   - 采集站那套（cms.go）本质是「别人家的片库」，接口换了、站关了、版权有争议，
//     开源项目里不适合把它当成唯一出口；
//   - Jellyfin 是 GPL 的自建媒体服务器，片源是用户自己的文件。接进来意味着
//     「我把自己的片子挂在收藏宝库里看」，这件事没有版权争议，也不依赖任何第三方。
//
// 接口（两个服务都兼容这一套，差别只在细节）：
//
//	GET {base}/Items?searchTerm=&IncludeItemTypes=Movie,Series&Recursive=true&api_key=
//	GET {base}/Shows/{id}/Episodes?api_key=
//	GET {base}/Videos/{id}/stream?static=true&api_key=
//	GET {base}/Items/{id}/Images/Primary?maxHeight=400&api_key=
//
// API Key 只出现在服务端→上游的请求里：播放地址由本服务代理，
// 前端拿到的永远是签名过的 /api/v1/play/... 地址。

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

type jellyfin struct {
	cfg SourceConfig
	c   *http.Client
}

func newJellyfin(cfg SourceConfig, c *http.Client) *jellyfin { return &jellyfin{cfg: cfg, c: c} }

func (p *jellyfin) Name() string { return p.cfg.Name }

func (p *jellyfin) base() string { return strings.TrimRight(p.cfg.Base, "/") }

// auth 把 API Key 拼到查询串里。Emby 老版本也用 api_key，兼容。
func (p *jellyfin) auth(u string) string {
	token := strings.TrimSpace(p.cfg.Token)
	if token == "" {
		return u
	}
	sep := "?"
	if strings.Contains(u, "?") {
		sep = "&"
	}
	return u + sep + "api_key=" + url.QueryEscape(token)
}

type jfItem struct {
	ID                string            `json:"Id"`
	Name              string            `json:"Name"`
	Type              string            `json:"Type"`
	ProductionYear    int               `json:"ProductionYear"`
	Overview          string            `json:"Overview"`
	CommunityRating   float64           `json:"CommunityRating"`
	ImageTags         map[string]string `json:"ImageTags"`
	IndexNumber       int               `json:"IndexNumber"`
	ParentIndexNumber int               `json:"ParentIndexNumber"`
	SeriesName        string            `json:"SeriesName"`
	RunTimeTicks      int64             `json:"RunTimeTicks"`
}

type jfList struct {
	Items            []jfItem `json:"Items"`
	TotalRecordCount int      `json:"TotalRecordCount"`
}

func (p *jellyfin) get(ctx context.Context, u string, dst any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := p.c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return fmt.Errorf("Jellyfin 拒绝访问（%d）：API Key 不对，或这个 Key 没有该媒体库的权限", resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("Jellyfin 返回 %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	return json.Unmarshal(body, dst)
}

func (p *jellyfin) Search(ctx context.Context, q string) ([]Item, error) {
	u := p.auth(p.base() + "/Items?Recursive=true&Limit=16" +
		"&IncludeItemTypes=Movie,Series" +
		"&Fields=ProductionYear,Overview,CommunityRating" +
		"&ImageTypeLimit=1&EnableImageTypes=Primary" +
		"&searchTerm=" + url.QueryEscape(q))

	var list jfList
	if err := p.get(ctx, u, &list); err != nil {
		return nil, err
	}
	if len(list.Items) == 0 {
		return nil, nil
	}

	out := make([]Item, 0, len(list.Items))
	for _, v := range list.Items {
		if strings.TrimSpace(v.Name) == "" {
			continue
		}
		it := Item{
			Title:    strings.TrimSpace(v.Name),
			Year:     v.ProductionYear,
			Rating:   v.CommunityRating,
			Overview: truncRunes(v.Overview, 160),
		}
		if _, ok := v.ImageTags["Primary"]; ok {
			it.Poster = p.auth(p.base() + "/Items/" + url.PathEscape(v.ID) + "/Images/Primary?maxHeight=420")
		}

		switch v.Type {
		case "Movie":
			it.Kind = KindMovie
			it.Editions = []Edition{{
				Provider: p.cfg.Name,
				Carrier:  CarrierLive,
				Quality:  "原画",
				Note:     "自建媒体库 · 正片",
				Episodes: []Episode{{
					Idx:      1,
					Title:    "正片",
					URL:      p.streamURL(v.ID),
					Duration: int(v.RunTimeTicks / 10_000_000),
				}},
			}}
		case "Series":
			it.Kind = KindTV
			eps, err := p.episodes(ctx, v.ID)
			// 单条剧集抓不到选集不该让整个源失败：其它作品还是要出结果的
			if err != nil || len(eps) == 0 {
				continue
			}
			it.Editions = []Edition{{
				Provider: p.cfg.Name,
				Carrier:  CarrierLive,
				Quality:  "原画",
				Note:     fmt.Sprintf("自建媒体库 · 共 %d 集", len(eps)),
				Episodes: eps,
			}}
		default:
			continue
		}
		out = append(out, it)
	}
	return out, nil
}

// episodes 列出整部剧的集。按季、集号排序，标题保留「第 N 集 · 标题」的样子。
func (p *jellyfin) episodes(ctx context.Context, seriesID string) ([]Episode, error) {
	u := p.auth(p.base() + "/Shows/" + url.PathEscape(seriesID) +
		"/Episodes?Fields=Overview&SortBy=ParentIndexNumber,IndexNumber")

	var list jfList
	if err := p.get(ctx, u, &list); err != nil {
		return nil, err
	}
	eps := make([]Episode, 0, len(list.Items))
	for i, e := range list.Items {
		title := strings.TrimSpace(e.Name)
		if title == "" {
			title = fmt.Sprintf("第 %d 集", i+1)
		}
		eps = append(eps, Episode{
			Idx:      i + 1,
			Title:    title,
			URL:      p.streamURL(e.ID),
			Duration: int(e.RunTimeTicks / 10_000_000),
		})
	}
	return eps, nil
}

// streamURL 用 static=true 直接吐原文件：不转码，CPU 省着，也才能被下载。
func (p *jellyfin) streamURL(itemID string) string {
	return p.auth(p.base() + "/Videos/" + url.PathEscape(itemID) + "/stream?static=true")
}
