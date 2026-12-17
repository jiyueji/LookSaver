package probe

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jiyueji/LookSaver/internal/netguard"
)

func TestRunClassifiesStatus(t *testing.T) {
	okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer okSrv.Close()

	notFoundSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer notFoundSrv.Close()

	limitedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer limitedSrv.Close()

	res := Run(context.Background(), []Target{
		{ID: 1, URL: okSrv.URL},
		{ID: 2, URL: notFoundSrv.URL},
		{ID: 3, URL: limitedSrv.URL},
		{ID: 4, URL: "http://127.0.0.1:9/"},
	}, 4, 3*time.Second, netguard.New(true))

	if len(res) != 4 {
		t.Fatalf("应该返回 4 条结论，实际 %d", len(res))
	}
	byID := map[int64]string{}
	for _, r := range res {
		byID[r.ID] = r.Status
	}
	if byID[1] != StatusOK {
		t.Errorf("200 应为 ok，实际 %s", byID[1])
	}
	if byID[2] != StatusNotFound {
		t.Errorf("404 应为 notfound，实际 %s", byID[2])
	}
	if byID[3] != StatusLimited {
		t.Errorf("429 应为 limited，实际 %s", byID[3])
	}
	if byID[4] != StatusUnreachable && byID[4] != StatusTimeout {
		t.Errorf("关掉的端口应为 unreachable/timeout，实际 %s", byID[4])
	}
}

// 探测也必须过 SSRF 守卫：书源地址是用户填的，不能拿服务器去探内网。
func TestRunBlocksPrivateWhenGuarded(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	res := Run(context.Background(), []Target{{ID: 7, URL: srv.URL}}, 1, 2*time.Second, netguard.New(false))
	if len(res) != 1 {
		t.Fatalf("应该返回 1 条结论，实际 %d", len(res))
	}
	if res[0].Status == StatusOK {
		t.Fatalf("回环地址不该探通")
	}
	if !strings.Contains(res[0].Detail, "内网") {
		t.Fatalf("结论里应说明是内网地址，实际 %q", res[0].Detail)
	}
}

func TestRunRespectsContextCancel(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(200 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	start := time.Now()
	Run(ctx, []Target{{ID: 1, URL: srv.URL}, {ID: 2, URL: srv.URL}}, 2, time.Second, nil)
	if elapsed := time.Since(start); elapsed > 300*time.Millisecond {
		t.Fatalf("已经取消的 context 应立即返回，实际耗时 %v", elapsed)
	}
}
