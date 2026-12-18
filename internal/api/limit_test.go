package api

import "testing"

func TestParseTrustedProxies(t *testing.T) {
	got := parseTrustedProxies("10.0.0.0/8, 127.0.0.1, 192.168.1.5, bogus,,")
	if len(got) != 3 {
		t.Fatalf("应解析出 3 个网段（bogus 跳过、空串忽略），got %d", len(got))
	}
	if s := got[1].String(); s != "127.0.0.1/32" {
		t.Fatalf("裸 IP 应补 /32，got %s", s)
	}
	if s := got[2].String(); s != "192.168.1.5/32" {
		t.Fatalf("got %s", s)
	}
	if parseTrustedProxies("") != nil {
		t.Fatal("空配置应返回 nil")
	}
}

func TestClientIPOnlyTrustedXFF(t *testing.T) {
	s := &Server{trustedProxies: parseTrustedProxies("10.0.0.0/8,127.0.0.1")}

	// 直连方是可信代理：采信 XFF 的最右一段（nginx 把真实客户端追加在末尾，
	// 客户端自己伪造的前缀不该被采信）
	if got := s.clientIP("10.0.0.2:5555", "fake, 1.2.3.4"); got != "1.2.3.4" {
		t.Fatalf("可信代理时应取最右一段，got %s", got)
	}
	if got := s.clientIP("10.0.0.2:5555", "1.2.3.4"); got != "1.2.3.4" {
		t.Fatalf("got %s", got)
	}
	// 直连方不在可信网段：XFF 一律无视，只认 RemoteAddr
	if got := s.clientIP("98.76.54.32:1234", "6.6.6.6"); got != "98.76.54.32" {
		t.Fatalf("不可信直连应忽略 XFF，got %s", got)
	}
	// 可信代理但没带 XFF：退回直连地址
	if got := s.clientIP("10.0.0.2:5555", ""); got != "10.0.0.2" {
		t.Fatalf("got %s", got)
	}
	// IPv6 带方括号的 RemoteAddr 也要剥干净
	if got := s.clientIP("[::1]:8080", ""); got != "::1" {
		t.Fatalf("IPv6 应剥方括号与端口，got %s", got)
	}
}
