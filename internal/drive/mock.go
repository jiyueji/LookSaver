package drive

// 假网盘：给本地跑通全链路用（也用于单测）。
// 它不访问外网，但把每一步都留痕到 data/mockdrive/<id>/，这样「转存成功」
// 能在硬盘上看到具体文件，而不是只看一个 200。

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type mock struct {
	kind string
	root string
}

func newMock(kind string) *mock {
	return &mock{kind: kind, root: filepath.Join("data", "mockdrive")}
}

func (m *mock) Type() string { return m.kind }

func (m *mock) Check(ctx context.Context) (Info, error) {
	return Info{Nickname: "本地模拟盘", Used: 128 << 20, Total: 10 << 30, Member: "MOCK"}, nil
}

func (m *mock) Share(ctx context.Context, shareURL, passcode string) (Share, error) {
	pid, err := PwdID(shareURL)
	if err != nil {
		return Share{}, err
	}
	return Share{
		PwdID: pid,
		Title: "模拟分享 " + pid,
		Total: 2,
		Items: []Item{
			{FID: "fid-" + pid + "-1", Token: "tok-1", Name: "诡秘之主.epub", Size: 8 << 20},
			{FID: "fid-" + pid + "-2", Token: "tok-2", Name: "诡秘之主.txt", Size: 14 << 20},
		},
	}, nil
}

func (m *mock) Save(ctx context.Context, shareURL, passcode, toDir string, fids []string) (int, error) {
	sh, err := m.Share(ctx, shareURL, passcode)
	if err != nil {
		return 0, err
	}
	want := make(map[string]bool, len(fids))
	for _, f := range fids {
		want[f] = true
	}
	dir := filepath.Join(m.root, toDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return 0, err
	}

	saved := 0
	var log []string
	for _, it := range sh.Items {
		if len(want) > 0 && !want[it.FID] && !want[it.Name] {
			continue
		}
		sum := sha1.Sum([]byte(it.Name))
		name := hex.EncodeToString(sum[:4]) + "_" + it.Name
		body := fmt.Sprintf("mock file %s (%d bytes)\ntransferred at %s\nsource: %s\n",
			it.Name, it.Size, time.Now().Format(time.RFC3339), shareURL)
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			return saved, err
		}
		log = append(log, it.Name)
		saved++
	}
	raw, _ := json.MarshalIndent(map[string]any{
		"shareUrl": shareURL,
		"dir":      toDir,
		"files":    log,
		"at":       time.Now().Unix(),
	}, "", "  ")
	_ = os.WriteFile(filepath.Join(dir, "transfer-log.json"), raw, 0o644)
	return saved, nil
}

// mock 的构造入口要能接受空 cookie——本地测试不需要登录态。
func mockKindOf(kind string) string {
	if strings.TrimSpace(kind) == "" {
		return "mock"
	}
	return kind
}

// ListDirs 读本地 mockdrive 目录，模拟真盘的「选目录」。
// 路径不存在时同样回 CodeDirNotFound，方便前端在这两种盘上看到一致的行为。
func (m *mock) ListDirs(ctx context.Context, path string) ([]DirEntry, error) {
	root := m.root
	clean := strings.Trim(strings.TrimSpace(path), "/")
	if clean != "" {
		for _, seg := range strings.Split(clean, "/") {
			seg = strings.TrimSpace(seg)
			if seg == "" || seg == "." || seg == ".." {
				continue
			}
			root = filepath.Join(root, seg)
		}
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, errf(CodeDirNotFound, "目录还没建：%s", clean)
		}
		return nil, errf(CodeUnknown, "读目录失败：%v", err)
	}
	out := make([]DirEntry, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() {
			out = append(out, DirEntry{Name: e.Name(), FID: "mock-" + e.Name()})
		}
	}
	return out, nil
}

// Upload 把文件真写到 data/mockdrive/<dir>/ 下，这样「上传成功」在硬盘上看得见。
// 真盘那边是一堆分片请求，这里一步到位——但对外表现（fid/名称/大小）要一致，
// 上层代码不需要知道是真是假。
func (m *mock) Upload(ctx context.Context, req UploadRequest) (UploadResult, error) {
	if req.Src == nil || req.Size <= 0 {
		return UploadResult{}, errf(CodeUnknown, "文件是空的，没什么可上传的")
	}
	dir := filepath.Join(m.root, strings.TrimSpace(req.ToDir))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return UploadResult{}, errf(CodeUnknown, "建目录失败：%v", err)
	}
	dst := filepath.Join(dir, filepath.Base(req.Name))
	f, err := os.Create(dst)
	if err != nil {
		return UploadResult{}, errf(CodeUnknown, "创建文件失败：%v", err)
	}
	n, err := io.Copy(f, req.Src)
	cerr := f.Close()
	if err != nil || cerr != nil {
		return UploadResult{}, errf(CodeUnknown, "写入失败：%v", firstErr(err, cerr))
	}
	if req.Progress != nil {
		req.Progress(100)
	}
	sum := sha1.Sum([]byte(req.Name))
	return UploadResult{
		FID:  "mock-" + hex.EncodeToString(sum[:6]),
		Name: filepath.Base(req.Name),
		Size: n,
		Dir:  strings.TrimSpace(req.ToDir),
	}, nil
}

func firstErr(a, b error) error {
	if a != nil {
		return a
	}
	return b
}
