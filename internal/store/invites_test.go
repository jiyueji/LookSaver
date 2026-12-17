package store

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jiyueji/LookSaver/internal/auth"
)

func newTestStore(t *testing.T) *Store {
	t.Helper()
	st, err := Open(filepath.Join(t.TempDir(), "invites.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if err := st.Migrate(context.Background()); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func hash(t *testing.T, pw string) string {
	t.Helper()
	h, err := auth.HashPassword(pw)
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	return h
}

// 码要能被人抄：固定 4-4、只含不易混的字符。
func TestInviteCodeShape(t *testing.T) {
	for i := 0; i < 20; i++ {
		c := NewInviteCode()
		if len(c) != 9 || c[4] != '-' {
			t.Fatalf("码格式不对：%q", c)
		}
		// 字母表里刻意没有 0/1/I/O：这几个跟旁边字符看混了会让人以为码是错的
		if strings.ContainsAny(c, "01IO") {
			t.Fatalf("码里出现了易混字符：%q", c)
		}
	}
	if a, b := NewInviteCode(), NewInviteCode(); a == b {
		t.Fatalf("两次生成撞码：%s", a)
	}
}

// 抄错大小写、少写连字符、多了空格，都该能认出来。
func TestNormalizeInviteCode(t *testing.T) {
	cases := map[string]string{
		"abcd-efgh":     "ABCD-EFGH",
		" abcd efgh ":   "ABCD-EFGH",
		"ABCDEFGH":      "ABCD-EFGH",
		"abcd－efgh":     "ABCD-EFGH", // 全角连字符
		"  ABCD-EFGH\t": "ABCD-EFGH",
	}
	for in, want := range cases {
		if got := NormalizeInviteCode(in); got != want {
			t.Fatalf("%q → %q，应为 %q", in, got, want)
		}
	}
}

func TestRegisterWithInviteHappyPath(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)

	iv, err := st.CreateInvite(ctx, 1, time.Time{})
	if err != nil {
		t.Fatalf("create invite: %v", err)
	}
	u, err := st.RegisterWithInvite(ctx, "bob", hash(t, "password123"), iv.Code)
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	if u.ID == 0 || u.Role != "user" {
		t.Fatalf("新用户不对：%+v", u)
	}

	// 码被记到这个人头上
	got, err := st.InviteByCode(ctx, iv.Code)
	if err != nil {
		t.Fatal(err)
	}
	if got.UsedBy != u.ID {
		t.Fatalf("码应记到 %d，实际 %d", u.ID, got.UsedBy)
	}

	// 同一个码不能再用第二次
	if _, err := st.RegisterWithInvite(ctx, "carol", hash(t, "password123"), iv.Code); !errors.Is(err, ErrInviteInvalid) {
		t.Fatalf("复用码应报 ErrInviteInvalid，得到 %v", err)
	}
}

// 用户名被占时，码必须还原成可用，不能被白烧。
func TestRegisterWithInviteRollsBackOnDuplicateUser(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)

	if _, err := st.CreateUser(ctx, "bob", hash(t, "password123"), "user"); err != nil {
		t.Fatal(err)
	}
	iv, err := st.CreateInvite(ctx, 1, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.RegisterWithInvite(ctx, "bob", hash(t, "password123"), iv.Code); !errors.Is(err, ErrUserExists) {
		t.Fatalf("应报 ErrUserExists，得到 %v", err)
	}
	got, err := st.InviteByCode(ctx, iv.Code)
	if err != nil {
		t.Fatal(err)
	}
	if got.UsedBy != 0 {
		t.Fatalf("注册失败后码应还可用，实际 used_by=%d", got.UsedBy)
	}
}

func TestRegisterWithInviteExpired(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	iv, err := st.CreateInvite(ctx, 1, time.Now().Add(-time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.RegisterWithInvite(ctx, "dave", hash(t, "password123"), iv.Code); !errors.Is(err, ErrInviteInvalid) {
		t.Fatalf("过期码应无效，得到 %v", err)
	}
}

func TestInviteUnknownCode(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	if _, err := st.RegisterWithInvite(ctx, "eve", hash(t, "password123"), "ZZZZ-ZZZZ"); !errors.Is(err, ErrInviteInvalid) {
		t.Fatalf("不存在的码应无效，得到 %v", err)
	}
}

// 已用过的码是「谁被谁放进来」的账，不能删；没用的可以删。
func TestDeleteInviteGuardsUsedOnes(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)

	unused, err := st.CreateInvite(ctx, 1, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteInvite(ctx, unused.ID); err != nil {
		t.Fatalf("未用的码应能删：%v", err)
	}

	used, err := st.CreateInvite(ctx, 1, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.RegisterWithInvite(ctx, "frank", hash(t, "password123"), used.Code); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteInvite(ctx, used.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("用过的码不该能删，得到 %v", err)
	}
}

func TestListInvitesUnusedFirst(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	a, _ := st.CreateInvite(ctx, 1, time.Time{})
	b, _ := st.CreateInvite(ctx, 1, time.Time{})
	if _, err := st.RegisterWithInvite(ctx, "gina", hash(t, "password123"), a.Code); err != nil {
		t.Fatal(err)
	}
	list, err := st.ListInvites(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 {
		t.Fatalf("应有 2 个码，实际 %d", len(list))
	}
	if list[0].Code != b.Code {
		t.Fatalf("未用的码应排在前面，实际第一个是 %s", list[0].Code)
	}
}
