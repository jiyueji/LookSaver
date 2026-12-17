package media

import (
	"context"

	"github.com/jiyueji/LookSaver/internal/pansou"
	"github.com/jiyueji/LookSaver/internal/sharelink"
)

// pansou 把「盘搜」当成一种影音来源：它给的是一条条网盘分享，
// 挂到同名作品上就是「可转存」，没人认得出来源也无所谓。
//
// 类型不定（Kind 为空）是故意的：PanSou 只说这是网盘链接，
// 不说这是电影还是专辑；聚合阶段会按标题挂到同名作品上。
// 书籍方向的资源由找书页那一路负责，这里不重复展示。
type pansouSrc struct {
	cfg SourceConfig
	c   *pansou.Client
}

func newPanSou(cfg SourceConfig, client *pansou.Client) *pansouSrc {
	return &pansouSrc{cfg: cfg, c: client}
}

func (p *pansouSrc) Name() string { return p.cfg.Name }

func (p *pansouSrc) Search(ctx context.Context, q string) ([]Item, error) {
	list, err := p.c.Search(ctx, q)
	if err != nil {
		return nil, err
	}
	out := make([]Item, 0, len(list))
	for _, it := range list {
		note := ""
		if it.Passcode != "" {
			note = "提取码 " + it.Passcode
		}
		drive := sharelink.DriveOf(it.URL)
		if drive == "" {
			drive = it.Drive
		}
		out = append(out, Item{
			Title: it.Title,
			Editions: []Edition{{
				Provider:  p.cfg.Name,
				Carrier:   CarrierNetdisk,
				Quality:   driveLabel(drive),
				Note:      note,
				ShareURL:  it.URL,
				ShareCode: it.Passcode,
				DriveType: drive,
			}},
		})
	}
	return out, nil
}
