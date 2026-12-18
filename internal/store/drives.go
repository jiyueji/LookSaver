package store

// 网盘账号（drive_accounts）。cookie 落库前已由调用方加密，这里只当二进制存。
// 同一用户同一网盘只允许一条（0005 的 UNIQUE 索引），重新绑定走覆盖。

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// DriveRow 是一条已绑定的网盘账号。
type DriveRow struct {
	ID         int64
	UserID     int64
	Type       string
	Nickname   string
	CookieEnc  []byte
	QuotaUsed  int64
	QuotaTotal int64
	Status     string // ok | expired | unknown
	CreatedAt  time.Time
	CheckedAt  time.Time
}

func (s *Store) UpsertDrive(ctx context.Context, userID int64, driveType, nickname string, cookieEnc []byte, used, total int64) (int64, error) {
	now := time.Now().Unix()
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO drive_accounts (owner_user_id, drive_type, nickname, cookie_enc, quota_used, quota_total, status, created_at, checked_at)
		VALUES (?, ?, ?, ?, ?, ?, 'ok', ?, ?)
		ON CONFLICT(owner_user_id, drive_type) DO UPDATE SET
			nickname = excluded.nickname,
			cookie_enc = excluded.cookie_enc,
			quota_used = excluded.quota_used,
			quota_total = excluded.quota_total,
			status = 'ok',
			checked_at = excluded.checked_at`,
		userID, driveType, nickname, cookieEnc, used, total, now, now)
	if err != nil {
		return 0, err
	}
	var id int64
	if err := s.rdb.QueryRowContext(ctx,
		`SELECT id FROM drive_accounts WHERE owner_user_id = ? AND drive_type = ?`, userID, driveType).Scan(&id); err != nil {
		return 0, err
	}
	return id, nil
}

func (s *Store) ListDrives(ctx context.Context, userID int64) ([]DriveRow, error) {
	rows, err := s.rdb.QueryContext(ctx, `
		SELECT id, owner_user_id, drive_type, COALESCE(nickname,''), cookie_enc,
		       COALESCE(quota_used,0), COALESCE(quota_total,0), status,
		       COALESCE(created_at,0), COALESCE(checked_at,0)
		FROM drive_accounts WHERE owner_user_id = ? ORDER BY id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]DriveRow, 0, 2)
	for rows.Next() {
		var d DriveRow
		var created, checked int64
		if err := rows.Scan(&d.ID, &d.UserID, &d.Type, &d.Nickname, &d.CookieEnc,
			&d.QuotaUsed, &d.QuotaTotal, &d.Status, &created, &checked); err != nil {
			return nil, err
		}
		if created > 0 {
			d.CreatedAt = time.Unix(created, 0)
		}
		if checked > 0 {
			d.CheckedAt = time.Unix(checked, 0)
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *Store) GetDrive(ctx context.Context, userID, id int64) (DriveRow, error) {
	var d DriveRow
	var created, checked int64
	err := s.rdb.QueryRowContext(ctx, `
		SELECT id, owner_user_id, drive_type, COALESCE(nickname,''), cookie_enc,
		       COALESCE(quota_used,0), COALESCE(quota_total,0), status,
		       COALESCE(created_at,0), COALESCE(checked_at,0)
		FROM drive_accounts WHERE id = ? AND owner_user_id = ?`, id, userID).
		Scan(&d.ID, &d.UserID, &d.Type, &d.Nickname, &d.CookieEnc,
			&d.QuotaUsed, &d.QuotaTotal, &d.Status, &created, &checked)
	if errors.Is(err, sql.ErrNoRows) {
		return d, ErrNotFound
	}
	if err != nil {
		return d, err
	}
	if created > 0 {
		d.CreatedAt = time.Unix(created, 0)
	}
	if checked > 0 {
		d.CheckedAt = time.Unix(checked, 0)
	}
	return d, nil
}

// TouchDrive 记录一次校验结果：扩容、昵称变化、cookie 失效都在这里落地。
func (s *Store) TouchDrive(ctx context.Context, id int64, nickname string, used, total int64, status string) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE drive_accounts SET nickname = ?, quota_used = ?, quota_total = ?,
		       status = ?, checked_at = ? WHERE id = ?`,
		nickname, used, total, status, time.Now().Unix(), id)
	return err
}

func (s *Store) DeleteDrive(ctx context.Context, userID, id int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM drive_accounts WHERE id = ? AND owner_user_id = ?`, id, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
