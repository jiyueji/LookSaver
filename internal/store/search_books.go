package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

const searchBookCacheLimit = 300

// CachedSearchBook 是搜索聚合后一本书的 JSON，字段与前端 SearchBook 对齐。
type CachedSearchBook struct {
	Key  string
	Data []byte
}

// CacheSearchBooks 覆盖式保存一批搜索结果。只保留该用户最近 300 本：
// 深链回查是便利功能，不应该让这张表无限长。
func (s *Store) CacheSearchBooks(ctx context.Context, userID int64, books []CachedSearchBook) error {
	if userID <= 0 || len(books) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	now := time.Now().Unix()
	for _, b := range books {
		if b.Key == "" || len(b.Data) == 0 {
			continue
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO search_books (user_id, key, data, updated_at)
			VALUES (?, ?, ?, ?)
			ON CONFLICT(user_id, key) DO UPDATE SET
				data = excluded.data,
				updated_at = excluded.updated_at`,
			userID, b.Key, string(b.Data), now); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `
		DELETE FROM search_books
		WHERE user_id = ? AND key NOT IN (
			SELECT key FROM search_books WHERE user_id = ? ORDER BY updated_at DESC LIMIT ?
		)`, userID, userID, searchBookCacheLimit); err != nil {
		return err
	}
	return tx.Commit()
}

// GetSearchBook 按用户 + key 取回详情 JSON；别的账号的 key 查不到。
func (s *Store) GetSearchBook(ctx context.Context, userID int64, key string) ([]byte, error) {
	var raw string
	err := s.rdb.QueryRowContext(ctx,
		`SELECT data FROM search_books WHERE user_id = ? AND key = ?`, userID, key).Scan(&raw)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil, ErrNotFound
	case err != nil:
		return nil, err
	default:
		return []byte(raw), nil
	}
}
