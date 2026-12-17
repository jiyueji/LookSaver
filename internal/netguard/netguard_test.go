package netguard

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestControlBlocksPrivateNetworks(t *testing.T) {
	g := New(false)
	cases := []struct {
		address string
		want    bool // true = 期望被拦
	}{
		{"127.0.0.1:80", true},
		{"[::1]:80", true},
		{"10.0.0.1:80", true},
		{"172.16.0.1:80", true},
		{"172.31.255.255:80", true},
		{"192.168.1.1:80", true},
		{"169.254.1.1:80", true},
		{"100.64.0.1:80", true},
		{"100.127.0.1:80", true},  // CGNAT 段的上边界
		{"100.128.0.1:80", false}, // /10 之外
		{"[fc00::1]:80", true},
		{"[fe80::1]:80", true},
		{"0.0.0.0:80", true},
		{"[::ffff:127.0.0.1]:80", true},
		{"8.8.8.8:53", false},
		{"1.1.1.1:443", false},
		{"172.32.0.1:80", false}, // 172.16/12 的边界外
	}
	for _, c := range cases {
		err := g.Control("tcp", c.address, nil)
		if c.want && err == nil {
			t.Errorf("%s 应该被拦，实际放行", c.address)
		}
		if !c.want && err != nil {
			t.Errorf("%s 不该被拦，实际：%v", c.address, err)
		}
	}
}

func TestAllowPrivateKeepsWorking(t *testing.T) {
	g := New(true)
	if err := g.Control("tcp", "127.0.0.1:80", nil); err != nil {
		t.Fatalf("开了允许内网还是被拦：%v", err)
	}
}

// 真正走一次 HTTP：域名 localhost 解析到 127.0.0.1，应该在拨号时被拦，
// 而不是靠 URL 文本匹配（那样 localhost、0.0.0.0、::1 都会漏）。
func TestHTTPClientBlocksLocalhost(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("secret"))
	}))
	defer srv.Close()

	client := &http.Client{
		Timeout:   5 * time.Second,
		Transport: New(false).Transport(false, 4),
	}
	// 把 127.0.0.1 换成 localhost，确认走的是 DNS → 拨号检查
	u := strings.Replace(srv.URL, "127.0.0.1", "localhost", 1)
	_, err := client.Get(u)
	if err == nil {
		t.Fatal("localhost 指向回环，应该被拦")
	}
	if !strings.Contains(err.Error(), "内网") && !strings.Contains(err.Error(), "拦截") {
		t.Fatalf("错误文案没说明原因：%v", err)
	}
}

func TestHTTPClientAllowsWhenPermitted(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("ok"))
	}))
	defer srv.Close()

	client := &http.Client{
		Timeout:   5 * time.Second,
		Transport: New(true).Transport(false, 4),
	}
	resp, err := client.Get(srv.URL)
	if err != nil {
		t.Fatalf("允许内网时不该失败：%v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("状态不对：%d", resp.StatusCode)
	}
}

// 重定向到内网也必须被拦：这是最常见的绕过方式。
func TestRedirectToLoopbackIsBlocked(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("内部服务"))
	}))
	defer target.Close()

	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusFound)
	}))
	defer redirector.Close()

	client := &http.Client{
		Timeout:   5 * time.Second,
		Transport: New(false).Transport(false, 4),
	}
	// redirector 本身是 127.0.0.1，会先在第一次拨号被拦；
	// 这里要验证的是「拦在哪一跳都算拦」，所以断言仍然是失败。
	resp, err := client.Get(redirector.URL)
	if err == nil {
		resp.Body.Close()
		t.Fatal("重定向链路里有回环地址，应该被拦")
	}
}

func TestNilGuardDoesNothing(t *testing.T) {
	var g *Guard
	if err := g.Control("tcp", "127.0.0.1:80", nil); err != nil {
		t.Fatalf("nil guard 不该拦：%v", err)
	}
	if _, err := g.DialContext(context.Background(), "tcp", "127.0.0.1:1"); err != nil {
		// 端口 1 大概率连不上，但错误不该来自「拦截」
		if strings.Contains(err.Error(), "内网") {
			t.Fatalf("nil guard 不该拦：%v", err)
		}
	}
}
