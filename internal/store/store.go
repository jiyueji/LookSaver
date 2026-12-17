package store

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	_ "modernc.org/sqlite"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

var ErrNotFound = errors.New("not found")

// ErrUserExists 让上层能把「用户名被占」翻成 409，而不是一句笼统的 DB 错误。
var ErrUserExists = errors.New("用户名已存在")

// isUniqueViolation 判断唯一键冲突。现代 sqlite 驱动的错误文本里带
// "UNIQUE constraint failed"，用它比引驱动私有类型更省事。
func isUniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(err.Error(), "UNIQUE constraint failed")
}

type Store struct {
	db *sql.DB
	// 上次清理 probe_logs 的时间（unix 秒）。探测一次就写一行，全量探测
	// 2265 条就是 2265 行，不清理这个表只涨不跌；它也没人读，留着只是占盘。
	probePrunedAt atomic.Int64
}

type User struct {
	ID           int64
	Username     string
	PasswordHash string
	Role         string
	Status       string
	// TokenVer 是 refresh token 的版本号：改密/停用/登出时 +1，旧 refresh 里的 ver 就对不上了
	TokenVer  int64
	CreatedAt time.Time
}

func Open(path string) (*Store, error) {
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, fmt.Errorf("创建数据目录失败: %w", err)
		}
	}
	dsn := path + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// SQLite 只支持单写者，先串行化连接换取稳定；上量后切 PostgreSQL。
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	if err := db.Ping(); err != nil {
		return nil, err
	}
	return &Store{db: db}, nil
}

func (s *Store) Close() error { return s.db.Close() }

// Migrate 按文件名顺序执行 migrations/*.sql，已执行过的文件记录在 schema_migrations。
// 0002 起有 ALTER TABLE，重复执行会报错，所以必须有这张记账表。
func (s *Store) Migrate(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		name TEXT PRIMARY KEY,
		applied_at INTEGER NOT NULL
	)`); err != nil {
		return fmt.Errorf("创建迁移记录表失败: %w", err)
	}

	applied := map[string]bool{}
	rows, err := s.db.QueryContext(ctx, `SELECT name FROM schema_migrations`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			rows.Close()
			return err
		}
		applied[name] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	entries, err := migrationsFS.ReadDir("migrations")
	if err != nil {
		return err
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)

	for _, name := range names {
		if applied[name] {
			continue
		}
		raw, err := migrationsFS.ReadFile("migrations/" + name)
		if err != nil {
			return err
		}
		for _, stmt := range splitStatements(string(raw)) {
			if _, err := s.db.ExecContext(ctx, stmt); err != nil {
				// 「字段已存在」当成已经迁过：ALTER TABLE 一旦中途断电/被杀，
				// 记账表还没写，下次启动就会卡在重复字段上，服务直接起不来。
				// 这种情况跳过这一句继续走，比让整个程序报错退出更好。
				if strings.Contains(err.Error(), "duplicate column name") {
					continue
				}
				return fmt.Errorf("迁移 %s 失败: %w", name, err)
			}
		}
		if _, err := s.db.ExecContext(ctx,
			`INSERT INTO schema_migrations (name, applied_at) VALUES (?, ?)`, name, time.Now().Unix()); err != nil {
			return fmt.Errorf("记录迁移 %s 失败: %w", name, err)
		}
	}
	return nil
}

func splitStatements(sqlText string) []string {
	out := make([]string, 0, 32)
	var b strings.Builder
	for _, line := range strings.Split(sqlText, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "--") {
			continue
		}
		b.WriteString(line)
		b.WriteString("\n")
		if strings.HasSuffix(trimmed, ";") {
			if stmt := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(b.String()), ";")); stmt != "" {
				out = append(out, stmt)
			}
			b.Reset()
		}
	}
	if stmt := strings.TrimSpace(b.String()); stmt != "" {
		out = append(out, stmt)
	}
	return out
}

func (s *Store) CountUsers(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM users`).Scan(&n)
	return n, err
}

func (s *Store) CreateUser(ctx context.Context, username, hash, role string) (*User, error) {
	now := time.Now().Unix()
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO users (username, password_hash, role, status, created_at) VALUES (?, ?, ?, 'active', ?)`,
		username, hash, role, now)
	if err != nil {
		if isUniqueViolation(err) {
			return nil, ErrUserExists
		}
		return nil, err
	}
	id, _ := res.LastInsertId()
	return &User{ID: id, Username: username, PasswordHash: hash, Role: role, Status: "active",
		CreatedAt: time.Unix(now, 0)}, nil
}

func (s *Store) UserByUsername(ctx context.Context, username string) (*User, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT id, username, password_hash, role, status, token_ver, created_at FROM users WHERE username = ?`, username)
	return scanUser(row)
}

// ListUsers 按 id 升序列出账号，供 CLI 查看（不含密码哈希的使用场景也一并返回，调用方自行忽略）。
func (s *Store) ListUsers(ctx context.Context) ([]User, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, username, password_hash, role, status, token_ver, created_at FROM users ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]User, 0, 8)
	for rows.Next() {
		var u User
		var created int64
		if err := rows.Scan(&u.ID, &u.Username, &u.PasswordHash, &u.Role, &u.Status, &u.TokenVer, &created); err != nil {
			return nil, err
		}
		u.CreatedAt = time.Unix(created, 0)
		out = append(out, u)
	}
	return out, rows.Err()
}

// SetPassword 改密码。返回 ErrNotFound 表示账号不存在。
// 顺带吊销该用户所有未过期的 refresh token——改密码的语义就是"把别处的登录踢下线"。
func (s *Store) SetPassword(ctx context.Context, username, hash string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.ExecContext(ctx, `UPDATE users SET password_hash = ? WHERE username = ?`, hash, username)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE refresh_tokens SET revoked = 1 WHERE user_id = (SELECT id FROM users WHERE username = ?)`, username); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE users SET token_ver = token_ver + 1 WHERE username = ?`, username); err != nil {
		return err
	}
	return tx.Commit()
}

// SetStatus 启用/停用账号（'active' / 'disabled'）。版本号一并 +1，旧 refresh 立即失效。
func (s *Store) SetStatus(ctx context.Context, username, status string) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE users SET status = ?, token_ver = token_ver + 1 WHERE username = ?`, status, username)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) UserByID(ctx context.Context, id int64) (*User, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT id, username, password_hash, role, status, token_ver, created_at FROM users WHERE id = ?`, id)
	return scanUser(row)
}

// SetPasswordByID 与 SetPassword 同义，只是按 id 走——管理页拿到的是 id。
func (s *Store) SetPasswordByID(ctx context.Context, id int64, hash string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.ExecContext(ctx, `UPDATE users SET password_hash = ? WHERE id = ?`, hash, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	if _, err := tx.ExecContext(ctx, `UPDATE refresh_tokens SET revoked = 1 WHERE user_id = ?`, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE users SET token_ver = token_ver + 1 WHERE id = ?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

// RevokeTokens 让这个账号手上所有 refresh token 立刻作废（登出、或管理页把人踢下线）。
// access token 15 分钟自过期，不在这里逐条查库。
func (s *Store) RevokeTokens(ctx context.Context, userID int64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE users SET token_ver = token_ver + 1 WHERE id = ?`, userID)
	return err
}

// UpdateUser 改角色或状态；两项都传 nil 就是什么都不做。
func (s *Store) UpdateUser(ctx context.Context, id int64, role, status *string) error {
	if role == nil && status == nil {
		return nil
	}
	res, err := s.db.ExecContext(ctx, `
		UPDATE users SET
			role = COALESCE(?, role),
			status = COALESCE(?, status),
			/* 停用/启用都换一次版本号：旧 refresh 立刻作废，被停用的账号不能靠手里的令牌续上 */
			token_ver = token_ver + 1
		WHERE id = ?`, role, status, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteUser 删号，同时吊销该账号的 refresh token。不级联删他的书架/任务：
// 那些是数据不是权限，误删一次就找不回来了。
func (s *Store) DeleteUser(ctx context.Context, id int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `UPDATE refresh_tokens SET revoked = 1 WHERE user_id = ?`, id); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM users WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return tx.Commit()
}

func (s *Store) TouchLogin(ctx context.Context, id int64) {
	_, _ = s.db.ExecContext(ctx, `UPDATE users SET last_login_at = ? WHERE id = ?`, time.Now().Unix(), id)
}

func scanUser(row *sql.Row) (*User, error) {
	var u User
	var created int64
	err := row.Scan(&u.ID, &u.Username, &u.PasswordHash, &u.Role, &u.Status, &u.TokenVer, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	u.CreatedAt = time.Unix(created, 0)
	return &u, nil
}
