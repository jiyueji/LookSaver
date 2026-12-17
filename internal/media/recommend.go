package media

// 推荐源清单：给「影视源」工具栏那个「推荐源」弹窗供数。
//
// 刻意不内置：清单只从本机 data/recommend_sources.json 读，仓库里没有任何地址。
// 这样开源出去也不会替别人分发采集站；想要几条常用源，自己写进这个文件，
// 或者从别人的订阅里挑。
//
// 文件格式（两种都认）：
//
//	{"groups":[{"name":"普通资源","items":[{"name":"示例","base":"http://example.com"}]}]}
//
//	[{"name":"示例","base":"http://example.com"}]
//
// 第二种是裸数组，全归到「普通资源」组——参照 LibreTV 那种 source-catalog 的写法。

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// RecommendItem 是清单里的一条可加源。
// Type 为空按 cms（影视采集站）处理；音乐源写 "music"。
type RecommendItem struct {
	Name string `json:"name"`
	Base string `json:"base"`
	Type string `json:"type,omitempty"`
	Note string `json:"note,omitempty"`
}

type RecommendGroup struct {
	Name  string          `json:"name"`
	Items []RecommendItem `json:"items"`
}

type RecommendCatalog struct {
	Groups []RecommendGroup `json:"groups"`
	Path   string           `json:"path"`
	Hint   string           `json:"hint,omitempty"`
}

// RecommendPath 跟 media_sources.json 放同一目录。
func (e *Engine) RecommendPath() string {
	dir := filepath.Dir(e.cfg.DBPath)
	if dir == "" {
		dir = "."
	}
	return filepath.Join(dir, "recommend_sources.json")
}

// LoadRecommend 读推荐清单。文件不存在不算错——新装就是这样。
func (e *Engine) LoadRecommend() RecommendCatalog {
	cat := RecommendCatalog{Groups: []RecommendGroup{}, Path: e.RecommendPath()}
	raw, err := os.ReadFile(cat.Path)
	if err != nil {
		cat.Hint = "还没有清单。把 recommend_sources.json 放到 data/ 目录（格式见文档），这里就会出现可勾选的源。"
		return cat
	}

	var wrapped struct {
		Groups []RecommendGroup `json:"groups"`
	}
	if json.Unmarshal(raw, &wrapped) == nil && len(wrapped.Groups) > 0 {
		cat.Groups = cleanGroups(wrapped.Groups)
		return cat
	}

	var bare []RecommendItem
	if json.Unmarshal(raw, &bare) == nil && len(bare) > 0 {
		cat.Groups = cleanGroups([]RecommendGroup{{Name: "普通资源", Items: bare}})
		return cat
	}

	cat.Hint = "recommend_sources.json 解析不了：要么是 {\"groups\":[…]}，要么是 [{name, base}] 数组。"
	return cat
}

func cleanGroups(in []RecommendGroup) []RecommendGroup {
	out := make([]RecommendGroup, 0, len(in))
	for _, g := range in {
		if strings.TrimSpace(g.Name) == "" {
			g.Name = "普通资源"
		}
		items := make([]RecommendItem, 0, len(g.Items))
		for _, it := range g.Items {
			it.Name = strings.TrimSpace(it.Name)
			it.Base = strings.TrimSpace(it.Base)
			if it.Type != "" && it.Type != "cms" && it.Type != "music" {
				it.Type = ""
			}
			// 没名字或没地址的条目直接丢，免得弹窗里出现勾不上的一行
			if it.Name == "" || it.Base == "" {
				continue
			}
			items = append(items, it)
		}
		if len(items) == 0 {
			continue
		}
		g.Items = items
		out = append(out, g)
	}
	return out
}
