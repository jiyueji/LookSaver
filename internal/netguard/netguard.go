// Package netguard 挡住「书源把服务器当跳板」这类 SSRF。
//
// 为什么不在解析 URL 时查一遍域名了就完事：那只挡得住直接写 127.0.0.1 的，
// 挡不住 DNS rebinding（域名先解析成公网、拨号时变成内网），也挡不住
// 302 跳到内网。这里把判断放到拨号那一刻（Dialer.Control）：每次建连、
// 包括每一次重定向后的建连，都要过一遍，检查的是真实 IP，不是 URL 文本。
//
// 默认拦截：回环、RFC1918、IPv6 ULA、链路本地、CGNAT（100.64/10）、未指定地址。
// 自托管用户如果真想抓自己局域网里的书源，用 LOOKSAVER_ALLOW_PRIVATE_SOURCES=true 关掉。
package netguard

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"syscall"
	"time"
)

// Guard 是可复用的连接守卫。nil 值表示「不限制」，方便测试与老代码继续用。
type Guard struct {
	allowPrivate bool
}

// New 造一个守卫。allowPrivate 为 true 时等于不拦（自托管用户自己选）。
func New(allowPrivate bool) *Guard {
	return &Guard{allowPrivate: allowPrivate}
}

// AllowsPrivate 给上层判断用（比如 UI 上提示「内网源被拦」而不是「站点挂了」）。
func (g *Guard) AllowsPrivate() bool {
	return g == nil || g.allowPrivate
}

// Control 是 net.Dialer 的拨号前回调：address 已经解析成 ip:port，
// 这里拿到的就是真要连的地址，DNS rebinding 骗不过它。
func (g *Guard) Control(network, address string, _ syscall.RawConn) error {
	if g.AllowsPrivate() {
		return nil
	}
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		host = address
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		// 拨号阶段理论上只会拿到 IP；拿不到就不在这里下结论，交给连接本身失败
		return nil
	}
	if blocked(addr) {
		return fmt.Errorf("目标 %s 是内网/保留地址，已拦截（确需抓内网请设 LOOKSAVER_ALLOW_PRIVATE_SOURCES=true）", address)
	}
	return nil
}

// blocked 判断一个地址是否属于禁止访问的段。
func blocked(addr netip.Addr) bool {
	addr = addr.Unmap()
	if !addr.IsValid() {
		return false
	}
	if addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() || addr.IsUnspecified() {
		return true
	}
	if addr.Is4() {
		v4 := addr.As4()
		// 100.64.0.0/10：运营商级 NAT 段，常常就是内网网关
		if v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127 {
			return true
		}
		// 0.0.0.0/8：历史保留段，出现基本意味着配置写错了
		if v4[0] == 0 {
			return true
		}
	}
	return false
}

// DialContext 带守卫的拨号器，直接塞进 http.Transport。
func (g *Guard) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	d := &net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 15 * time.Second,
		Control:   g.Control,
	}
	return d.DialContext(ctx, network, address)
}

// Transport 造一个带守卫的 Transport。insecureTLS 只给书源抓取用
// （书源站点普遍用自签或过期证书），别拿去抓别的东西。
func (g *Guard) Transport(insecureTLS bool, maxIdle int) *http.Transport {
	if maxIdle <= 0 {
		maxIdle = 32
	}
	tr := &http.Transport{
		DialContext:           g.DialContext,
		MaxIdleConns:          maxIdle,
		MaxIdleConnsPerHost:   4,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: 12 * time.Second,
	}
	if insecureTLS {
		tr.TLSClientConfig = insecureTLSConfig()
	}
	return tr
}

// insecureTLSConfig 只在书源抓取里用：书源站点大量使用自签或过期证书，
// Legado 生态同样不校验，这里只读公开页面、不涉及凭据。
func insecureTLSConfig() *tls.Config {
	return &tls.Config{InsecureSkipVerify: true} //nolint:gosec // 见上
}
