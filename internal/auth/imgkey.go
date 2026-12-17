package auth

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"
	"time"
)

// 封面代理用的短期凭证。
//
// 背景：<img src> 带不了 Authorization 头，前端只能把令牌拼进查询串。
// 早期直接拼 access token——那是一个 15 分钟有效、能调所有接口的完整令牌，
// 一旦进了反向代理日志、浏览器扩展记录或截图，等于交账号。而且 access token
// 每分钟都在轮换，图片 URL 也跟着变，浏览器缓存命中率极低。
//
// 现在换成"只够看图的钥匙"：绑定用户 id + 明确过期时间，用服务端密钥做 HMAC。
// 泄漏了也只能拿它取图（取图本身还有 SSRF 白名单和 3MB 上限），
// 而且 URL 在有效期内稳定，缓存能真正生效。
const imgKeyTTL = 7 * 24 * time.Hour

func imgKeyBody(uid int64, exp time.Time) string {
	return strconv.FormatInt(uid, 10) + "." + strconv.FormatInt(exp.Unix(), 10)
}

func imgKeyMAC(secret, body string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("imgkey:" + body))
	return hex.EncodeToString(mac.Sum(nil))[:32]
}

// SignImgKey 给某个用户签一张 7 天有效的看图凭证。
func SignImgKey(secret string, uid int64) (string, time.Time) {
	exp := time.Now().Add(imgKeyTTL)
	body := imgKeyBody(uid, exp)
	return body + "." + imgKeyMAC(secret, body), exp
}

// VerifyImgKey 只校验签名与过期，不查库：这是高频路径，不该每张封面打一次 SQL。
func VerifyImgKey(secret, key string) bool {
	parts := strings.Split(key, ".")
	if len(parts) != 3 {
		return false
	}
	uid, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || uid <= 0 {
		return false
	}
	exp, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || time.Now().Unix() > exp {
		return false
	}
	body := parts[0] + "." + parts[1]
	return hmac.Equal([]byte(parts[2]), []byte(imgKeyMAC(secret, body)))
}
