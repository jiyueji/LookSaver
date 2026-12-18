package store

// 两件「用过才会想要」的小事：续播进度、歌单整理。
//
// 单独一个文件是因为它们跟「库」的主链路（入库 / 出库 / 播放）关系不大：
// 一个是播放器每 10 秒打一次的高频写，一个是用户手动拖拽的整理动作。

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// ResumeMark 是一次「看到哪儿」的上报。Episode 从 1 开始，Seconds 是该集内的秒数。
type ResumeMark struct {
	Edition int
	Episode int
	Seconds int
	// Duration 是当前这一集的总时长（秒），播放器知道就传，
	// 用来把进度换算成 progress 比例；不知道就传 0。
	Duration int
}

// SetResumeByMedia 把进度写到「media:<作品ID>」那张卡上。
//
// 播放页手里只有媒体作品 ID（从搜索结果可以直接进播放页，没有库条目 ID），
// 所以按 source_key 反查 —— 同一个作品在库里唯一。
// 返回受影响的行数：0 表示这部片子不在库里，照样能播，只是不记进度。
func (s *Store) SetResumeByMedia(ctx context.Context, userID int64, mediaID string, m ResumeMark) (int64, error) {
	mediaID = strings.TrimSpace(mediaID)
	if mediaID == "" {
		return 0, nil
	}
	var id int64
	var total int
	err := s.rdb.QueryRowContext(ctx,
		`SELECT id, total_units FROM library_item WHERE user_id = ? AND source_key = ?`,
		userID, "media:"+mediaID).Scan(&id, &total)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}

	ep := m.Episode
	if ep < 1 {
		ep = 1
	}
	sec := m.Seconds
	if sec < 0 {
		sec = 0
	}

	sets := []string{"last_edition = ?", "last_episode = ?", "last_seconds = ?", "last_watched_at = ?"}
	args := []any{m.Edition, ep, sec, time.Now().Unix()}

	// 只有拿到时长、且总集数大于 0 才算得出可信的比例；
	// 算不出来就不动 progress，免得把用户手拖的进度条冲掉。
	if total > 0 && m.Duration > 0 {
		ratio := (float64(ep-1) + float64(sec)/float64(m.Duration)) / float64(total)
		if ratio > 1 {
			ratio = 1
		}
		if ratio < 0 {
			ratio = 0
		}
		sets = append(sets, "progress = ?")
		args = append(args, ratio)
		// 最后一集快播完就自动标「看完」，列表里不用再手动点
		if ratio > 0.98 {
			sets = append(sets, "status = ?")
			args = append(args, LibDone)
		}
	}
	args = append(args, id, userID)
	res, err := s.db.ExecContext(ctx,
		`UPDATE library_item SET `+strings.Join(sets, ", ")+` WHERE id = ? AND user_id = ?`, args...)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// ResumeByMedia 读某部片子留在服务端的进度。没有就返回零值。
func (s *Store) ResumeByMedia(ctx context.Context, userID int64, mediaID string) (ResumeMark, int64, error) {
	var m ResumeMark
	var id int64
	err := s.rdb.QueryRowContext(ctx,
		`SELECT id, last_edition, last_episode, last_seconds FROM library_item
		 WHERE user_id = ? AND source_key = ?`, userID, "media:"+strings.TrimSpace(mediaID)).
		Scan(&id, &m.Edition, &m.Episode, &m.Seconds)
	if errors.Is(err, sql.ErrNoRows) {
		return ResumeMark{}, 0, nil
	}
	if err != nil {
		return ResumeMark{}, 0, err
	}
	return m, id, nil
}

// ---- 歌单改名 / 排序 ----

// RenamePlaylist 改歌单名。撞了同名唯一索引就翻成人话交给上层。
func (s *Store) RenamePlaylist(ctx context.Context, userID, id int64, name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return errors.New("歌单名不能为空")
	}
	res, err := s.db.ExecContext(ctx, `UPDATE playlist SET name = ? WHERE id = ? AND user_id = ?`,
		name, id, userID)
	if err != nil {
		if isUniqueViolation(err) {
			return errors.New("已经有同名歌单了")
		}
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ReorderPlaylist 按 itemIDs 的先后重排歌单。
//
// 前端只传它看到的那些曲目；不在列表里的（别处刚加进来的）保持相对顺序接在后面，
// 这样拖一次不会把别的入口加的歌弄丢。
func (s *Store) ReorderPlaylist(ctx context.Context, userID, playlistID int64, itemIDs []int64) error {
	var owner int64
	if err := s.rdb.QueryRowContext(ctx, `SELECT user_id FROM playlist WHERE id = ?`, playlistID).Scan(&owner); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	if owner != userID {
		return ErrNotFound
	}

	rows, err := s.rdb.QueryContext(ctx,
		`SELECT item_id FROM playlist_track WHERE playlist_id = ? ORDER BY idx ASC, item_id ASC`, playlistID)
	if err != nil {
		return err
	}
	existing := make([]int64, 0, 32)
	have := map[int64]bool{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		existing = append(existing, id)
		have[id] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	order := make([]int64, 0, len(existing))
	seen := map[int64]bool{}
	for _, id := range itemIDs {
		if have[id] && !seen[id] {
			order = append(order, id)
			seen[id] = true
		}
	}
	for _, id := range existing {
		if !seen[id] {
			order = append(order, id)
		}
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for i, id := range order {
		if _, err := tx.ExecContext(ctx,
			`UPDATE playlist_track SET idx = ? WHERE playlist_id = ? AND item_id = ?`, i+1, playlistID, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}
