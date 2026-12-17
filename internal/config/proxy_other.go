//go:build !windows

package config

// systemProxy 只在 Windows 上有意义：其它系统由 HTTP(S)_PROXY 环境变量负责，
// Go 的 http.ProxyFromEnvironment 会自己处理。
func systemProxy() string { return "" }