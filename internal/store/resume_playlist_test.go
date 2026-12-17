package store

// 续播与歌单整理：这两块都动了 schema 和「顺序」这种容易写错的地方，
// 单独用临时库跑一遍，比在页面上点十三次靠谱。

import (
	"context"
	"path/filepath"
	"testing"
)

func newLibTestStore(t *testing.T) *Store {
	t.Helper()
	st, err := Open(filepath.Join(t.TempDir(), "lib.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.Migrate(context.Background()); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return st
}

func TestResumeByMedia(t *testing.T) {
	ctx := context.Background()
	st := newLibTestStore(t)

	id, err := st.CreateLibraryItem(ctx, LibraryItem{
		UserID: 1, Kind: "tv", SourceKey: "media:abc123", Title: "三体", TotalUnits: 10,
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	// 没看过：零值，不报错
	m, gotID, err := st.ResumeByMedia(ctx, 1, "abc123")
	if err != nil || m.Seconds != 0 || gotID != id {
		t.Fatalf("初始进度应全零：%+v %d %v", m, gotID, err)
	}

	// 第 3 集看到 12 分钟，一集 45 分钟
	n, err := st.SetResumeByMedia(ctx, 1, "abc123", ResumeMark{Edition: 0, Episode: 3, Seconds: 720, Duration: 2700})
	if err != nil || n != 1 {
		t.Fatalf("写进度：n=%d err=%v", n, err)
	}
	m, _, err = st.ResumeByMedia(ctx, 1, "abc123")
	if err != nil {
		t.Fatalf("读进度: %v", err)
	}
	if m.Episode != 3 || m.Seconds != 720 {
		t.Fatalf("进度没写对：%+v", m)
	}

	it, err := st.GetLibraryItem(ctx, 1, id)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	// (2 + 720/2700) / 10 ≈ 0.2267
	if it.Progress < 0.22 || it.Progress > 0.23 {
		t.Fatalf("progress 换算不对：%v", it.Progress)
	}
	if it.MediaID != "abc123" {
		t.Fatalf("mediaId 应从 source_key 拆出来：%q", it.MediaID)
	}

	// 不在库里的作品：不报错，返回 0 行
	if n, err := st.SetResumeByMedia(ctx, 1, "nope", ResumeMark{Episode: 1, Seconds: 10}); err != nil || n != 0 {
		t.Fatalf("库里没有的作品不该报错：n=%d err=%v", n, err)
	}

	// 书籍行不该有 mediaId
	bid, _ := st.CreateLibraryItem(ctx, LibraryItem{UserID: 1, Kind: "book", SourceKey: "book:9", Title: "书"})
	book, _ := st.GetLibraryItem(ctx, 1, bid)
	if book.MediaID != "" {
		t.Fatalf("书籍不该带 mediaId：%q", book.MediaID)
	}
}

func TestPlaylistRenameAndReorder(t *testing.T) {
	ctx := context.Background()
	st := newLibTestStore(t)

	pid, err := st.CreatePlaylist(ctx, 1, "旧名字", "local", "")
	if err != nil {
		t.Fatalf("create playlist: %v", err)
	}
	if err := st.RenamePlaylist(ctx, 1, pid, "新名字"); err != nil {
		t.Fatalf("rename: %v", err)
	}
	list, _ := st.ListPlaylists(ctx, 1)
	if len(list) != 1 || list[0].Name != "新名字" {
		t.Fatalf("改名没生效：%+v", list)
	}
	// 别人的歌单改不动
	if err := st.RenamePlaylist(ctx, 2, pid, "偷改"); err == nil {
		t.Fatal("跨用户改名应该失败")
	}

	// 建三首歌，按 1 2 3 加进去
	ids := make([]int64, 0, 3)
	for _, name := range []string{"A", "B", "C"} {
		id, err := st.CreateLibraryItem(ctx, LibraryItem{UserID: 1, Kind: "music", SourceKey: "ext:" + name, Title: name})
		if err != nil {
			t.Fatalf("create item: %v", err)
		}
		ids = append(ids, id)
		if err := st.AddPlaylistTrack(ctx, 1, pid, id); err != nil {
			t.Fatalf("add track: %v", err)
		}
	}

	// 倒过来
	if err := st.ReorderPlaylist(ctx, 1, pid, []int64{ids[2], ids[0], ids[1]}); err != nil {
		t.Fatalf("reorder: %v", err)
	}
	tracks, err := st.ListPlaylistTracks(ctx, 1, pid)
	if err != nil {
		t.Fatalf("list tracks: %v", err)
	}
	got := []string{}
	for _, tr := range tracks {
		got = append(got, tr.Title)
	}
	want := []string{"C", "A", "B"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("顺序不对：%v，期望 %v", got, want)
		}
	}

	// 只传一部分：没提到的保持相对顺序接在后面，不能丢
	if err := st.ReorderPlaylist(ctx, 1, pid, []int64{ids[1]}); err != nil {
		t.Fatalf("reorder partial: %v", err)
	}
	tracks, _ = st.ListPlaylistTracks(ctx, 1, pid)
	if len(tracks) != 3 || tracks[0].Title != "B" {
		names := []string{}
		for _, tr := range tracks {
			names = append(names, tr.Title)
		}
		t.Fatalf("部分重排后曲目丢了或首位不对：%v", names)
	}
}
