package api

// 远程导入书源的 SSRF 边界。
// 书源是用户导入的，源里完全可以写一个 http://10.0.0.5:8080/ 的地址，
// 服务端要是照抓不误，就等于把内网暴露给任何能导源的人。

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jiyueji/LookSaver/internal/netguard"
)

func TestFetchRemoteSourceRejectsBadScheme(t *testing.T) {
	s := &Server{netGuard: netguard.New(false)}
	for _, raw := range []string{"file:///etc/passwd", "ftp://example.com/a.json", "javascript:alert(1)"} {
		if _, err := s.fetchRemoteSource(raw); err == nil {
			t.Fatalf("%s 应该被拒", raw)
		}
	}
}

func TestFetchRemoteSourceBlocksLoopback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[{"bookSourceName":"偷跑进来的源"}]`))
	}))
	defer srv.Close()

	s := &Server{netGuard: netguard.New(false)}
	body, err := s.fetchRemoteSource(srv.URL)
	if err == nil {
		t.Fatalf("回环地址不该被放行，拿到了 %d 字节", len(body))
	}
	if !strings.Contains(err.Error(), "内网") {
		t.Fatalf("错误里应该说明是内网地址，实际：%v", err)
	}
}

func TestFetchRemoteSourceAllowsLoopbackWhenOptedIn(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[{"bookSourceName":"本地自建源"}]`))
	}))
	defer srv.Close()

	s := &Server{netGuard: netguard.New(true)}
	body, err := s.fetchRemoteSource(srv.URL)
	if err != nil {
		t.Fatalf("显式允许内网时应该能拉到：%v", err)
	}
	if !strings.Contains(string(body), "本地自建源") {
		t.Fatalf("内容不对：%s", body)
	}
}
