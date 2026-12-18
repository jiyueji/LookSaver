package media

// decryptAES128 的剥填充行为：只有「最后 n 字节全部等于 n」的合法 PKCS#7
// 形状才剥；末字节碰巧落在 1..16 但形状不对的段必须原样保留——
// 采集站大量分段本来就没填，无条件剥会随机截尾花屏。

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"testing"
)

func encryptAES128ForTest(t *testing.T, plain, key, iv []byte) []byte {
	t.Helper()
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]byte, len(plain))
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(out, plain)
	return out
}

func padPKCS7(b []byte) []byte {
	n := aes.BlockSize - len(b)%aes.BlockSize
	if n == 0 {
		n = aes.BlockSize
	}
	return append(append([]byte{}, b...), bytes.Repeat([]byte{byte(n)}, n)...)
}

func TestDecryptAES128StripsValidPadding(t *testing.T) {
	key := bytes.Repeat([]byte{1}, 16)
	iv := bytes.Repeat([]byte{2}, 16)
	plain := []byte("hello lyrics") // 12 字节，会补 4 字节 0x04
	got, err := decryptAES128(encryptAES128ForTest(t, padPKCS7(plain), key, iv), key, iv)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, plain) {
		t.Fatalf("合法填充应被剥掉：got %q want %q", got, plain)
	}
}

func TestDecryptAES128KeepsUnpaddedTail(t *testing.T) {
	key := bytes.Repeat([]byte{3}, 16)
	iv := bytes.Repeat([]byte{4}, 16)
	// 恰好 32 字节（16 的倍数）且末字节是 0x05，但前面不是 0x05：
	// 不是合法填充形状，一个字节都不能剥。
	plain := append(bytes.Repeat([]byte{0x61}, 31), 0x05)
	got, err := decryptAES128(encryptAES128ForTest(t, plain, key, iv), key, iv)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, plain) {
		t.Fatalf("非合法填充不应截尾：got %d bytes want %d", len(got), len(plain))
	}
}
