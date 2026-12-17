package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

// 「继续探测（剩 N）」必须真的往后走：没探过的排最前，其次是最久没探的。
// 以前没有 ORDER BY，SQLite 按 rowid 返回，每次都重探同一批前 200 条。
func TestProbeTargetsRotatesByLastProbe(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	in := []SourceInput{
		{Name: "a", URL: "https://a.example", Enabled: true},
		{Name: "b", URL: "https://b.example", Enabled: true},
		{Name: "c", URL: "https://c.example", Enabled: true},
	}
	if _, err := st.UpsertSources(ctx, in); err != nil {
		t.Fatal(err)
	}
	rows, _, err := st.ListSources(ctx, SourceFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 {
		t.Fatalf("应有 3 条源，实际 %d", len(rows))
	}
	byName := map[string]int64{}
	for _, r := range rows {
		byName[r.Name] = r.ID
	}
	// 先把 a 探过：它应该被排到最后
	if err := st.SaveProbes(ctx, []ProbeUpdate{{ID: byName["a"], Status: "ok", LatencyMS: 10, Score: 1}}); err != nil {
		t.Fatal(err)
	}
	got, err := st.ProbeTargets(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("应有 3 个目标，实际 %d", len(got))
	}
	if got[len(got)-1].ID != byName["a"] {
		t.Fatalf("探过的源应排在最后，实际顺序 %+v", got)
	}
}

// probe_logs 只写不读，必须自己过期清理，否则全量探测几次就把库撑大。
func TestSaveProbesPrunesOldLogs(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if _, err := st.UpsertSources(ctx, []SourceInput{{Name: "a", URL: "https://a.example", Enabled: true}}); err != nil {
		t.Fatal(err)
	}
	rows, _, err := st.ListSources(ctx, SourceFilter{})
	if err != nil || len(rows) != 1 {
		t.Fatalf("应有 1 条源: %v", err)
	}
	id := rows[0].ID
	old := time.Now().Add(-30 * 24 * time.Hour).Unix()
	if _, err := st.db.ExecContext(ctx,
		`INSERT INTO probe_logs (source_id, stage, ok, latency_ms, created_at) VALUES (?, 'reach', 1, 5, ?)`,
		id, old); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveProbes(ctx, []ProbeUpdate{{ID: id, Status: "ok", LatencyMS: 9, Score: 1}}); err != nil {
		t.Fatal(err)
	}
	var oldLeft, fresh int
	if err := st.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM probe_logs WHERE created_at = ?`, old).Scan(&oldLeft); err != nil {
		t.Fatal(err)
	}
	if err := st.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM probe_logs WHERE source_id = ?`, id).Scan(&fresh); err != nil {
		t.Fatal(err)
	}
	if oldLeft != 0 {
		t.Fatalf("过期日志应被清掉，还剩 %d 条", oldLeft)
	}
	if fresh != 1 {
		t.Fatalf("新写的日志应保留，实际 %d 条", fresh)
	}

	// 同一批日志顺带给出「近 7 天成功率」：一次成功、一次失败 →
	// 列表里应该是 1/2，用户才知道是偶发还是常挂。
	if err := st.SaveProbes(ctx, []ProbeUpdate{{ID: id, Status: "timeout", LatencyMS: 8000, Score: 0}}); err != nil {
		t.Fatal(err)
	}
	list, _, err := st.ListSources(ctx, SourceFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 {
		t.Fatalf("应有 1 条源，实际 %d", len(list))
	}
	if list[0].Probe7dTotal != 2 || list[0].Probe7dOK != 1 {
		t.Fatalf("7 天成功率应为 1/2，实际 %d/%d", list[0].Probe7dOK, list[0].Probe7dTotal)
	}
}
