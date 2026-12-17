package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/jiyueji/LookSaver/internal/auth"
)

// 临时库：迁移、建号、改密、停用、列号，一条线走完。
// 这些操作原本只靠手工点页面验证，现在能进 CI。
func TestUserLifecycle(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	hash, err := auth.HashPassword("oldpassword")
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	u, err := st.CreateUser(ctx, "alice", hash, "admin")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if u.ID == 0 || u.Role != "admin" {
		t.Fatalf("unexpected user: %+v", u)
	}

	users, err := st.ListUsers(ctx)
	if err != nil || len(users) != 1 || users[0].Username != "alice" {
		t.Fatalf("list: %v %+v", err, users)
	}

	// 改密后旧密码必须失效
	newHash, err := auth.HashPassword("newpassword")
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	if err := st.SetPassword(ctx, "alice", newHash); err != nil {
		t.Fatalf("set password: %v", err)
	}
	got, err := st.UserByUsername(ctx, "alice")
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if auth.VerifyPassword("oldpassword", got.PasswordHash) {
		t.Fatal("旧密码仍然可用")
	}
	if !auth.VerifyPassword("newpassword", got.PasswordHash) {
		t.Fatal("新密码不可用")
	}

	// 不存在的账号返回 ErrNotFound，而不是静默成功
	if err := st.SetPassword(ctx, "nobody", newHash); !errors.Is(err, ErrNotFound) {
		t.Fatalf("期望 ErrNotFound，得到 %v", err)
	}

	if err := st.SetStatus(ctx, "alice", "disabled"); err != nil {
		t.Fatalf("disable: %v", err)
	}
	got, _ = st.UserByUsername(ctx, "alice")
	if got.Status != "disabled" {
		t.Fatalf("状态未更新: %s", got.Status)
	}
	if err := st.SetStatus(ctx, "nobody", "active"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("期望 ErrNotFound，得到 %v", err)
	}
}
