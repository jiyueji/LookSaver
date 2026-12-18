package store

// 邀请码表（invites）。
//
// 这张表 0001 迁移里就建好了，但接口一直没做：注册只有「全开」和「全关」
// 两档（LOOKSAVER_ALLOW_REGISTER）。自建服务器给朋友开号，正常需求是
// 「注册入口开着，但得有个码」——这就是这个文件补的那一档。

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// ErrInviteInvalid 对调用方只有一种含义：这个码现在不能用。
// 「不存在 / 已用过 / 已过期」故意不区分——外面拿到区别，就能拿来试探。
var ErrInviteInvalid = errors.New("邀请码无效、已使用或已过期")

type Invite struct {
	ID        int64
	Code      string
	CreatedBy int64
	UsedBy    int64
	ExpiresAt time.Time // 零值表示永久
	CreatedAt time.Time
}

const inviteCols = `id, code, created_by, COALESCE(used_by, 0), COALESCE(expires_at, 0), created_at`

// NewInviteCode 生成 8 位码。字母表去掉了 0/O/1/I/l：
// 这个码要被人手抄或微信转述，长得像的字符只会制造「明明是对的却说无效」。
func NewInviteCode() string {
	const alphabet = "23456789ABCDEFGHJKLMNPQRSTUVWXYZ"
	b := make([]byte, 8)
	// rand.Read 在 Go 1.20+ 只会在系统熵源彻底不可用时返回错误，这里没得救，
	// 也不该退化到 math/rand 生成可预测的邀请码。
	if _, err := rand.Read(b); err != nil {
		panic("crypto/rand 不可用：" + err.Error())
	}
	var sb strings.Builder
	sb.Grow(10)
	for i, v := range b {
		if i == 4 {
			sb.WriteByte('-')
		}
		sb.WriteByte(alphabet[int(v)%len(alphabet)])
	}
	return sb.String() // 形如 ABCD-EFGH
}

// NormalizeInviteCode 容忍用户把码抄成小写、带空格、少写连字符。
func NormalizeInviteCode(code string) string {
	c := strings.ToUpper(strings.TrimSpace(code))
	c = strings.ReplaceAll(c, " ", "")
	c = strings.ReplaceAll(c, "－", "-")
	if len(c) == 8 {
		return c[:4] + "-" + c[4:]
	}
	return c
}

// CreateInvite 生成一个码。expiresAt 为零值表示永久有效。
func (s *Store) CreateInvite(ctx context.Context, createdBy int64, expiresAt time.Time) (Invite, error) {
	var exp any
	if !expiresAt.IsZero() {
		exp = expiresAt.Unix()
	}
	// 8 位 32 进制约 40 bit，碰撞概率可以忽略；真撞了换一个即可。
	for attempt := 0; attempt < 5; attempt++ {
		code := NewInviteCode()
		_, err := s.db.ExecContext(ctx, `
			INSERT INTO invites (code, created_by, expires_at, created_at)
			VALUES (?, ?, ?, ?)`, code, createdBy, exp, time.Now().Unix())
		if err != nil {
			if isUniqueViolation(err) {
				continue
			}
			return Invite{}, err
		}
		return s.InviteByCode(ctx, code)
	}
	return Invite{}, errors.New("生成邀请码失败：连续 5 次撞码")
}

func (s *Store) InviteByCode(ctx context.Context, code string) (Invite, error) {
	code = NormalizeInviteCode(code)
	row := s.rdb.QueryRowContext(ctx, `SELECT `+inviteCols+` FROM invites WHERE code = ?`, code)
	return scanInvite(row)
}

// ConsumeInvite 原子地占用一个码。
//
// 用一条 UPDATE 而不是「先查再改」：两个朋友同时点注册，先查再改会让两个人
// 都以为码没用过，各建一个号。
func (s *Store) ConsumeInvite(ctx context.Context, code string, userID int64) error {
	code = NormalizeInviteCode(code)
	res, err := s.db.ExecContext(ctx, `
		UPDATE invites SET used_by = ?
		WHERE code = ? AND used_by IS NULL
		  AND (expires_at IS NULL OR expires_at > ?)`, userID, code, time.Now().Unix())
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrInviteInvalid
	}
	return nil
}

// ListInvites 给管理页用：新的在前，未用的排在已用的前面。
func (s *Store) ListInvites(ctx context.Context, limit int) ([]Invite, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.rdb.QueryContext(ctx, `
		SELECT `+inviteCols+` FROM invites
		ORDER BY (used_by IS NOT NULL) ASC, id DESC
		LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Invite, 0, limit)
	for rows.Next() {
		iv, err := scanInvite(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, iv)
	}
	return out, rows.Err()
}

// DeleteInvite 只允许删没被用过的：已用过的码是「谁在什么时候被放进来」的记录，
// 删掉就断了账。
func (s *Store) DeleteInvite(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM invites WHERE id = ? AND used_by IS NULL`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// RegisterWithInvite 在同一个事务里「占码 → 建号 → 把码记到这个人头上」。
//
// 为什么不用「先建号再消费码」：码无效时就会留下一个已经建好的账号，
// 只能再删用户，删失败就成了半个号。反过来「先消费再建号」遇上用户名被占，
// 就把一个码白烧了。只有放进一个事务才两头都不亏。
func (s *Store) RegisterWithInvite(ctx context.Context, username, hash, code string) (*User, error) {
	code = NormalizeInviteCode(code)
	if code == "" {
		return nil, ErrInviteInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback() // 提交成功后这里是 no-op

	// 先把码占住（0 是「正在用、还没落到具体人」的临时值，不是合法 user id）。
	// 这一步同时做了「没用过 + 没过期」两个判断，交给 SQL 比在 Go 里比时间可靠。
	res, err := tx.ExecContext(ctx, `
		UPDATE invites SET used_by = 0
		WHERE code = ? AND used_by IS NULL
		  AND (expires_at IS NULL OR expires_at > ?)`, code, time.Now().Unix())
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, ErrInviteInvalid
	}

	now := time.Now().Unix()
	r2, err := tx.ExecContext(ctx, `
		INSERT INTO users (username, password_hash, role, status, created_at)
		VALUES (?, ?, 'user', 'active', ?)`, username, hash, now)
	if err != nil {
		if isUniqueViolation(err) {
			return nil, ErrUserExists
		}
		return nil, err
	}
	id, err := r2.LastInsertId()
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE invites SET used_by = ? WHERE code = ?`, id, code); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &User{ID: id, Username: username, PasswordHash: hash, Role: "user", Status: "active",
		CreatedAt: time.Unix(now, 0)}, nil
}

func scanInvite(row interface{ Scan(...any) error }) (Invite, error) {
	var iv Invite
	var usedBy, exp, created int64
	err := row.Scan(&iv.ID, &iv.Code, &iv.CreatedBy, &usedBy, &exp, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return Invite{}, ErrNotFound
	}
	if err != nil {
		return Invite{}, err
	}
	iv.UsedBy = usedBy
	if exp > 0 {
		iv.ExpiresAt = time.Unix(exp, 0)
	}
	iv.CreatedAt = time.Unix(created, 0)
	return iv, nil
}
