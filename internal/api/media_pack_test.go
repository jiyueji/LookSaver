package api

// 影音下载的两件配套事：整季打包的任务参数整理，和下载目录的回收。
// 这两块都很容易「看着对但边界不对」——集号重复、打包名重样、回收误删正在写的文件。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jiyueji/LookSaver/internal/config"
	"github.com/jiyueji/LookSaver/internal/media"
)

func TestNormalizeEpisodeList(t *testing.T) {
	got := normalizeEpisodeList([]int{3, 1, 3, 0, -2, 2})
	want := []int{1, 2, 3}
	if len(got) != len(want) {
		t.Fatalf("想得到 %v，实际 %v", want, got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("想得到 %v，实际 %v", want, got)
		}
	}
	if normalizeEpisodeList(nil) != nil {
		t.Fatal("空列表应该还是 nil，不能变成空切片去骗任务判断")
	}
}

func TestPackEntryName(t *testing.T) {
	cases := []struct {
		ref  media.EpisodeRef
		ext  string
		want string
	}{
		// 采集站常见的集名：带上作品名，别让用户解压出一堆「第01集.ts」
		{media.EpisodeRef{ItemTitle: "漫长的季节", EpTitle: "第01集", Episode: 1}, "ts", "漫长的季节 第01集.ts"},
		// 集名就是作品名（单集电影）时只留一次
		{media.EpisodeRef{ItemTitle: "流浪地球2", EpTitle: "流浪地球2", Episode: 1}, "mp4", "流浪地球2.mp4"},
		// 没集名就退回作品名，别编一个「第07集」出来
		{media.EpisodeRef{ItemTitle: "专辑", EpTitle: "", Episode: 7}, "mp3", "专辑.mp3"},
	}
	for _, c := range cases {
		if got := packEntryName(c.ref, c.ext); got != c.want {
			t.Fatalf("%+v 想得到 %q，实际 %q", c.ref, c.want, got)
		}
	}
}

func TestDisplayTitlePack(t *testing.T) {
	p := mediaDownloadPayload{Title: "漫长的季节", EpTitle: "第01集", Pack: true, Episodes: []int{1, 2, 3}}
	if got := displayTitle(p); got != "漫长的季节 全3集" {
		t.Fatalf("打包任务标题不对：%q", got)
	}
	single := mediaDownloadPayload{Title: "漫长的季节", EpTitle: "第01集"}
	if got := displayTitle(single); got != "漫长的季节 第01集" {
		t.Fatalf("单集标题不对：%q", got)
	}
}

func TestBuildMissingNote(t *testing.T) {
	note := buildMissingNote("漫长的季节", []string{"漫长的季节 第05集：源站返回的是网页", "漫长的季节 第09集：连接超时"})
	for _, want := range []string{"漫长的季节", "缺了 2 集", "第05集", "第09集", "换一条线路"} {
		if !strings.Contains(note, want) {
			t.Fatalf("说明里应该有 %q，实际：\n%s", want, note)
		}
	}
}

func TestCleanMediaDownloads(t *testing.T) {
	dir := t.TempDir()
	s := &Server{cfg: &config.Config{DBPath: filepath.Join(dir, "data", "looksaver.db")}}
	dlDir := s.mediaDownloadDir()

	old := filepath.Join(dlDir, "job_1.mp4")
	fresh := filepath.Join(dlDir, "job_2.zip")
	part := filepath.Join(dlDir, "job_3.part")
	work := filepath.Join(dlDir, ".work_4_abc")
	for _, p := range []string{old, fresh, part} {
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(work, 0o755); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-8 * 24 * time.Hour)
	for _, p := range []string{old, part} {
		if err := os.Chtimes(p, past, past); err != nil {
			t.Fatal(err)
		}
	}

	if n := s.cleanMediaDownloads(); n != 1 {
		t.Fatalf("应该只删掉 1 个过期成品，实际删了 %d 个", n)
	}
	for _, gone := range []string{old} {
		if _, err := os.Stat(gone); !os.IsNotExist(err) {
			t.Fatalf("%s 应该被删掉", filepath.Base(gone))
		}
	}
	for _, kept := range []string{fresh, part, work} {
		if _, err := os.Stat(kept); err != nil {
			t.Fatalf("%s 不该被删：%v", filepath.Base(kept), err)
		}
	}
}
