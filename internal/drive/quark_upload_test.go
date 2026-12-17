package drive

// 夸克上传的协议测试。
//
// 这套测试盯的不是「代码能跑」，而是「发给夸克的那几串东西对不对」：
// 分片数、partNumber、CompleteMultipartUpload 的 XML、以及最后有没有落账。
// 这些东西任何一处错了，真机上只会得到一句「上传失败」，而在本地是完全可以钉死的。

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

type upLog struct {
	mu       sync.Mutex
	parts    []string
	idx      []string
	commit   string
	finishes int
	preBody  map[string]any
}

func (l *upLog) addPart(n, body string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.idx = append(l.idx, n)
	l.parts = append(l.parts, body)
}

func (l *upLog) snapshot() ([]string, []string, string, int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.idx...), append([]string(nil), l.parts...), l.commit, l.finishes
}

func (l *upLog) preSnapshot() map[string]any {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make(map[string]any, len(l.preBody))
	for k, v := range l.preBody {
		out[k] = v
	}
	return out
}

// newUploadServer 起一个假夸克：/1/clouddrive/* 是 JSON 接口，/obj/<key> 是 OSS。
func newUploadServer(t *testing.T, hashQuick bool, partSize int) (*httptest.Server, *upLog) {
	t.Helper()
	log := &upLog{}
	mux := http.NewServeMux()

	writeOK := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	env := func(data, meta any) map[string]any {
		m := map[string]any{"status": 200, "code": 0, "data": data}
		if meta != nil {
			m["metadata"] = meta
		}
		return m
	}

	// ensureDir 先找同名目录：这里故意给空列表，逼它走「新建目录」分支
	mux.HandleFunc("/1/clouddrive/file/sort", func(w http.ResponseWriter, r *http.Request) {
		writeOK(w, env(map[string]any{"list": []any{}}, nil))
	})
	mux.HandleFunc("/1/clouddrive/file", func(w http.ResponseWriter, r *http.Request) {
		writeOK(w, env(map[string]any{"fid": "dir-1"}, nil))
	})
	mux.HandleFunc("/1/clouddrive/file/upload/pre", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		log.mu.Lock()
		log.preBody = body
		log.mu.Unlock()
		writeOK(w, env(map[string]any{
			"task_id":    "task-1",
			"upload_id":  "up-1",
			"obj_key":    "obj/key.epub",
			"upload_url": "oss-cn-test.aliyuncs.com",
			"fid":        "fid-new",
			"bucket":     "bucket-1",
			"callback":   map[string]any{"callbackUrl": "https://cb.example/x", "callbackBody": "body"},
			"auth_info":  "auth-info",
		}, map[string]any{"part_size": partSize}))
	})
	mux.HandleFunc("/1/clouddrive/file/update/hash", func(w http.ResponseWriter, r *http.Request) {
		writeOK(w, env(map[string]any{"finish": hashQuick}, nil))
	})
	mux.HandleFunc("/1/clouddrive/file/upload/auth", func(w http.ResponseWriter, r *http.Request) {
		writeOK(w, env(map[string]any{"auth_key": "oss-key"}, nil))
	})
	mux.HandleFunc("/1/clouddrive/file/upload/finish", func(w http.ResponseWriter, r *http.Request) {
		log.mu.Lock()
		log.finishes++
		log.mu.Unlock()
		writeOK(w, env(map[string]any{}, nil))
	})

	// OSS：PUT 收分片，POST 收合并，两个共用 /obj/key.epub
	mux.HandleFunc("/obj/key.epub", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPut:
			if got := r.Header.Get("Authorization"); got != "oss-key" {
				t.Errorf("分片没带 OSS 签名，Authorization=%q", got)
			}
			body, _ := io.ReadAll(r.Body)
			log.addPart(r.URL.Query().Get("partNumber"), string(body))
			w.Header().Set("ETag", fmt.Sprintf("etag-%s", r.URL.Query().Get("partNumber")))
			w.WriteHeader(http.StatusOK)
		case http.MethodPost:
			body, _ := io.ReadAll(r.Body)
			log.mu.Lock()
			log.commit = string(body)
			log.mu.Unlock()
			if r.Header.Get("Content-MD5") == "" {
				t.Errorf("合并请求缺 Content-MD5")
			}
			w.WriteHeader(http.StatusOK)
		}
	})

	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, log
}

func newTestQuark(srv *httptest.Server) *quark {
	q := newQuark("")
	q.base = srv.URL
	q.ossBase = srv.URL
	return q
}

func TestUploadChunksAndCommit(t *testing.T) {
	srv, log := newUploadServer(t, false, 4)
	q := newTestQuark(srv)

	var lastProgress int
	res, err := q.Upload(context.Background(), UploadRequest{
		Name:  "诡秘之主.epub",
		Mime:  "application/epub+zip",
		Size:  10,
		Src:   strings.NewReader("0123456789"),
		ToDir: "LookSaver",
		Progress: func(p int) {
			lastProgress = p
		},
	})
	if err != nil {
		t.Fatalf("上传失败：%v", err)
	}
	if res.Quick {
		t.Fatal("没命中秒传却报了 Quick")
	}
	if res.Size != 10 || res.FID != "fid-new" {
		t.Fatalf("结果不对：%+v", res)
	}

	idx, bodies, commit, finishes := log.snapshot()
	if len(idx) != 3 {
		t.Fatalf("10 字节按 4 字节切应该 3 片，实际 %d 片：%v", len(idx), idx)
	}
	if idx[0] != "1" || idx[1] != "2" || idx[2] != "3" {
		t.Fatalf("partNumber 不连续：%v", idx)
	}
	if bodies[0] != "0123" || bodies[1] != "4567" || bodies[2] != "89" {
		t.Fatalf("分片内容不对：%q", bodies)
	}
	for _, want := range []string{"1", "2", "3"} {
		if !strings.Contains(commit, "<PartNumber>"+want+"</PartNumber>") {
			t.Fatalf("合并 XML 少了第 %s 片：%s", want, commit)
		}
		if !strings.Contains(commit, "<ETag>etag-"+want+"</ETag>") {
			t.Fatalf("合并 XML 的 ETag 对不上：%s", commit)
		}
	}
	if finishes != 1 {
		t.Fatalf("没落账（upload/finish 调了 %d 次）", finishes)
	}
	if lastProgress != 100 {
		t.Fatalf("进度最后应该是 100，实际 %d", lastProgress)
	}

	// pre 的入参也要对：目录用 fid、大小是字节、mime 原样带上
	pre := log.preSnapshot()
	if pre["pdir_fid"] != "dir-1" {
		t.Fatalf("pre 没把目录 fid 带上：%v", pre)
	}
	if pre["file_name"] != "诡秘之主.epub" {
		t.Fatalf("pre 文件名不对：%v", pre["file_name"])
	}
	if pre["format_type"] != "application/epub+zip" {
		t.Fatalf("pre mime 不对：%v", pre["format_type"])
	}
}

func TestUploadQuickHitSkipsParts(t *testing.T) {
	srv, log := newUploadServer(t, true, 4)
	q := newTestQuark(srv)

	res, err := q.Upload(context.Background(), UploadRequest{
		Name: "书.txt", Mime: "text/plain", Size: 3,
		Src: strings.NewReader("abc"), ToDir: "LookSaver",
	})
	if err != nil {
		t.Fatalf("秒传失败：%v", err)
	}
	if !res.Quick {
		t.Fatal("hash 说 finish=true，应该报秒传")
	}
	idx, _, _, finishes := log.snapshot()
	if len(idx) != 0 {
		t.Fatalf("秒传还传了分片：%v", idx)
	}
	if finishes != 1 {
		t.Fatalf("秒传也要落账，实际 finish=%d", finishes)
	}
}

func TestUploadRejectsEmptyFile(t *testing.T) {
	srv, _ := newUploadServer(t, false, 4)
	q := newTestQuark(srv)

	_, err := q.Upload(context.Background(), UploadRequest{Name: "a.txt", Size: 0, Src: strings.NewReader("")})
	if err == nil {
		t.Fatal("空文件应该直接报错")
	}
	var de *Error
	if !asDriveErr(err, &de) || de.Code != CodeUnknown {
		t.Fatalf("空文件错误码不对：%v", err)
	}
	if !strings.Contains(err.Error(), "空") {
		t.Fatalf("错误文案没说清原因：%v", err)
	}
}

// asDriveErr 等价于 errors.As，写成小工具是因为测试里要判断具体 Code。
func asDriveErr(err error, target **Error) bool {
	de, ok := err.(*Error)
	if ok {
		*target = de
	}
	return ok
}
