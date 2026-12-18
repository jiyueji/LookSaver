package store

import (
	"context"
	"path/filepath"
	"testing"
)

// 首屏搜索只该抽还能连上的源；blocked/unreachable 留在池子里只会让
// 每一轮都白等超时。这里直接建几条不同 probe_status 的源验证过滤和 total。
func TestSearchSourcesSkipsDeadSources(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "search.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	rows := []struct {
		name   string
		status string
	}{
		{"ok-source", "ok"},
		{"new-source", "unprobed"},
		{"slow-source", "timeout"},
		{"blocked-source", "blocked"},
		{"dead-source", "unreachable"},
	}
	for _, r := range rows {
		if _, err := st.db.ExecContext(ctx, `
			INSERT INTO sources (type, name, config, enabled, tier, probe_status, created_at)
			VALUES ('legado', ?, '{}', 1, 'l1', ?, 0)`, r.name, r.status); err != nil {
			t.Fatalf("insert %s: %v", r.name, err)
		}
	}

	got, total, err := st.SearchSources(ctx, 10, 0)
	if err != nil {
		t.Fatalf("search sources: %v", err)
	}
	if total != 3 {
		t.Fatalf("total = %d, want 3 (blocked/unreachable excluded)", total)
	}
	if len(got) != 3 {
		t.Fatalf("len = %d, want 3: %+v", len(got), got)
	}
	for _, src := range got {
		if src.ProbeStatus == "blocked" || src.ProbeStatus == "unreachable" {
			t.Fatalf("dead source leaked into search pool: %+v", src)
		}
	}
}
