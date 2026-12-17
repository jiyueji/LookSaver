package media

// subsonic 对接 Navidrome / Airsonic / Gonic 这类自建音乐服务器（Subsonic API）。

import (
	"context"
	"crypto/md5"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// 为什么用这个当音乐的主出口：
//
//   - 这些服务器跑的是你自己的音乐文件，开源项目接一个「播放自己的库」的能力，
//     不存在分发他人内容的问题；
//
//   - Subsonic API 是这十年来事实上的标准，Navidrome 这类实现全都兼容，
//     用户不用为了收藏宝库再装别的东西。
//
//     GET {base}/rest/search3?query=&songCount=20&u=&t=&s=&v=1.16.1&c=looksaver&f=json
//     GET {base}/rest/stream?id=..&maxBitRate=320&u=&t=&s=...
//     GET {base}/rest/getCoverArt?id=..&size=300&u=&t=&s=...
//
// 认证走 Subsonic 的 token 方案（t = md5(密码 + 盐)），密码只在配置里存一份，
// 每次请求现算，不把明文密码发到网络上。
type subsonic struct {
	cfg SourceConfig
	c   *http.Client
}

func newSubsonic(cfg SourceConfig, c *http.Client) *subsonic { return &subsonic{cfg: cfg, c: c} }

func (p *subsonic) Name() string { return p.cfg.Name }

// base 允许用户填 http://host:4533 或 http://host:4533/rest，两种都认。
func (p *subsonic) base() string {
	b := strings.TrimRight(p.cfg.Base, "/")
	b = strings.TrimSuffix(b, "/rest")
	return b + "/rest"
}

// authQuery 拼上通用参数。v/c/f 是协议要求，缺了 Navidrome 会回 400。
func (p *subsonic) authQuery() string {
	user := strings.TrimSpace(p.cfg.User)
	pass := p.cfg.Password
	salt := randSalt()
	q := "v=1.16.1&c=looksaver&f=json"
	if user != "" {
		q += "&u=" + url.QueryEscape(user)
		if pass != "" {
			q += "&t=" + md5Hex(pass+salt) + "&s=" + salt
		}
	}
	return q
}

func (p *subsonic) url(path string, extra ...string) string {
	q := p.authQuery()
	for _, e := range extra {
		if e != "" {
			q += "&" + e
		}
	}
	return p.base() + path + "?" + q
}

type subsonicResp struct {
	Response struct {
		Status  string `json:"status"`
		Version string `json:"version"`
		Error   *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
		SearchResult3 struct {
			Song []subsonicSong `json:"song"`
		} `json:"searchResult3"`
	} `json:"subsonic-response"`
}

type subsonicSong struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Artist   string `json:"artist"`
	Album    string `json:"album"`
	Duration int    `json:"duration"`
	CoverArt string `json:"coverArt"`
	Suffix   string `json:"suffix"`
	BitRate  int    `json:"bitRate"`
}

func (p *subsonic) get(ctx context.Context, u string, dst any) error {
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
	// Subsonic 的错也常常是 200 + status:"failed"，所以状态码只做粗判
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("音乐服务器返回 %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	return json.Unmarshal(body, dst)
}

func (p *subsonic) Search(ctx context.Context, q string) ([]Item, error) {
	u := p.url("/search3", "songCount=20&artistCount=0&albumCount=0",
		"query="+url.QueryEscape(q))

	var r subsonicResp
	if err := p.get(ctx, u, &r); err != nil {
		return nil, err
	}
	if e := r.Response.Error; e != nil {
		if e.Code == 40 {
			return nil, fmt.Errorf("音乐服务器拒绝登录：用户名或密码不对")
		}
		return nil, fmt.Errorf("音乐服务器报错 %d：%s", e.Code, e.Message)
	}

	songs := r.Response.SearchResult3.Song
	out := make([]Item, 0, len(songs))
	for _, s := range songs {
		if strings.TrimSpace(s.Title) == "" {
			continue
		}
		sub := s.Artist
		if s.Album != "" {
			sub = strings.TrimSpace(sub + " · 《" + s.Album + "》")
		}
		it := Item{
			Kind:  KindMusic,
			Title: strings.TrimSpace(s.Title),
			Sub:   sub,
			Editions: []Edition{{
				Provider: p.cfg.Name,
				Carrier:  CarrierLive,
				Quality:  bitrateLabel(s.BitRate, s.Suffix),
				Note:     "自建音乐库 · " + s.Artist,
				Episodes: []Episode{{
					Idx:      1,
					Title:    s.Title,
					URL:      p.streamURL(s.ID),
					Duration: s.Duration,
				}},
			}},
		}
		if s.CoverArt != "" {
			// 封面也走本服务代理（/api/v1/img 会带源头的 Referer）
			it.Poster = p.url("/getCoverArt", "size=300", "id="+url.QueryEscape(s.CoverArt))
		}
		out = append(out, it)
	}
	return out, nil
}

// streamURL 直接给原文件的流地址；maxBitRate 由 level 控制，
// 不填就按服务器默认（通常是原始码率，不转码）。
func (p *subsonic) streamURL(songID string) string {
	extra := []string{"id=" + url.QueryEscape(songID)}
	if br := strings.TrimSpace(p.cfg.Level); br != "" {
		extra = append(extra, "maxBitRate="+url.QueryEscape(br))
	}
	return p.url("/stream", extra...)
}

func bitrateLabel(bitRate int, suffix string) string {
	switch strings.ToLower(strings.TrimSpace(suffix)) {
	case "flac", "wav", "ape", "dsf":
		return "FLAC"
	}
	if bitRate >= 256 {
		return "320k"
	}
	if bitRate >= 160 {
		return "192k"
	}
	if bitRate > 0 {
		return "128k"
	}
	return "原码率"
}

// randSalt 每次请求现生成盐，避免同一盐重放。
func randSalt() string {
	b := make([]byte, 6)
	if _, err := rand.Read(b); err != nil {
		return "looksaver"
	}
	return hex.EncodeToString(b)
}

func md5Hex(s string) string {
	sum := md5.Sum([]byte(s))
	return hex.EncodeToString(sum[:])
}
