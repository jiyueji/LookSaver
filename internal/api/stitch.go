package api

// 缺章缝合：主源某些章抓不到（站点删章、VIP、单章页改版）时，
// 去同一本书的其他书源里按「章节标题」找同名章补齐。
//
// 三条设计约束：
// 1. **只补进导出产物，不写主源缓存**——否则下次读主源会以为这章本来就是它给的。
// 2. **按标题匹配，不按序号**：盗版站插广告章会让序号整体位移，序号对齐必然错位。
// 3. **兄弟源的目录按需抓一次并落库**：缝合往往是用户第一次碰这个源，
//    抓完存下来，下次导别的书或直接切源阅读都能用上。

import (
	"context"
	"encoding/json"
	"log/slog"
	"regexp"
	"strings"
	"time"

	"github.com/jiyueji/LookSaver/internal/source/legado"
	"github.com/jiyueji/LookSaver/internal/store"
)

const (
	stitchTimeout     = 20 * time.Second
	stitchMaxSiblings = 4 // 最多试 4 个兄弟源，再多就是拿用户时间赌运气
)

// stitchResult 汇总缝合结果，写进任务统计。
type stitchResult struct {
	Filled    int      `json:"filled"`
	Remaining int      `json:"remaining"`
	Sources   []string `json:"sources,omitempty"`
}

var (
	// 用 \p{Z} 而不是 \u3000：RE2 不认 \u 转义，而 \p{Z} 能覆盖全角空格、
	// 不换行空格等一切 Unicode 分隔符——站点标题里这几种混着来。
	chapterNoise = regexp.MustCompile(`[\s\p{Z}]+`)
	// 只吃前缀「第X章」，绝不能写 .*——那会把后面的标题一起吃掉，bare 全成空串
	chapterHead = regexp.MustCompile(`^第[0-9零〇一二三四五六七八九十百千两]+[章节回卷]`)
	punctOnly   = regexp.MustCompile(`[，。！？、；：""''（）《》【】…—\-.·]+`)
)

// chapterKey 把章节标题归一成匹配键：去空白、去标点、去「第X章」前缀后统一小写。
// 前缀单独存一份，因为不同源对同一章的写法差通常只在「第12章 / 第十二章 / 12」。
func chapterKey(title string) (key, bare string) {
	t := chapterNoise.ReplaceAllString(strings.TrimSpace(title), "")
	t = strings.ToLower(t)
	bare = punctOnly.ReplaceAllString(chapterHead.ReplaceAllString(t, ""), "")
	key = punctOnly.ReplaceAllString(t, "")
	if bare == "" {
		bare = key
	}
	return key, bare
}

// stitchInto 尝试用兄弟源补齐 bodies 中的空位。
// mainBSID 是主源记录，bodies 与 mainChapters 等长，直接原地写入。
func (s *Server) stitchInto(ctx context.Context, ref store.BookSourceRef, mainChapters []store.ChapterRow, bodies []string) stitchResult {
	res := stitchResult{}

	var missing []int
	for i := range bodies {
		if bodies[i] == "" {
			missing = append(missing, i)
		}
	}
	if len(missing) == 0 {
		return res
	}

	siblings, err := s.st.ListSiblingBookSources(ctx, ref.BookID, ref.BookSourceID)
	if err != nil {
		slog.Warn("查询兄弟源失败", "book", ref.BookID, "err", err)
		res.Remaining = len(missing)
		return res
	}
	if len(siblings) > stitchMaxSiblings {
		siblings = siblings[:stitchMaxSiblings]
	}

	for _, sib := range siblings {
		if len(missing) == 0 {
			break
		}
		sibChapters, ok := s.ensureSiblingToc(ctx, sib)
		if !ok {
			continue
		}
		index := make(map[string]store.ChapterRow, len(sibChapters)*2)
		pairs := make([]sibTitle, 0, len(sibChapters))
		for _, c := range sibChapters {
			k, bare := chapterKey(c.Title)
			if _, exists := index[k]; !exists {
				index[k] = c
			}
			if bare != "" {
				if _, exists := index["bare:"+bare]; !exists {
					index["bare:"+bare] = c
				}
			}
			pairs = append(pairs, sibTitle{bare: bare, row: c})
		}

		sibName, _, config, err := s.st.GetSourceConfig(ctx, sib.SourceID)
		if err != nil {
			continue
		}
		src, perr := legado.ParseEntry(json.RawMessage(config))
		if perr != nil {
			continue
		}
		engine := s.engine()

		filled := 0
		left := missing[:0]
		for _, i := range missing {
			k, bare := chapterKey(mainChapters[i].Title)
			cand, found := index[k]
			if !found && bare != "" {
				cand, found = index["bare:"+bare]
			}
			if !found {
				cand, found = fuzzyTitle(pairs, bare)
			}
			if !found {
				left = append(left, i)
				continue
			}
			cctx, cancel := context.WithTimeout(ctx, stitchTimeout)
			body, err := engine.Content(cctx, &src, cand.URL)
			cancel()
			body = cleanContent(body)
			if err != nil || body == "" {
				left = append(left, i)
				continue
			}
			bodies[i] = body
			filled++
		}
		missing = left

		if filled > 0 {
			res.Filled += filled
			res.Sources = append(res.Sources, sibName)
			slog.Info("缺章缝合", "book", ref.Title, "source", sibName, "filled", filled, "remain", len(missing))
		}
	}

	res.Remaining = len(missing)
	return res
}

// sibTitle 是兄弟源里一条章节的归一标题，前缀模糊匹配用。
type sibTitle struct {
	bare string
	row  store.ChapterRow
}

// fuzzyTitle 处理「标题带推广后缀」这种最常见的跨源差异：
// 主源「第三章 梅丽莎」，兄弟源「第三章 梅丽莎（第一更求推荐票）」。
// 只要短的那个至少 4 个字且互为前缀，就认作同一章；宁可多试一次抓取，
// 也不要把能补的章漏掉——补错了也只影响产物，不污染主源缓存。
func fuzzyTitle(pairs []sibTitle, bare string) (store.ChapterRow, bool) {
	if len([]rune(bare)) < 4 {
		return store.ChapterRow{}, false
	}
	for _, p := range pairs {
		if len([]rune(p.bare)) < 4 {
			continue
		}
		if strings.HasPrefix(p.bare, bare) || strings.HasPrefix(bare, p.bare) {
			return p.row, true
		}
	}
	return store.ChapterRow{}, false
}

// ensureSiblingToc 取兄弟源的目录：已有就用库里的，没有就抓一次并落库。
func (s *Server) ensureSiblingToc(ctx context.Context, sib store.BookSourceRef) ([]store.ChapterRow, bool) {
	if rows, err := s.st.ListChapters(ctx, sib.BookSourceID); err == nil && len(rows) > 0 {
		return rows, true
	}
	if sib.BookURL == "" {
		return nil, false
	}
	sibName, _, config, err := s.st.GetSourceConfig(ctx, sib.SourceID)
	if err != nil {
		return nil, false
	}
	src, perr := legado.ParseEntry(json.RawMessage(config))
	if perr != nil {
		return nil, false
	}

	cctx, cancel := context.WithTimeout(ctx, tocTimeout)
	defer cancel()
	engine := s.engine()
	detail, err := engine.BookInfo(cctx, &src, sib.BookURL)
	if err != nil {
		slog.Debug("缝合：兄弟源详情页失败", "source", sibName, "err", err)
		return nil, false
	}
	chapters, err := engine.Toc(cctx, &src, detail.TocURL)
	if err != nil || len(chapters) == 0 {
		slog.Debug("缝合：兄弟源目录失败", "source", sibName, "err", err)
		return nil, false
	}
	if len(chapters) > maxChapters {
		chapters = chapters[:maxChapters]
	}
	rows := make([]store.ChapterRow, 0, len(chapters))
	for i, ch := range chapters {
		rows = append(rows, store.ChapterRow{Idx: i + 1, Title: ch.Name, URL: ch.URL})
	}
	if err := s.st.SaveChapters(ctx, sib.BookSourceID, rows); err != nil {
		slog.Warn("缝合：兄弟源目录落库失败", "source", sibName, "err", err)
	}
	return rows, true
}
