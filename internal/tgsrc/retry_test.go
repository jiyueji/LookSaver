package tgsrc

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// 500 之后重试一次就成功：这是「同步偶尔失败」最常见的那种抖动。
func TestFetchPageRetriesOn5xx(t *testing.T) {
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&hits, 1) == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte(fixturePage))
	}))
	defer srv.Close()

	c, _ := Client("", 5*time.Second)
	p, err := FetchPage(context.Background(), c, srv.URL, "bookworm", 0)
	if err != nil {
		t.Fatalf("第二次应该成功，实际 %v", err)
	}
	if len(p.Posts) == 0 {
		t.Fatal("重试成功后应该解析出帖子")
	}
	if got := atomic.LoadInt32(&hits); got != 2 {
		t.Fatalf("应该请求两次，实际 %d 次", got)
	}
}

// 404 是结论（频道不存在），不该白试三次。
func TestFetchPageDoesNotRetry404(t *testing.T) {
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		http.NotFound(w, r)
	}))
	defer srv.Close()

	c, _ := Client("", 5*time.Second)
	if _, err := FetchPage(context.Background(), c, srv.URL, "nope", 0); err == nil {
		t.Fatal("404 应该报错")
	}
	if got := atomic.LoadInt32(&hits); got != 1 {
		t.Fatalf("404 不该重试，实际请求 %d 次", got)
	}
}

// 代理是每次建连前现问的：这里用一个「一开始没有、后来才有」的取值函数，
// 确认第二个请求真的走了新地址。用 httptest 当代理，要求它看到绝对 URL。
func TestClientFuncAsksProxyEveryRequest(t *testing.T) {
	var proxied int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&proxied, 1)
		_, _ = w.Write([]byte(fixturePage))
	}))
	defer proxy.Close()

	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(fixturePage))
	}))
	defer target.Close()

	var addr atomic.Value
	addr.Store("")
	c, err := ClientFunc(func() string {
		s, _ := addr.Load().(string)
		return s
	}, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := FetchPage(context.Background(), c, target.URL, "bookworm", 0); err != nil {
		t.Fatal(err)
	}
	// 现在「用户开了代理」：同一个客户端，下一次请求必须走代理
	addr.Store(proxy.URL)
	if _, err := FetchPage(context.Background(), c, target.URL, "bookworm", 0); err != nil {
		t.Fatal(err)
	}
	if atomic.LoadInt32(&proxied) == 0 {
		t.Fatal("开了代理之后，请求应该走代理")
	}
}
