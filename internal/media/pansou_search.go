package media

import (
	"context"
	"sync"
	"time"

	"github.com/jiyueji/LookSaver/internal/pansou"
	"github.com/jiyueji/LookSaver/internal/sharelink"
	"github.com/jiyueji/LookSaver/internal/store"
)

// PanSource 是一个启用中的盘搜源（给接口层拼来源名用）。
type PanSource struct {
	Name string
	Base string
}

// PanSources 返回启用中的盘搜源。没有就是空，找书页据此判断要不要等这一腿。
func (e *Engine) PanSources() []PanSource {
	cfgs, err := e.LoadSources()
	if err != nil {
		return nil
	}
	out := make([]PanSource, 0, 2)
	for _, c := range cfgs {
		if c.Type == "pansou" && c.Enabled {
			out = append(out, PanSource{Name: c.Name, Base: c.Base})
		}
	}
	return out
}

// PanSearchShares 把盘搜结果转成分享条目，交给找书页当「网盘分享」用。
//
// 为什么要走这条路而不是只当影音源：盘搜搜到的多半是还没有采集站的冷门资源，
// 它们在影库那边挂不到任何作品上就会被丢掉；放到找书页当成分享卡，
// 用户能直接复制链接/提取码，也能一键转存。
func (e *Engine) PanSearchShares(ctx context.Context, q string) []store.ShareLink {
	srcs := e.PanSources()
	if len(srcs) == 0 {
		return nil
	}
	type got struct {
		items []pansou.Item
		err   error
		at    time.Time
	}
	ch := make(chan got, len(srcs))
	var wg sync.WaitGroup
	for _, s := range srcs {
		s := s
		wg.Add(1)
		go func() {
			defer wg.Done()
			// 公开实例实测 2~12 秒：给 12 秒，慢就让这一腿缺席，
			// 由接口层自己决定要不要等（不会把整页搜索拖到预算尽头）
			cctx, cancel := context.WithTimeout(ctx, 12*time.Second)
			defer cancel()
			items, err := e.panClient(s.Base).Search(cctx, q)
			if err != nil {
				e.NoteSourceResult("pansou", s.Name, err)
			} else {
				e.NoteSourceResult("pansou", s.Name, nil)
			}
			ch <- got{items: items, err: err, at: time.Now()}
		}()
	}
	wg.Wait()
	close(ch)

	out := make([]store.ShareLink, 0, 64)
	seen := make(map[string]bool, 64)
	for g := range ch {
		for _, it := range g.items {
			if it.URL == "" || seen[it.URL] {
				continue
			}
			seen[it.URL] = true
			drive := sharelink.DriveOf(it.URL)
			if drive == "" {
				drive = it.Drive
			}
			out = append(out, store.ShareLink{
				Title:     it.Title,
				URL:       it.URL,
				Passcode:  it.Passcode,
				DriveType: drive,
				Kind:      pansou.GuessKind(it.Title),
				Origin:    store.OriginPanSou,
				Source:    "PanSou",
			})
		}
	}
	return out
}
