//go:build windows

package config

import (
	"strings"

	"golang.org/x/sys/windows/registry"
)

// systemProxy 读 Windows「Internet 选项」里的代理设置。
//
// 为什么需要它：Clash / V2Ray 这类工具默认只改系统代理（WinINET），
// Go 进程不会自动走它，于是抓 t.me 就变成直连超时。
// 这里把系统代理读出来当默认值，用户开着代理就不用再配环境变量。
func systemProxy() string {
	k, err := registry.OpenKey(registry.CURRENT_USER,
		`Software\Microsoft\Windows\CurrentVersion\Internet Settings`, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer k.Close()

	if v, _, err := k.GetIntegerValue("ProxyEnable"); err != nil || v == 0 {
		return ""
	}
	raw, _, err := k.GetStringValue("ProxyServer")
	if err != nil {
		return ""
	}
	return normalizeProxy(raw)
}

// normalizeProxy 处理两种写法：
//
//	127.0.0.1:7897
//	http=127.0.0.1:7897;https=127.0.0.1:7897
func normalizeProxy(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if strings.Contains(raw, "=") {
		pick := ""
		for _, part := range strings.Split(raw, ";") {
			kv := strings.SplitN(part, "=", 2)
			if len(kv) != 2 {
				continue
			}
			scheme := strings.ToLower(strings.TrimSpace(kv[0]))
			host := strings.TrimSpace(kv[1])
			if host == "" {
				continue
			}
			if scheme == "https" {
				pick = host
				break
			}
			if scheme == "http" && pick == "" {
				pick = host
			}
		}
		raw = pick
		if raw == "" {
			return ""
		}
	}
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	return raw
}