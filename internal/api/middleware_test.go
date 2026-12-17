package api

import "testing"

// 高频且没信息量的路径不该进日志，真正的 API 必须保留。
func TestQuietPath(t *testing.T) {
	quiet := []string{"/healthz", "/", "/index.html", "/favicon.ico",
		"/assets/index-C1QL0CQ_.js", "/assets/index-abc.css", "/logo.png", "/x.woff2"}
	for _, p := range quiet {
		if !quietPath(p) {
			t.Errorf("%s 应该被静音", p)
		}
	}
	loud := []string{"/api/v1/search", "/api/v1/tg/sync", "/api/v1/sources/probe"}
	for _, p := range loud {
		if quietPath(p) {
			t.Errorf("%s 不该被静音", p)
		}
	}
}
