package config

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Config 全部来自环境变量，容器里无需配置文件。
type Config struct {
	Addr          string
	DBPath        string
	Secret        string
	AdminUser     string
	AdminPassword string
	AllowRegister bool
	LogLevel      string
	WebDir        string // 开发时从磁盘读前端；为空则用内嵌资源
	// DriveMock 打开后网盘转存走本地假实现：不连夸克、写文件到 data/mockdrive。
	// 用于跑通链路和演示，生产别开。
	DriveMock bool
	// TGBase 是 Telegram 频道预览页的根地址，默认 https://t.me。
	// 测试可以指向本地假站；镜像站也可以换。
	TGBase string
	// TGProxy 是抓 t.me 用的 HTTP 代理（如 http://127.0.0.1:7890）。
	// 墙内直连必然超时，这不是可选项，是地域前提。
	TGProxy string
	// TGInterval > 0 时服务进程自己定时抓频道（替代外部 crontab）。
	// 0 表示只在页面/CLI 手动触发。
	TGInterval time.Duration
	// AllowPrivateSources 允许书源/远程导入访问内网地址。
	// 默认 false：书源是用户导入的，别人可以往里塞 http://127.0.0.1:8080/admin 这类地址，
	// 服务端去抓就等于把内网暴露给任何能导入源的人。只有自托管抓自己局域网书源时才该打开。
	AllowPrivateSources bool
	// TrustedProxies 是可信反代网段（逗号分隔的 IP / CIDR，如 "172.17.0.0/16,127.0.0.1"）。
	// 只有直连方落在这些网段里时，登录限流才采信 X-Forwarded-For；默认空 = 只认
	// RemoteAddr。见 internal/api/limit.go 的 clientIP。
	TrustedProxies string
	// DailyExportLimit / DailyTransferLimit 是每账号每天能发起的导出、转存次数上限。
	// 0 表示不限（单机自用场景没必要设）；开给别人用（多用户/邀请注册）时
	// 三五个号一起导 10 万章的书，机器和源站都扛不住。
	DailyExportLimit   int
	DailyTransferLimit int
	// DailyMediaLimit 是每账号每天能下载多少集影音。0 表示不限。
	// 视频比书大一个量级，出口带宽和磁盘都吃紧，所以单独一个闸门。
	DailyMediaLimit int
}

const devSecret = "dev-insecure-secret-change-me-32bytes!" // 恰好 36 字节，过长度校验

// loadOrCreateSecret 读写 <数据库目录>/.secret：有就沿用，没有就生成一个 32 字节的。
// 一条密钥要同时喂给 JWT 和网盘 Cookie 加密，丢了等于所有绑定作废。
func loadOrCreateSecret(dbPath string) (string, string, error) {
	dir := filepath.Dir(dbPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", "", err
	}
	path := filepath.Join(dir, ".secret")
	if b, err := os.ReadFile(path); err == nil {
		if s := strings.TrimSpace(string(b)); len(s) >= 32 {
			return s, path, nil
		}
		// 文件存在但太短（人手工写过），重新生成会废掉旧 Cookie，这里直接报错更安全
		return "", path, fmt.Errorf("%s 里的密钥不足 32 字节，请补足或删掉让程序重新生成", path)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", path, err
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", path, err
	}
	s := hex.EncodeToString(buf)
	if err := os.WriteFile(path, []byte(s+"\n"), 0o600); err != nil {
		return "", path, err
	}
	return s, path, nil
}

func Load() (*Config, error) {
	c := &Config{
		Addr:                env("LOOKSAVER_ADDR", ":8080"),
		DBPath:              env("LOOKSAVER_DB", "./data/looksaver.db"),
		Secret:              os.Getenv("LOOKSAVER_SECRET"),
		AdminUser:           env("LOOKSAVER_ADMIN_USER", "admin"),
		AdminPassword:       os.Getenv("LOOKSAVER_ADMIN_PASSWORD"),
		AllowRegister:       envBool("LOOKSAVER_ALLOW_REGISTER", false),
		LogLevel:            env("LOOKSAVER_LOG_LEVEL", "info"),
		WebDir:              os.Getenv("LOOKSAVER_WEB_DIR"),
		DriveMock:           envBool("LOOKSAVER_DRIVE_MOCK", false),
		TGBase:              env("LOOKSAVER_TG_BASE", "https://t.me"),
		TGProxy:             os.Getenv("LOOKSAVER_TG_PROXY"),
		TGInterval:          envDuration("LOOKSAVER_TG_SYNC_INTERVAL", 0),
		AllowPrivateSources: envBool("LOOKSAVER_ALLOW_PRIVATE_SOURCES", false),
		TrustedProxies:       env("LOOKSAVER_TRUSTED_PROXIES", ""),
		DailyExportLimit:    envInt("LOOKSAVER_DAILY_EXPORT_LIMIT", 0),
		DailyTransferLimit:  envInt("LOOKSAVER_DAILY_TRANSFER_LIMIT", 0),
		DailyMediaLimit:     envInt("LOOKSAVER_DAILY_MEDIA_LIMIT", 0),
	}
	if c.Secret == "" {
		// 没设环境变量时，把密钥落在数据库同目录的 .secret 里，而不是每次随机生成：
		// 随机生成意味着进程一重启，所有网盘 Cookie 都解不开、所有 token 全失效。
		// 直接双击二进制跑的用户最容易踩这个坑。
		if s, path, err := loadOrCreateSecret(c.DBPath); err == nil {
			c.Secret = s
			slog.Info("LOOKSAVER_SECRET 未设置，已复用数据目录下的密钥文件", "path", path)
		} else {
			c.Secret = devSecret
			slog.Warn("LOOKSAVER_SECRET 未设置且密钥文件不可写，正在使用开发密钥；请勿用于生产环境", "err", err)
		}
	}
	if len(c.Secret) < 32 {
		return nil, fmt.Errorf("LOOKSAVER_SECRET 至少需要 32 字节，当前 %d", len(c.Secret))
	}
	// 没显式配 TG 代理时，跟着系统代理走：Clash 这类工具只改 WinINET，
	// Go 进程不会自动用它，不补这一步就是「明明开着代理却全部超时」。
	if strings.TrimSpace(c.TGProxy) == "" {
		if p := systemProxy(); p != "" {
			c.TGProxy = p
			slog.Info("已自动读取系统代理用于抓取 Telegram", "proxy", p)
		}
	}
	return c, nil
}

// proxyTTL 是系统代理的缓存时长。读注册表很便宜，但一次同步会发几十个请求，
// 每个都去读一遍没必要；20 秒足够跟上 Clash 开关系统代理的手速。
const proxyTTL = 20 * time.Second

var (
	proxyMu     sync.Mutex
	proxyCached string
	proxyAt     time.Time
)

// ProxyNow 返回这台机器此刻可用的代理地址（没有就是空串）。
//
// 为什么不在启动时读一次就完事：Clash / V2Ray 经常是先开程序、后开代理，
// 或者中途重载配置、换端口。启动时定格的结果就是「明明代理开着，同步却超时」，
// 而且用户完全看不出为什么。这里每次现问，并带 20 秒缓存。
func ProxyNow() string {
	if p := strings.TrimSpace(os.Getenv("LOOKSAVER_PROXY")); p != "" {
		return normalizeProxyLoose(p)
	}
	proxyMu.Lock()
	defer proxyMu.Unlock()
	if time.Since(proxyAt) < proxyTTL {
		return proxyCached
	}
	proxyCached = systemProxy()
	if proxyCached == "" {
		// Linux / macOS 和 Docker 里没有「系统代理」这个概念，只认环境变量
		for _, k := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy"} {
			if v := strings.TrimSpace(os.Getenv(k)); v != "" {
				proxyCached = normalizeProxyLoose(v)
				break
			}
		}
	}
	proxyAt = time.Now()
	return proxyCached
}

// TGProxyNow 抓 Telegram 用哪个代理：LOOKSAVER_TG_PROXY 显式指定优先，
// 否则跟系统代理走。
func (c *Config) TGProxyNow() string {
	if c != nil {
		if p := strings.TrimSpace(c.TGProxy); p != "" {
			return p
		}
	}
	return ProxyNow()
}

// normalizeProxyLoose 给没写 scheme 的地址补 http://，用户常直接填 127.0.0.1:7897。
func normalizeProxyLoose(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if strings.Contains(raw, "=") {
		return normalizeProxy(raw)
	}
	if !strings.Contains(raw, "://") {
		return "http://" + raw
	}
	return raw
}

func env(k, def string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return def
}

func envBool(k string, def bool) bool {
	v := strings.TrimSpace(os.Getenv(k))
	if v == "" {
		return def
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return def
	}
	return b
}

// envInt 读整数配置（次数上限用）。写错按 0 处理（0 = 不限），不阻塞启动。
func envInt(k string, def int) int {
	v := strings.TrimSpace(os.Getenv(k))
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		slog.Warn("整数配置看不懂，已按默认处理", "key", k, "value", v)
		return def
	}
	return n
}

// envDuration 读时长配置，写成 30m / 6h / 1h30m 都行。
// 写错不当致命错误：日志提醒一句、按默认（通常是关闭）处理，服务照常起。
func envDuration(k string, def time.Duration) time.Duration {
	v := strings.TrimSpace(os.Getenv(k))
	if v == "" {
		return def
	}
	d, err := time.ParseDuration(v)
	if err != nil || d < 0 {
		slog.Warn("时长配置看不懂，已按默认处理", "key", k, "value", v)
		return def
	}
	return d
}
