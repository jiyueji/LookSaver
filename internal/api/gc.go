package api

// 导出目录（data/exports）与下载目录（data/downloads）的回收。
//
// 一份 TXT 导出就是整本书的正文（400 章 ≈ 14MB），EPUB 更大；一集高清剧集几百兆、
// 一个整季压缩包能到几个 G。这些东西用户通常下载一次就不再需要，之前只有「删任务」
// 这一条路会删文件，结果目录里堆着几十个没人管的大文件。这里按时间 + 总量两条线兜底：
//
//   - 超过保留期的文件直接删（导出 7 天，下载 7 天）；
//   - 总量超过上限时，从最老的开始删，直到降到上限以下（导出 2GB，下载 8GB）；
//   - 正在跑的任务产物不碰（下载先写 .part，打包先写临时目录，都不参与回收）。

import (
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	exportKeepFor   = 7 * 24 * time.Hour
	exportKeepBytes = int64(2) << 30 // 2GB
	exportGCEvery   = 6 * time.Hour

	// 下载件比导出件大得多：一部电影就 1~2G，整季压缩包更夸张
	mediaKeepFor   = 7 * 24 * time.Hour
	mediaKeepBytes = int64(8) << 30 // 8GB
)

func (s *Server) startFileGC() {
	go func() {
		// 启动先等一会儿：别和应用初始化抢 IO，也别在用户刚启动时删他的文件
		time.Sleep(90 * time.Second)
		for {
			s.cleanExports()
			s.cleanMediaDownloads()
			time.Sleep(exportGCEvery)
		}
	}()
}

type exportFile struct {
	path string
	size int64
	mod  time.Time
}

// cleanExports 返回删掉的文件数，方便测试直接断言。
func (s *Server) cleanExports() int {
	dir := s.exportDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	files := make([]exportFile, 0, len(entries))
	var total int64
	for _, e := range entries {
		if e.IsDir() || !strings.HasPrefix(e.Name(), "job_") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		files = append(files, exportFile{path: filepath.Join(dir, e.Name()), size: info.Size(), mod: info.ModTime()})
		total += info.Size()
	}
	if len(files) == 0 {
		return 0
	}

	now := time.Now()
	removed := 0
	// 1) 太老的，直接删
	for _, f := range files {
		if now.Sub(f.mod) > exportKeepFor {
			if err := os.Remove(f.path); err == nil {
				removed++
				total -= f.size
				slog.Info("清理过期导出件", "file", filepath.Base(f.path), "age", now.Sub(f.mod).Round(time.Hour).String())
			}
		}
	}
	if total <= exportKeepBytes {
		return removed
	}

	// 2) 还是超量：从最老的开始删，但半小时内刚写的算「可能正在生成」，跳过
	rest := make([]exportFile, 0, len(files))
	for _, f := range files {
		if _, err := os.Stat(f.path); err == nil {
			rest = append(rest, f)
		}
	}
	sort.Slice(rest, func(i, j int) bool { return rest[i].mod.Before(rest[j].mod) })
	for _, f := range rest {
		if total <= exportKeepBytes {
			break
		}
		if now.Sub(f.mod) < 30*time.Minute {
			continue
		}
		if err := os.Remove(f.path); err == nil {
			removed++
			total -= f.size
			slog.Info("按容量上限清理导出件", "file", filepath.Base(f.path), "sizeMB", f.size>>20)
		}
	}
	return removed
}

// cleanMediaDownloads 清理 data/downloads：7 天前的成品、超过 8GB 时从最老的删。
// .part（正在写）和 .work_*（打包临时目录）一律不碰——它们是任务进行中的中间状态。
func (s *Server) cleanMediaDownloads() int {
	dir := s.mediaDownloadDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	type mediaFile struct {
		path string
		size int64
		mod  time.Time
	}
	files := make([]mediaFile, 0, len(entries))
	var total int64
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasPrefix(name, "job_") || strings.HasSuffix(name, ".part") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		files = append(files, mediaFile{path: filepath.Join(dir, name), size: info.Size(), mod: info.ModTime()})
		total += info.Size()
	}
	if len(files) == 0 {
		return 0
	}

	now := time.Now()
	removed := 0
	for _, f := range files {
		if now.Sub(f.mod) <= mediaKeepFor {
			continue
		}
		if err := os.Remove(f.path); err == nil {
			removed++
			total -= f.size
			slog.Info("清理过期下载件", "file", filepath.Base(f.path), "age", now.Sub(f.mod).Round(time.Hour).String())
		}
	}
	if total <= mediaKeepBytes {
		return removed
	}

	rest := make([]mediaFile, 0, len(files))
	for _, f := range files {
		if _, err := os.Stat(f.path); err == nil {
			rest = append(rest, f)
		}
	}
	sort.Slice(rest, func(i, j int) bool { return rest[i].mod.Before(rest[j].mod) })
	for _, f := range rest {
		if total <= mediaKeepBytes {
			break
		}
		// 半小时内刚写过的不动：可能是正在下载/正在打包的成品
		if now.Sub(f.mod) < 30*time.Minute {
			continue
		}
		if err := os.Remove(f.path); err == nil {
			removed++
			total -= f.size
			slog.Info("按容量上限清理下载件", "file", filepath.Base(f.path), "sizeMB", f.size>>20)
		}
	}
	return removed
}
