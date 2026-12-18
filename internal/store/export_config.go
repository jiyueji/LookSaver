package store

// 配置导出：把库里的书源规则原样吐出来，方便换机器 / 备份 / 分享给别人。
//
// 只读，不改任何状态。书源的 config 列存的就是当初导入的那份 Legado JSON，
// 导出时原样吐回，不做二次加工——加工过的规则别人再导入就不认了。

import (
	"context"
	"database/sql"
	"errors"
)

// SourceDump 是一条书源的完整规则。
type SourceDump struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	URL     string `json:"url"`
	Group   string `json:"group,omitempty"`
	Tier    string `json:"tier,omitempty"`
	Enabled bool   `json:"enabled"`
	Config  string `json:"-"`
}

// ExportSourceConfigs 取全部书源（含未启用的）。config 为空的跳过：
// 没有规则的源导出去也用不了。
func (s *Store) ExportSourceConfigs(ctx context.Context) ([]SourceDump, error) {
	rows, err := s.rdb.QueryContext(ctx, `
		SELECT id, name, COALESCE(url,''), COALESCE(group_name,''), COALESCE(tier,''), enabled, COALESCE(config,'')
		FROM sources WHERE type = ? ORDER BY id ASC`, sourceTypeLegado)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]SourceDump, 0, 256)
	for rows.Next() {
		var d SourceDump
		if err := rows.Scan(&d.ID, &d.Name, &d.URL, &d.Group, &d.Tier, &d.Enabled, &d.Config); err != nil {
			return nil, err
		}
		if d.Config == "" {
			continue
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// CountSourceConfigs 给设置页显示「2302 条」，不把整份规则读进内存。
func (s *Store) CountSourceConfigs(ctx context.Context) (int, error) {
	var n int
	err := s.rdb.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM sources WHERE type = ? AND COALESCE(config,'') <> ''`,
		sourceTypeLegado).Scan(&n)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return n, err
}
