package drive

// cookie 落库前必须加密：数据库文件一旦泄露（备份、镜像、误传 git），
// 明文 cookie 等于把用户的网盘交出去。这里用 AES-256-GCM，
// 密钥由 LOOKSAVER_SECRET 派生，不额外引入配置项。

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"io"
)

func sealKey(secret string) []byte {
	sum := sha256.Sum256([]byte("looksaver/drive-cookie/" + secret))
	return sum[:]
}

// Seal 加密 cookie。
func Seal(secret, plain string) ([]byte, error) {
	block, err := aes.NewCipher(sealKey(secret))
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, err
	}
	return gcm.Seal(nonce, nonce, []byte(plain), nil), nil
}

// Open 解密 cookie。换过 LOOKSAVER_SECRET 之后解不开是预期行为：
// 此时应该提示用户重新绑定，而不是崩掉整个接口。
func Open(secret string, blob []byte) (string, error) {
	if len(blob) == 0 {
		return "", errors.New("cookie 为空")
	}
	block, err := aes.NewCipher(sealKey(secret))
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	ns := gcm.NonceSize()
	if len(blob) < ns {
		return "", errors.New("cookie 数据损坏")
	}
	plain, err := gcm.Open(nil, blob[:ns], blob[ns:], nil)
	if err != nil {
		return "", errors.New("cookie 解不开，可能换过 LOOKSAVER_SECRET，请重新绑定")
	}
	return string(plain), nil
}
