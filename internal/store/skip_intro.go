package store

// 片头 / 片尾跳过：跟续播一样按「workspace 里的那张卡」存，
// 只是它改的是两个秒数列。独立成文件，方便一眼看到全部读写点。

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// SkipMarks 是某部作品的片头 / 片尾跳过设置（秒，0 = 不跳）。
type SkipMarks struct {
	Intro int `json:"intro"`
	Outro int `json:"outro"`
}

// SetSkipByMedia 写入跳过设置。上限 15 分钟，超过那是用户拖错了。
func (s *Store) SetSkipByMedia(ctx context.Context, userID int64, mediaID string, m SkipMarks) (int64, error) {
	mediaID = strings.TrimSpace(mediaID)
	if mediaID == "" {
		return 0, nil
	}
	intro, outro := clampSkip(m.Intro), clampSkip(m.Outro)
	res, err := s.db.ExecContext(ctx,
		`UPDATE library_item SET skip_intro = ?, skip_outro = ? WHERE user_id = ? AND source_key = ?`,
		intro, outro, userID, "media:"+mediaID)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// SkipByMedia 读跳过设置。不在库里就返回零值——播放器按「不跳」处理。
func (s *Store) SkipByMedia(ctx context.Context, userID int64, mediaID string) (SkipMarks, error) {
	var m SkipMarks
	err := s.rdb.QueryRowContext(ctx,
		`SELECT skip_intro, skip_outro FROM library_item WHERE user_id = ? AND source_key = ?`,
		userID, "media:"+strings.TrimSpace(mediaID)).Scan(&m.Intro, &m.Outro)
	if errors.Is(err, sql.ErrNoRows) {
		return SkipMarks{}, nil
	}
	if err != nil {
		return SkipMarks{}, err
	}
	return m, nil
}

func clampSkip(v int) int {
	if v < 0 {
		return 0
	}
	if v > 15*60 {
		return 15 * 60
	}
	return v
}
