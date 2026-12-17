package auth

import (
	"errors"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

var ErrInvalidToken = errors.New("token 无效或已过期")

type Claims struct {
	UserID   int64  `json:"uid"`
	Username string `json:"username"`
	Role     string `json:"role"`
	// Ver 是账号的令牌版本号。改密 / 停用 / 登出会让它 +1，拿旧版本号的 refresh 就不能续期了。
	Ver int64 `json:"ver,omitempty"`
	// access / refresh，空值按 access 处理（兼容升级前的旧令牌）
	TokenTyp string `json:"typ,omitempty"`
	jwt.RegisteredClaims
}

const AccessTTL = 15 * time.Minute

// RefreshTTL 是刷新令牌的寿命：15 分钟的 access 太短，用户读半小时书就被踢出去，
// 加个长令牌让前端静默续期，比把 access 拉长到一天更安全。
const RefreshTTL = 7 * 24 * time.Hour

// refreshMarker 写进 claims 的 typ 字段，防止拿 refresh 当 access 用（或反之）。
const (
	typAccess  = "access"
	typRefresh = "refresh"
)

func IssueAccessToken(secret string, uid int64, username, role string, ver int64) (string, time.Time, error) {
	return issue(secret, uid, username, role, ver, typAccess, AccessTTL)
}

func IssueRefreshToken(secret string, uid int64, username, role string, ver int64) (string, time.Time, error) {
	return issue(secret, uid, username, role, ver, typRefresh, RefreshTTL)
}

func issue(secret string, uid int64, username, role string, ver int64, typ string, ttl time.Duration) (string, time.Time, error) {
	expires := time.Now().Add(ttl)
	claims := Claims{
		UserID:   uid,
		Username: username,
		Role:     role,
		Ver:      ver,
		TokenTyp: typ,
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   username,
			IssuedAt:  jwt.NewNumericDate(time.Now()),
			ExpiresAt: jwt.NewNumericDate(expires),
			Issuer:    "looksaver",
		},
	}
	tok := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	signed, err := tok.SignedString([]byte(secret))
	if err != nil {
		return "", time.Time{}, err
	}
	return signed, expires, nil
}

func ParseAccessToken(secret, raw string) (*Claims, error) {
	claims, err := parse(secret, raw)
	if err != nil {
		return nil, err
	}
	// 老令牌没有 typ 字段，按 access 处理，别让已登录的人被升级踢掉
	if claims.TokenTyp != "" && claims.TokenTyp != typAccess {
		return nil, ErrInvalidToken
	}
	return claims, nil
}

// ParseRefreshToken 只认 refresh：拿 access 来续期等于绕过续期设计。
func ParseRefreshToken(secret, raw string) (*Claims, error) {
	claims, err := parse(secret, raw)
	if err != nil {
		return nil, err
	}
	if claims.TokenTyp != typRefresh {
		return nil, ErrInvalidToken
	}
	return claims, nil
}

func parse(secret, raw string) (*Claims, error) {
	claims := &Claims{}
	tok, err := jwt.ParseWithClaims(raw, claims, func(t *jwt.Token) (any, error) {
		if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, ErrInvalidToken
		}
		return []byte(secret), nil
	}, jwt.WithIssuer("looksaver"), jwt.WithExpirationRequired())
	if err != nil || !tok.Valid {
		return nil, ErrInvalidToken
	}
	return claims, nil
}
