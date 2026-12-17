package api

// 配置导出：设置页那个「导出」tab。
//
// 导的是「你自己配的东西」——书源规则、影视源、音乐源、电报频道。
// 不含账号、token 之外的隐私；书源和频道导出后别人能直接重新导入。
//
// 注意：影视源 / 音乐源里可能带 Jellyfin 的 API Key、Navidrome 的密码，
// 前端在按钮旁边必须写清楚，不能让人随手发到群里。

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/jiyueji/LookSaver/internal/media"
	"github.com/jiyueji/LookSaver/internal/store"
)

// exportItem 是设置页列表里的一行。
type exportItem struct {
	Key      string `json:"key"`
	Label    string `json:"label"`
	Count    int    `json:"count"`
	Unit     string `json:"unit"`
	FileName string `json:"fileName"`
	Note     string `json:"note,omitempty"`
}

func (s *Server) exportCounts(r *http.Request) (books int, tv int, music int, tg int) {
	if n, err := s.st.CountSourceConfigs(r.Context()); err == nil {
		books = n
	}
	if list, err := s.media.LoadSources(); err == nil {
		for _, c := range list {
			switch c.Type {
			case "cms":
				tv++
			case "music":
				music++
			}
		}
	}
	if rows, err := s.st.ListTGChannels(r.Context()); err == nil {
		tg = len(rows)
	}
	return
}

func stamp() string { return time.Now().Format("20060102") }

// handleConfigExportSummary 给设置页：每种能导的东西有几条、文件名叫什么。
func (s *Server) handleConfigExportSummary(w http.ResponseWriter, r *http.Request) {
	books, tv, music, tg := s.exportCounts(r)
	d := stamp()
	items := []exportItem{
		{Key: "book-sources", Label: "Legado 书源", Count: books, Unit: "条",
			FileName: fmt.Sprintf("Legado书源-%d条-%s.json", books, d),
			Note:     "就是当初导入的那份规则，原样导出，别人可以直接再导入。"},
		{Key: "tv-sources", Label: "影视源", Count: tv, Unit: "条",
			FileName: fmt.Sprintf("影视源-%d条-%s.json", tv, d),
			Note:     "只含采集站接口，不含 Jellyfin 之类的私有凭据。"},
		{Key: "music-sources", Label: "音乐源", Count: music, Unit: "条",
			FileName: fmt.Sprintf("音乐源-%d个-%s.json", music, d)},
		{Key: "tg-channels", Label: "电报频道", Count: tg, Unit: "个",
			FileName: fmt.Sprintf("电报频道-%d个-%s.json", tg, d),
			Note:     "连频道的分类一起导出（书籍 / 影视 / 音乐），换机器不会退回书籍。"},
		{Key: "all", Label: "全部配置（打包一份）", Count: books + tv + music + tg, Unit: "项",
			FileName: fmt.Sprintf("收藏宝库配置-%s.json", d),
			Note:     "书源 + 影视源 + 音乐源 + 频道，一个文件全带走；里面有凭据，别随便传。"},
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "path": s.media.SourcesPath()})
}

// handleConfigExport 真正吐文件。带 Content-Disposition，浏览器直接下载。
func (s *Server) handleConfigExport(w http.ResponseWriter, r *http.Request) {
	kind := strings.TrimSpace(r.PathValue("kind"))
	books, tv, music, tg := s.exportCounts(r)
	d := stamp()

	var (
		body []byte
		name string
	)
	switch kind {
	case "book-sources":
		body = s.dumpBookSources(r)
		name = fmt.Sprintf("Legado书源-%d条-%s.json", books, d)
	case "tv-sources":
		body, _ = json.MarshalIndent(s.mediaSourcesOfType("cms"), "", "  ")
		name = fmt.Sprintf("影视源-%d条-%s.json", tv, d)
	case "music-sources":
		body, _ = json.MarshalIndent(s.mediaSourcesOfType("music"), "", "  ")
		name = fmt.Sprintf("音乐源-%d个-%s.json", music, d)
	case "tg-channels":
		body = s.dumpTGChannels(r)
		name = fmt.Sprintf("电报频道-%d个-%s.json", tg, d)
	case "all":
		body = s.dumpAll(r)
		name = fmt.Sprintf("收藏宝库配置-%s.json", d)
	default:
		writeErr(w, r, http.StatusNotFound, "UNKNOWN_KIND", "没有这种导出")
		return
	}
	if len(body) == 0 {
		body = []byte("[]")
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"; filename*=UTF-8''%s`,
		asciiFallback(name), urlEscape(name)))
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(body)
}

// dumpBookSources 把每条源的 config 原样拼成一个数组。
// Legado 认的就是数组，单条也包成数组，导入时不会因为形状不同而报错。
func (s *Server) dumpBookSources(r *http.Request) []byte {
	dumps, err := s.st.ExportSourceConfigs(r.Context())
	if err != nil {
		return []byte("[]")
	}
	out := make([]json.RawMessage, 0, len(dumps))
	for _, d := range dumps {
		raw := json.RawMessage(d.Config)
		if !json.Valid(raw) {
			continue
		}
		out = append(out, raw)
	}
	b, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return []byte("[]")
	}
	return b
}

func (s *Server) mediaSourcesOfType(typ string) []media.SourceConfig {
	list, err := s.media.LoadSources()
	if err != nil {
		return []media.SourceConfig{}
	}
	out := make([]media.SourceConfig, 0, len(list))
	for _, c := range list {
		if c.Type == typ {
			out = append(out, c)
		}
	}
	return out
}

// tgExport 是频道导出的一行。kind 必带：不带的话换机器导回去，
// 五个频道全退回「书籍」，影视频道的资源又会被归到书里。
type tgExport struct {
	Channel string `json:"channel"`
	Note    string `json:"note,omitempty"`
	Kind    string `json:"kind"`
	Enabled bool   `json:"enabled"`
}

func (s *Server) dumpTGChannels(r *http.Request) []byte {
	rows, err := s.st.ListTGChannels(r.Context())
	if err != nil {
		return []byte("[]")
	}
	out := make([]tgExport, 0, len(rows))
	for _, c := range rows {
		out = append(out, tgExport{
			Channel: c.Channel,
			Note:    c.Note,
			Kind:    store.NormalizeChannelKind(c.Kind),
			Enabled: c.Enabled,
		})
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	return b
}

// dumpAll 是「全部配置」：一个 JSON 对象，谁在哪个键下一眼能看出来。
func (s *Server) dumpAll(r *http.Request) []byte {
	books, tv, music, tg := s.exportCounts(r)
	bag := map[string]any{
		"app":         "收藏宝库 LookSaver",
		"exportedAt":  time.Now().Format(time.RFC3339),
		"bookSources": json.RawMessage(s.dumpBookSources(r)),
		"mediaSources": map[string]any{
			"tv":    s.mediaSourcesOfType("cms"),
			"music": s.mediaSourcesOfType("music"),
		},
		"tgChannels": json.RawMessage(s.dumpTGChannels(r)),
		"counts":     map[string]int{"bookSources": books, "tvSources": tv, "musicSources": music, "tgChannels": tg},
	}
	b, err := json.MarshalIndent(bag, "", "  ")
	if err != nil {
		return []byte("{}")
	}
	return b
}
