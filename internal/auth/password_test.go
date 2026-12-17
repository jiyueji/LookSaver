package auth

import "testing"

func TestHashPasswordRoundTrip(t *testing.T) {
	const pwd = "correct horse battery staple"

	hash, err := HashPassword(pwd)
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	if hash == pwd {
		t.Fatal("哈希结果不应等于明文")
	}
	if !VerifyPassword(pwd, hash) {
		t.Fatal("正确口令校验失败")
	}
	if VerifyPassword("wrong password", hash) {
		t.Fatal("错误口令不应通过")
	}
}

func TestHashPasswordUniqueSalt(t *testing.T) {
	a, err := HashPassword("same-input")
	if err != nil {
		t.Fatal(err)
	}
	b, err := HashPassword("same-input")
	if err != nil {
		t.Fatal(err)
	}
	if a == b {
		t.Fatal("两次哈希应使用不同盐值")
	}
}

func TestVerifyPasswordRejectsGarbage(t *testing.T) {
	for _, bad := range []string{"", "not-a-phc-string", "$argon2id$v=19$m=1,t=1,p=1$xx$yy"} {
		if VerifyPassword("whatever", bad) {
			t.Fatalf("非法哈希 %q 不应通过校验", bad)
		}
	}
}
