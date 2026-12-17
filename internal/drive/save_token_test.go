package drive

// 转存令牌的协议测试。
//
// 真机上的故障是这样的：preview 能列出分享内容，一 save 就回 403 +
// code 41020「转存文件token校验异常」，而当时提示写的是「Cookie 已失效」。
// 根因是 Save 里又换了一次 stoken —— share_fid_token 跟换 token 的那次
// 会话绑定。这个测试把「只换一次 token、save 复用它」钉死。

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
)

type saveLog struct {
	mu        sync.Mutex
	tokenHits int
	detailSt  string
	saveBody  map[string]any
}

func newSaveServer(t *testing.T) (*httptest.Server, *saveLog) {
	t.Helper()
	log := &saveLog{}
	mux := http.NewServeMux()
	writeOK := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	env := func(data any) map[string]any {
		return map[string]any{"status": 200, "code": 0, "data": data}
	}

	mux.HandleFunc("/1/clouddrive/share/sharepage/token", func(w http.ResponseWriter, r *http.Request) {
		log.mu.Lock()
		log.tokenHits++
		n := log.tokenHits
		log.mu.Unlock()
		// 第二次换出来的令牌故意不同：旧实现会拿它去 save，于是对不上
		writeOK(w, env(map[string]any{"stoken": "st-" + strconv.Itoa(n)}))
	})

	mux.HandleFunc("/1/clouddrive/share/sharepage/detail", func(w http.ResponseWriter, r *http.Request) {
		log.mu.Lock()
		log.detailSt = r.URL.Query().Get("stoken")
		log.mu.Unlock()
		writeOK(w, env(map[string]any{
			"title": "测试分享",
			"total": 1,
			"list": []map[string]any{
				{"fid": "fid-1", "share_fid_token": "itok-1", "file_name": "书.epub", "dir": false, "size": 8 << 20},
			},
		}))
	})

	mux.HandleFunc("/1/clouddrive/share/sharepage/save", func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		log.mu.Lock()
		log.saveBody = body
		log.mu.Unlock()
		writeOK(w, env(map[string]any{"task_id": ""}))
	})

	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, log
}

func TestSaveReusesShareStoken(t *testing.T) {
	srv, log := newSaveServer(t)
	q := newQuark("kps=x")
	q.base = srv.URL

	saved, err := q.Save(context.Background(), "https://pan.quark.cn/s/abcdef123456", "", "", []string{"fid-1"})
	if err != nil {
		t.Fatalf("转存失败：%v", err)
	}
	if saved != 1 {
		t.Fatalf("应保存 1 个条目，实际 %d", saved)
	}

	log.mu.Lock()
	defer log.mu.Unlock()
	if log.tokenHits != 1 {
		t.Fatalf("换分享令牌应只调一次，实际 %d 次（多换一次就会 41020）", log.tokenHits)
	}
	if log.detailSt != "st-1" {
		t.Fatalf("detail 应该用第一次换来的令牌，实际 %q", log.detailSt)
	}
	if got := log.saveBody["stoken"]; got != "st-1" {
		t.Fatalf("save 必须复用 detail 那次令牌 st-1，实际 %v", got)
	}
	if got := log.saveBody["pwd_id"]; got != "abcdef123456" {
		t.Fatalf("save 的 pwd_id 不对：%v", got)
	}
	toks, _ := log.saveBody["fid_token_list"].([]any)
	if len(toks) != 1 || toks[0] != "itok-1" {
		t.Fatalf("fid_token_list 应是 detail 返回的 share_fid_token，实际 %v", toks)
	}
}

func TestSaveMapsTokenCheckToReadableError(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/1/clouddrive/share/sharepage/token", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"status": 200, "code": 0, "data": map[string]any{"stoken": "st-1"}})
	})
	mux.HandleFunc("/1/clouddrive/share/sharepage/detail", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"status": 200, "code": 0, "data": map[string]any{
			"total": 1,
			"list": []map[string]any{
				{"fid": "fid-1", "share_fid_token": "itok-1", "file_name": "书.epub"},
			},
		}})
	})
	mux.HandleFunc("/1/clouddrive/share/sharepage/save", func(w http.ResponseWriter, r *http.Request) {
		// 真机遇到的原始响应：403 + 41020
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status": 403, "code": 41020, "message": "转存文件token校验异常[bad-fid token校验异常]",
		})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	q := newQuark("kps=x")
	q.base = srv.URL
	_, err := q.Save(context.Background(), "https://pan.quark.cn/s/abcdef123456", "", "", []string{"fid-1"})
	if err == nil {
		t.Fatal("403 / 41020 应该报错")
	}
	var de *Error
	if !errors.As(err, &de) {
		t.Fatalf("错误类型不对：%v", err)
	}
	if de.Code == CodeCookieExpired {
		t.Fatalf("403 是业务拒绝，不该翻成 Cookie 失效：%v", err)
	}
	if !strings.Contains(err.Error(), "令牌校验") {
		t.Fatalf("提示里应说清是令牌校验失败，实际 %q", err.Error())
	}
}
