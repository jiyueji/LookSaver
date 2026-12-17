package store

import (
	"context"
	"path/filepath"
	"testing"
)

// 综合频道的整条链路：建频道 → 三条不同内容的分享 → 切分类 → 看各自落哪儿。
// 单元测试只证明「标题怎么猜」，这里证明「猜完真的写进了库」。
func TestApplyChannelKindMixed(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "kind.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	ch, err := st.UpsertTGChannel(ctx, "mixed_chan", "", ChannelMixed)
	if err != nil {
		t.Fatalf("add channel: %v", err)
	}
	items := []ShareLink{
		{Title: "三体全集 epub+mobi", URL: "https://pan.quark.cn/s/a", Kind: "book", Source: ch.Channel},
		{Title: "沙丘2 2160P 蓝光 中字", URL: "https://pan.quark.cn/s/b", Kind: "book", Source: ch.Channel},
		{Title: "林志炫 單身情歌 FLAC 无损", URL: "https://pan.quark.cn/s/c", Kind: "book", Source: ch.Channel},
	}
	if _, err := st.UpsertShares(ctx, items); err != nil {
		t.Fatalf("upsert shares: %v", err)
	}

	// 三条都按书落的库，切成综合后：书那条不变，另外两条要改类型。
	n, err := st.ApplyChannelKind(ctx, ch.Channel, ChannelMixed)
	if err != nil {
		t.Fatalf("apply kind: %v", err)
	}
	if n != 2 {
		t.Fatalf("retyped = %d, want 2（本来就是书的不用动）", n)
	}

	want := map[string]string{
		"https://pan.quark.cn/s/a": "book",
		"https://pan.quark.cn/s/b": "tv",
		"https://pan.quark.cn/s/c": "music",
	}
	rows, err := st.db.QueryContext(ctx, `SELECT url, kind FROM share_links`)
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	defer rows.Close()
	got := 0
	for rows.Next() {
		var url, kind string
		if err := rows.Scan(&url, &kind); err != nil {
			t.Fatalf("scan: %v", err)
		}
		if want[url] != kind {
			t.Errorf("%s = %s, want %s", url, kind, want[url])
		}
		got++
	}
	if got != len(want) {
		t.Fatalf("读到 %d 条，want %d", got, len(want))
	}

	// 再切一次综合：类型已经对了，不该有多余写入。
	if n, err := st.ApplyChannelKind(ctx, ch.Channel, ChannelMixed); err != nil || n != 0 {
		t.Fatalf("second apply = %d, %v; want 0, nil", n, err)
	}
}
