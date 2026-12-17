package media

// 直播「推荐源」：一份可以直接用的公开播放列表清单。
//
// 这些地址都不是我编的，来自用户给的那几个 TVBox 多仓配置里 lives 字段，
// 加上一个公开项目 iptv-org 兜底；写进来之前逐条拉过一次，能解析出频道。
// 只在用户点「用这个」时才写入配置并连上去，不会后台偷偷访问。

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// LiveSource 是推荐清单里的一条。
type LiveSource struct {
	Name string `json:"name"`
	URL  string `json:"url"`
	EPG  string `json:"epg,omitempty"`
	// Format 是 m3u 或 txt，只用于界面提示，解析时是按内容自动判断的
	Format string `json:"format"`
	// Channels 是当初实测解析出来的频道数，给用户一个「大不大」的概念
	Channels int `json:"channels,omitempty"`
	// From 说明这条从哪来，开源项目里必须能追溯
	From string `json:"from,omitempty"`
	Note string `json:"note,omitempty"`
}

// 实测时间：2026-12-11。频道数会变，这里只是量级参考。
func defaultLiveSources() []LiveSource {
	return []LiveSource{
		{
			Name:     "南风直播",
			URL:      "https://gh-proxy.com/https://raw.githubusercontent.com/yoursmile66/TVBox/main/live.txt",
			Format:   "txt",
			Channels: 1100,
			From:     "TVBox 多仓 · 健康家用",
			Note:     "TXT 格式，频道最多，含港澳台；第一次拉取要几秒",
		},
		{
			Name:     "芒果直播",
			URL:      "https://mgtv.ottiptv.cc/mglist.m3u",
			Format:   "m3u",
			Channels: 197,
			From:     "TVBox 多仓 · Clun在线",
			Note:     "湖南系频道为主，加载快",
		},
		{
			Name:     "天目 IPTV",
			URL:      "https://ghfile.geekertao.top/https://raw.githubusercontent.com/TianmuTNT/iptv/main/iptv.txt",
			Format:   "txt",
			Channels: 21,
			From:     "TVBox 多仓 · 香雅情",
			Note:     "条数少但相对稳，适合先试通",
		},
		{
			Name:     "FMM IPv6",
			URL:      "https://m3u.ibert.me/txt/fmml_ipv6.txt",
			Format:   "txt",
			Channels: 82,
			From:     "TVBox 多仓 · 高天流云",
			Note:     "IPv6 专用：网络没有 IPv6 时会全部播不了",
		},
		{
			Name:     "Clun 大列表",
			URL:      "https://clun.top/lib/iptv.m3u",
			Format:   "m3u",
			Channels: 5700,
			From:     "TVBox 多仓 · Clun在线",
			Note:     "5000+ 条，这里只取前 2000 个，拉取偏慢",
		},
		{
			Name:     "iptv-org 中国",
			URL:      "https://iptv-org.github.io/iptv/countries/cn.m3u",
			Format:   "m3u",
			Channels: 164,
			From:     "iptv-org（公开项目，CC0）",
			Note:     "上面那些都失效时的兜底，地址可审计",
		},
	}
}

// RecommendLivePath 落在 data/recommend_live.json，方便用户自己增删。
func (e *Engine) RecommendLivePath() string {
	return filepath.Join(filepath.Dir(e.SourcesPath()), "recommend_live.json")
}

type recommendLiveFile struct {
	Items []LiveSource `json:"items"`
}

// RecommendLiveSources 读推荐清单；文件不存在就写一份默认的。
func (e *Engine) RecommendLiveSources() ([]LiveSource, error) {
	path := e.RecommendLivePath()
	raw, err := os.ReadFile(path)
	if err != nil {
		if !os.IsNotExist(err) {
			return nil, err
		}
		list := defaultLiveSources()
		if err := saveLiveSources(path, list); err != nil {
			// 写不进去不算错：内存里这份照样能返回
			return list, nil
		}
		return list, nil
	}

	// 两种写法都认：{"items":[…]} 或裸数组
	var wrap recommendLiveFile
	if err := json.Unmarshal(raw, &wrap); err == nil && wrap.Items != nil {
		return wrap.Items, nil
	}
	var list []LiveSource
	if err := json.Unmarshal(raw, &list); err == nil {
		return list, nil
	}
	return defaultLiveSources(), nil
}

func saveLiveSources(path string, list []LiveSource) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(recommendLiveFile{Items: list}, "", "  ")
	if err != nil {
		return err
	}
	// 先写临时文件再改名，避免写一半断电留下半个 JSON
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}