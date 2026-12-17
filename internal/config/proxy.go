package config

import "strings"

// normalizeProxy 处理 Windows 系统代理的两种写法：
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
