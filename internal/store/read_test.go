package store

import (
	"context"
	"testing"
)

// 换过源的书，书架必须继续用「上次读的那个源」，不能按「最近更新」跳回老源。
func TestListShelfPrefersLastReadSource(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()

	if _, err := st.UpsertSources(ctx, []SourceInput{{Name: "测试源", URL: "https://src.test", Tier: "l1", Meta: "{}", Config: "{}"}}); err != nil {
		t.Fatalf("upsert sources: %v", err)
	}
	var srcID int64
	if err := st.db.QueryRowContext(ctx, `SELECT id FROM sources WHERE url = 'https://src.test'`).Scan(&srcID); err != nil {
		t.Fatalf("query source id: %v", err)
	}

	bs1, bookID, err := st.UpsertBookSource(ctx, srcID, "https://src.test/old", "同一本书", "某作者", "", "", "", 10)
	if err != nil {
		t.Fatalf("upsert bs1: %v", err)
	}
	// 同书名同作者 → 指向同一个 book，只是多了一条 book_source（换源后的新地址）
	bs2, bookID2, err := st.UpsertBookSource(ctx, srcID, "https://src.test/new", "同一本书", "某作者", "", "", "", 12)
	if err != nil {
		t.Fatalf("upsert bs2: %v", err)
	}
	if bookID != bookID2 {
		t.Fatalf("两个源应归到同一本书：%d != %d", bookID, bookID2)
	}
	if bs1 == bs2 {
		t.Fatalf("两个源应是不同的 book_source 记录：%d == %d", bs1, bs2)
	}

	u, err := st.CreateUser(ctx, "shelfuser", hash(t, "pw-123456"), "user")
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	if err := st.AddShelf(ctx, u.ID, bookID); err != nil {
		t.Fatalf("add shelf: %v", err)
	}
	// 读到第二个源的第 5 章
	if err := st.SaveProgress(ctx, u.ID, bookID, bs2, 5, 0.42); err != nil {
		t.Fatalf("save progress: %v", err)
	}

	items, err := st.ListShelf(ctx, u.ID)
	if err != nil {
		t.Fatalf("list shelf: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("书架应只有 1 本，实际 %d", len(items))
	}
	if items[0].BookSourceID != bs2 {
		t.Fatalf("书架应继续用上次读的源 %d，实际 %d", bs2, items[0].BookSourceID)
	}
	if items[0].ChapterIdx != 5 {
		t.Fatalf("章节进度应为 5，实际 %d", items[0].ChapterIdx)
	}
}

// 移除书架时，前端弹窗承诺「阅读进度一起清掉」，那就必须真清。
func TestRemoveShelfClearsProgress(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()

	if _, err := st.UpsertSources(ctx, []SourceInput{{Name: "测试源", URL: "https://src2.test", Tier: "l1", Meta: "{}", Config: "{}"}}); err != nil {
		t.Fatalf("upsert sources: %v", err)
	}
	var srcID int64
	if err := st.db.QueryRowContext(ctx, `SELECT id FROM sources WHERE url = 'https://src2.test'`).Scan(&srcID); err != nil {
		t.Fatalf("query source id: %v", err)
	}
	bsID, bookID, err := st.UpsertBookSource(ctx, srcID, "https://src2.test/book", "另一本书", "作者二", "", "", "", 3)
	if err != nil {
		t.Fatalf("upsert book source: %v", err)
	}

	u, err := st.CreateUser(ctx, "shelfuser2", hash(t, "pw-123456"), "user")
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	if err := st.AddShelf(ctx, u.ID, bookID); err != nil {
		t.Fatalf("add shelf: %v", err)
	}
	if err := st.SaveProgress(ctx, u.ID, bookID, bsID, 1, 0.5); err != nil {
		t.Fatalf("save progress: %v", err)
	}
	if err := st.RemoveShelf(ctx, u.ID, bookID); err != nil {
		t.Fatalf("remove shelf: %v", err)
	}

	// GetProgress 没记录时返回零值（不报错）
	if bsID2, idx, pct, err := st.GetProgress(ctx, u.ID, bookID); err != nil || bsID2 != 0 || idx != 0 || pct != 0 {
		t.Fatalf("移除书架后进度应被清掉，实际 bs=%d idx=%d pct=%v err=%v", bsID2, idx, pct, err)
	}
	if items, err := st.ListShelf(ctx, u.ID); err != nil || len(items) != 0 {
		t.Fatalf("书架应为空，实际 %d 条（err=%v）", len(items), err)
	}
}

// token 版本号：改密/停用/登出都要把旧 token 作废。
func TestRevokeTokensBumpsVersion(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()

	u, err := st.CreateUser(ctx, "veruser", hash(t, "pw-123456"), "user")
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	if err := st.RevokeTokens(ctx, u.ID); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	got, err := st.UserByID(ctx, u.ID)
	if err != nil {
		t.Fatalf("user by id: %v", err)
	}
	if got.TokenVer != u.TokenVer+1 {
		t.Fatalf("token_ver 应 +1：before=%d after=%d", u.TokenVer, got.TokenVer)
	}
}
