package auth

import "testing"

const testSecret = "0123456789abcdef0123456789abcdef"

func TestIssueAndParseAccessToken(t *testing.T) {
	token, expires, err := IssueAccessToken(testSecret, 42, "admin", "admin", 0)
	if err != nil {
		t.Fatalf("IssueAccessToken: %v", err)
	}
	if token == "" || expires.IsZero() {
		t.Fatal("签发结果不完整")
	}

	claims, err := ParseAccessToken(testSecret, token)
	if err != nil {
		t.Fatalf("ParseAccessToken: %v", err)
	}
	if claims.UserID != 42 || claims.Username != "admin" || claims.Role != "admin" {
		t.Fatalf("claims 不匹配: %+v", claims)
	}
}

func TestParseRejectsTamperedToken(t *testing.T) {
	token, _, err := IssueAccessToken(testSecret, 1, "u", "user", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParseAccessToken(testSecret, token+"x"); err == nil {
		t.Fatal("被篡改的 token 不应通过")
	}
}

func TestParseRejectsWrongSecret(t *testing.T) {
	token, _, err := IssueAccessToken(testSecret, 1, "u", "user", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParseAccessToken("ffffffffffffffffffffffffffffffff", token); err == nil {
		t.Fatal("其他密钥签发的 token 不应通过")
	}
}
