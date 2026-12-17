// Package drive 是网盘适配层。
//
// 现在做两件事：把「一条分享链接」变成「自己账号里的目录」（Check/Share/Save），
// 把「本地一个文件」推到「自己账号里的目录」（Upload）。
// 不做列举和删除：每家网盘差异太大，产品上暂时也用不到，少一个能力就少一份长期维护。
package drive

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/url"
	"strings"
)

// Info 是账号体检结果：昵称、已用/总容量、会员类型。
type Info struct {
	Nickname string
	Used     int64
	Total    int64
	Member   string // NORMAL / SUPER_VIP / ...
}

// Item 是分享里的一个条目。
type Item struct {
	FID   string // 文件 fid
	Token string // share_fid_token，保存时必须一起带上
	Name  string
	Dir   bool
	Size  int64
}

// Share 是一次分享解析的结果。
type Share struct {
	PwdID string
	Title string
	Items []Item
	Total int
	// Stoken 是解析这次分享时换来的临时令牌。
	// 关键：save 时必须用它，而不是重新换一个——夸克的 share_fid_token
	// 与换 token 的那次会话绑定，Save 里另换一个 stoken 就会「token 校验异常」(41020)。
	Stoken string
}

// DirEntry 是网盘里的一个目录，用来给前端做「选目录」。
type DirEntry struct {
	Name string `json:"name"`
	FID  string `json:"fid"`
}

// Provider 是一个网盘账号的句柄。实现要保证：所有方法都可能返回带 Code 的 *Error。
type Provider interface {
	Type() string
	Check(ctx context.Context) (Info, error)
	Share(ctx context.Context, shareURL, passcode string) (Share, error)
	// Save 把 fids 保存到 toDir（空字符串代表网盘根目录），返回实际保存的条目数。
	// toDir 支持多级路径，如 LookSaver/诡秘之主，中间缺的目录由实现负责创建。
	Save(ctx context.Context, shareURL, passcode, toDir string, fids []string) (int, error)
	// Upload 把本地文件推到 toDir（空字符串代表网盘根目录）。
	Upload(ctx context.Context, req UploadRequest) (UploadResult, error)
	// ListDirs 列出 path 下的子目录，path 为空代表根目录。
	// 路径不存在时返回 CodeDirNotFound —— 前端据此提示「会新建」，不是错误弹窗。
	ListDirs(ctx context.Context, path string) ([]DirEntry, error)
}

// UploadRequest 是一次上传的入参。Src 必须是可 Seek 的：要先算 md5+sha1 换秒传，
// 算完还得从头发一遍，用不可回退的 Reader 会把自己逼进「先落临时文件」的坑里。
type UploadRequest struct {
	Name     string
	Mime     string
	Size     int64
	Src      io.ReadSeeker
	ToDir    string
	Progress func(percent int) // 可选，0-100
}

// UploadResult 是上传结果。Quick 为 true 表示命中秒传（服务端已有同 md5 文件，
// 一个字节都没传上去），前端该说「秒传」而不是「上传成功」。
type UploadResult struct {
	FID   string
	Name  string
	Size  int64
	Dir   string
	Quick bool
}

// Error 带机器可读的 Code，前端据此给不同的引导文案，而不是一律「失败」。
type Error struct {
	Code string
	Msg  string
}

func (e *Error) Error() string { return e.Msg }

func errf(code, format string, args ...any) *Error {
	return &Error{Code: code, Msg: fmt.Sprintf(format, args...)}
}

// 常见错误码
const (
	CodeCookieExpired  = "COOKIE_EXPIRED"
	CodePasscodeNeeded = "PASSCODE_REQUIRED"
	CodeShareInvalid   = "SHARE_INVALID"
	CodeRateLimited    = "RATE_LIMITED"
	CodeNetwork        = "NETWORK"
	CodeNotSupported   = "NOT_SUPPORTED"
	CodeQuotaExceeded  = "QUOTA_EXCEEDED"
	CodeDirNotFound    = "DIR_NOT_FOUND"
	CodeUnknown        = "UNKNOWN"
)

// Options 是构造 provider 的开关。
type Options struct {
	// Mock 为 true 时用假网盘（本地跑通全链路、跑测试用），不会访问任何外网。
	Mock bool
}

// New 按网盘类型造一个 provider。cookie 是解密后的明文，只在内存里活这一次请求。
func New(driveType, cookie string, opts Options) (Provider, error) {
	switch strings.ToLower(strings.TrimSpace(driveType)) {
	case "quark":
		if opts.Mock {
			return newMock("quark"), nil
		}
		return newQuark(cookie), nil
	case "baidu":
		if opts.Mock {
			return newMock("baidu"), nil
		}
		return newBaidu(cookie), nil
	case "115":
		if opts.Mock {
			return newMock("115"), nil
		}
		return new115(cookie), nil
	case "mock":
		return newMock("mock"), nil
	default:
		return nil, errf(CodeNotSupported, "暂不支持 %s，目前有夸克、百度、115", driveType)
	}
}

// CookieHint 说清每种网盘该复制哪些 cookie：只说「粘贴 Cookie」，
// 用户贴一条只有 kps= 的值过来，体检会失败得很莫名其妙。
func CookieHint(driveType string) string {
	switch strings.ToLower(strings.TrimSpace(driveType)) {
	case "baidu":
		return "百度网盘网页版的 Cookie（至少要有 BDUSS 和 STOKEN）"
	case "115":
		return "115 网页版的 Cookie（至少要有 UID、CID、SEID、KID）"
	case "mock":
		return "任意字符串（模拟盘不看 Cookie）"
	default:
		return "夸克网页版的 Cookie"
	}
}

// PwdID 从分享链接里抠出夸克的 pwd_id：https://pan.quark.cn/s/1a2b3c → 1a2b3c
// 也接受直接粘 pwd_id 本身。别的网盘的链接要明确拒掉——否则会拿着百度链接
// 去请求夸克，报一个看不懂的错误。
func PwdID(shareURL string) (string, error) {
	u := strings.TrimSpace(shareURL)
	if u == "" {
		return "", errf(CodeShareInvalid, "分享链接为空")
	}
	if !strings.Contains(u, "://") {
		if isAlnum(u) {
			return u, nil
		}
		return "", errf(CodeShareInvalid, "看不懂这个 pwd_id")
	}
	parsed, err := url.Parse(u)
	if err != nil {
		return "", errf(CodeShareInvalid, "分享链接解析失败")
	}
	host := strings.ToLower(parsed.Hostname())
	if !strings.HasSuffix(host, "quark.cn") {
		return "", errf(CodeShareInvalid, "这不是夸克的链接（%s），请换成 pan.quark.cn 的分享链接", host)
	}
	if i := strings.Index(u, "/s/"); i >= 0 {
		rest := u[i+3:]
		for _, sep := range []string{"?", "#", "/"} {
			if j := strings.Index(rest, sep); j >= 0 {
				rest = rest[:j]
			}
		}
		if rest != "" && isAlnum(rest) {
			return rest, nil
		}
	}
	return "", errf(CodeShareInvalid, "看不懂这个分享链接，夸克的应该是 https://pan.quark.cn/s/xxxx")
}

func isAlnum(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9') {
			return false
		}
	}
	return true
}

// CookieHash 只用于日志里区分「哪个 cookie 失效了」，别把 cookie 本身打到日志。
func CookieHash(cookie string) string {
	sum := sha256.Sum256([]byte(cookie))
	return hex.EncodeToString(sum[:6])
}
