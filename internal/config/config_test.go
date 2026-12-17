package config

import (
	"strings"
	"testing"
	"time"
)

const testSecret = "0123456789abcdef0123456789abcdef"

func TestParseInterval(t *testing.T) {
	t.Setenv("LOOKSAVER_SECRET", testSecret)
	t.Setenv("LOOKSAVER_TG_SYNC_INTERVAL", "6h30m")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if want := 6*time.Hour + 30*time.Minute; cfg.TGInterval != want {
		t.Fatalf("时长解析不对：%v，应为 %v", cfg.TGInterval, want)
	}
}

// 写错时长不该让服务起不来：这是个可选功能，配错了等于没配。
func TestBadIntervalFallsBackToOff(t *testing.T) {
	t.Setenv("LOOKSAVER_SECRET", testSecret)
	t.Setenv("LOOKSAVER_TG_SYNC_INTERVAL", "六小时")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("配置写错不该导致启动失败：%v", err)
	}
	if cfg.TGInterval != 0 {
		t.Fatalf("看不懂的时长应回落为关闭，实际 %v", cfg.TGInterval)
	}
}

// 密钥太短是硬错误：它决定 JWT 强度，不能像时长那样「算了」。
func TestSecretTooShortIsFatal(t *testing.T) {
	t.Setenv("LOOKSAVER_SECRET", "short")
	if _, err := Load(); err == nil {
		t.Fatal("短密钥应该报错")
	}
}

func TestDefaults(t *testing.T) {
	t.Setenv("LOOKSAVER_SECRET", testSecret)
	t.Setenv("LOOKSAVER_TG_SYNC_INTERVAL", "")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.AdminUser != "admin" || cfg.TGBase != "https://t.me" || cfg.TGInterval != 0 {
		t.Fatalf("默认值不对：%+v", cfg)
	}
}

// 代理要「现问」：显式环境变量优先，且不给地址补 scheme 也能用。
func TestProxyNowPrefersExplicitEnv(t *testing.T) {
	t.Setenv("LOOKSAVER_PROXY", "127.0.0.1:7897")
	if got := ProxyNow(); got != "http://127.0.0.1:7897" {
		t.Fatalf("应补成 http://，实际 %q", got)
	}
	cfg := &Config{TGProxy: "socks5://127.0.0.1:1080"}
	if got := cfg.TGProxyNow(); got != "socks5://127.0.0.1:1080" {
		t.Fatalf("TGProxy 显式配置应优先，实际 %q", got)
	}
	if got := (&Config{}).TGProxyNow(); !strings.Contains(got, "7897") {
		t.Fatalf("没配 TGProxy 时应跟随系统/环境代理，实际 %q", got)
	}
}
