package drive

// 网盘目录解析的协议测试。
//
// 盯的是「多级路径真的逐级走」这件事：以前只认根目录下一层文件夹名，
// 于是默认值 LookSaver/《书名》会被当成一个带斜杠的怪名字，
// 这里用一棵假的目录树把每一级的请求都钉死。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

type dirLog struct {
	mu      sync.Mutex
	tree    map[string][]DirEntry // pdir_fid -> 子目录
	asked   []string              // 每次 sort 请求的 pdir_fid
	created []string              // 每次建目录 "parent/name"
	seq     int
}

// newDirServer 起一个假夸克，只实现 file/sort 与建目录。
// 目录树按「LookSaver / 诡秘之主」两层预置，用来验证逐级解析。
func newDirServer(t *testing.T) (*httptest.Server, *dirLog) {
	t.Helper()
	log := &dirLog{
		tree: map[string][]DirEntry{
			"0":  {{Name: "LookSaver", FID: "d1"}},
			"d1": {{Name: "诡秘之主", FID: "d2"}, {Name: "三体", FID: "d3"}},
		},
	}
	mux := http.NewServeMux()
	writeOK := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	env := func(data any) map[string]any {
		return map[string]any{"status": 200, "code": 0, "data": data}
	}

	mux.HandleFunc("/1/clouddrive/file/sort", func(w http.ResponseWriter, r *http.Request) {
		parent := r.URL.Query().Get("pdir_fid")
		log.mu.Lock()
		log.asked = append(log.asked, parent)
		// 只列文件夹（file_type=0），顺手塞一个文件进去，确认会被过滤
		list := []map[string]any{}
		for _, d := range log.tree[parent] {
			list = append(list, map[string]any{"fid": d.FID, "file_name": d.Name, "file_type": 0})
		}
		list = append(list, map[string]any{"fid": "file-1", "file_name": "notes.txt", "file_type": 1})
		log.mu.Unlock()
		writeOK(w, env(map[string]any{"list": list}))
	})

	mux.HandleFunc("/1/clouddrive/file", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var body struct {
			PdirFID  string `json:"pdir_fid"`
			FileName string `json:"file_name"`
		}
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		log.mu.Lock()
		log.seq++
		fid := fmt.Sprintf("new-%d", log.seq)
		log.tree[body.PdirFID] = append(log.tree[body.PdirFID], DirEntry{Name: body.FileName, FID: fid})
		log.tree[fid] = nil
		log.created = append(log.created, body.PdirFID+"/"+body.FileName)
		log.mu.Unlock()
		writeOK(w, env(map[string]any{"fid": fid}))
	})

	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, log
}

func TestListDirsWalksPath(t *testing.T) {
	srv, log := newDirServer(t)
	q := newQuark("kps=x")
	q.base = srv.URL

	dirs, err := q.ListDirs(context.Background(), "")
	if err != nil {
		t.Fatalf("列根目录失败：%v", err)
	}
	if len(dirs) != 1 || dirs[0].Name != "LookSaver" {
		t.Fatalf("根目录应只有 LookSaver，得到 %+v", dirs)
	}

	dirs, err = q.ListDirs(context.Background(), "LookSaver")
	if err != nil {
		t.Fatalf("列 LookSaver 失败：%v", err)
	}
	if len(dirs) != 2 {
		t.Fatalf("LookSaver 下应有 2 个目录，得到 %+v", dirs)
	}
	if dirs[0].Name != "诡秘之主" || dirs[1].Name != "三体" {
		t.Fatalf("目录名不对：%+v", dirs)
	}

	dirs, err = q.ListDirs(context.Background(), "/LookSaver/诡秘之主/")
	if err != nil {
		t.Fatalf("列二级目录失败：%v", err)
	}
	if len(dirs) != 0 {
		t.Fatalf("诡秘之主下应为空，得到 %+v", dirs)
	}

	log.mu.Lock()
	asked := append([]string(nil), log.asked...)
	log.mu.Unlock()
	// 第一次列根目录只问 0；列 LookSaver 要先问 0 再问 d1；
	// 列二级目录则是 0 → d1 → d2，每一级都单独问过，没有跳过中间层
	if len(asked) != 6 {
		t.Fatalf("列目录的请求次数不对：%v", asked)
	}
	if strings.Join(asked[1:3], ",") != "0,d1" {
		t.Fatalf("列 LookSaver 时应先问根再问 d1：%v", asked)
	}
	if strings.Join(asked[3:], ",") != "0,d1,d2" {
		t.Fatalf("逐级解析的请求序列不对：%v", asked)
	}
}

func TestListDirsMissingPath(t *testing.T) {
	srv, _ := newDirServer(t)
	q := newQuark("kps=x")
	q.base = srv.URL

	_, err := q.ListDirs(context.Background(), "LookSaver/不存在的书")
	if err == nil {
		t.Fatal("路径不存在时应报错，否则前端无从提示「会新建」")
	}
	var de *Error
	if !errors.As(err, &de) || de.Code != CodeDirNotFound {
		t.Fatalf("错误码应为 %s，得到 %v", CodeDirNotFound, err)
	}
}

func TestResolveDirCreatesEachLevel(t *testing.T) {
	srv, log := newDirServer(t)
	q := newQuark("kps=x")
	q.base = srv.URL

	fid, err := q.resolveDir(context.Background(), "LookSaver/新书/第一卷", true)
	if err != nil {
		t.Fatalf("建多级目录失败：%v", err)
	}
	if fid == "" {
		t.Fatal("解析结果 fid 为空")
	}

	log.mu.Lock()
	created := append([]string(nil), log.created...)
	log.mu.Unlock()
	// LookSaver 已经存在，只该建「新书」和「第一卷」，且第二级挂在第一级下面
	if len(created) != 2 {
		t.Fatalf("应只建 2 层，实际建了 %d 层：%v", len(created), created)
	}
	if !strings.HasSuffix(created[0], "/新书") {
		t.Fatalf("第一层应建在新书的父目录下：%v", created)
	}
	if !strings.HasSuffix(created[1], "/第一卷") {
		t.Fatalf("第二层应挂在第一层下面：%v", created)
	}
}

func TestEnsureDirEmptyMeansRoot(t *testing.T) {
	srv, log := newDirServer(t)
	q := newQuark("kps=x")
	q.base = srv.URL

	fid, err := q.ensureDir(context.Background(), "  /  ")
	if err != nil {
		t.Fatalf("空路径应直接回根目录：%v", err)
	}
	if fid != "0" {
		t.Fatalf("空路径应解析为根目录 0，得到 %q", fid)
	}
	log.mu.Lock()
	defer log.mu.Unlock()
	if len(log.asked) != 0 {
		t.Fatalf("空路径不该发任何列目录请求，实际发了 %v", log.asked)
	}
}
