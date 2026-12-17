package drive

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestPwdID(t *testing.T) {
	ok := map[string]string{
		"https://pan.quark.cn/s/1a2b3c":             "1a2b3c",
		"https://pan.quark.cn/s/1a2b3c?entry=share": "1a2b3c",
		"https://pan.quark.cn/s/1a2b3c#/list/share": "1a2b3c",
		"  https://pan.quark.cn/s/abc  ":            "abc",
	}
	for in, want := range ok {
		got, err := PwdID(in)
		if err != nil || got != want {
			t.Fatalf("PwdID(%q) = (%q,%v)，期望 %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "https://pan.baidu.com/s/1xyz", "随便写的东西"} {
		if _, err := PwdID(bad); err == nil {
			t.Fatalf("PwdID(%q) 应该报错", bad)
		}
	}
}

func TestSealRoundtrip(t *testing.T) {
	secret := "0123456789abcdef0123456789abcdef"
	plain := "b_uid=123; kps=abc; __pus=xyz"
	enc, err := Seal(secret, plain)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(enc), "kps") {
		t.Fatal("密文里不应该出现明文片段")
	}
	got, err := Open(secret, enc)
	if err != nil || got != plain {
		t.Fatalf("Open = (%q,%v)", got, err)
	}
	// 换密钥必须解不开，而不是解出垃圾
	if _, err := Open("ffffffffffffffffffffffffffffffff", enc); err == nil {
		t.Fatal("换密钥后仍能解开，说明密钥没参与派生")
	}
	if _, err := Open(secret, nil); err == nil {
		t.Fatal("空数据应该报错")
	}
}

func TestMapQuarkErr(t *testing.T) {
	cases := []struct {
		status, code int
		msg          string
		httpStatus   int
		want         string
	}{
		{401, 0, "需要登录", 401, CodeCookieExpired},
		{200, 41008, "需要提取码", 200, CodePasscodeNeeded},
		{200, 41004, "分享不存在或已失效", 200, CodeShareInvalid},
		{200, 0, "空间不足", 200, CodeQuotaExceeded},
		{200, 0, "", 200, CodeUnknown},
		{200, 999, "天知道", 200, CodeUnknown},
	}
	for _, c := range cases {
		err := mapQuarkErr(c.status, c.code, c.msg, c.httpStatus)
		var de *Error
		if !errors.As(err, &de) {
			t.Fatalf("应返回 *Error，得到 %T", err)
		}
		if de.Code != c.want {
			t.Fatalf("mapQuarkErr(%d,%d,%q) = %s，期望 %s", c.status, c.code, c.msg, de.Code, c.want)
		}
	}
}

func TestMockShareAndSave(t *testing.T) {
	m := newMock("mock")
	sh, err := m.Share(context.Background(), "https://pan.quark.cn/s/testpid", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(sh.Items) != 2 || sh.PwdID != "testpid" {
		t.Fatalf("mock 分享解析异常：%+v", sh)
	}
	// 只保存其中一个，验证 fid 过滤生效
	n, err := m.Save(context.Background(), "https://pan.quark.cn/s/testpid", "", "unit-test-dir", []string{sh.Items[0].FID})
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("按 fid 过滤后应保存 1 个，实际 %d", n)
	}
}

// 节流：同账号的两次请求之间必须有间隔，日上限到了要明确拒绝。
func TestGuardSpacingAndCap(t *testing.T) {
	g := GuardFor(999, 2)
	g.minGap = 120 * time.Millisecond
	g.jitter = 1 * time.Millisecond

	start := time.Now()
	for i := 0; i < 2; i++ {
		if err := g.Do(context.Background(), func(context.Context) error { return nil }); err != nil {
			t.Fatalf("第 %d 次不应失败：%v", i+1, err)
		}
	}
	if elapsed := time.Since(start); elapsed < 120*time.Millisecond {
		t.Fatalf("两次请求间隔只有 %v，节流没生效", elapsed)
	}

	err := g.Do(context.Background(), func(context.Context) error { return nil })
	var de *Error
	if !errors.As(err, &de) || de.Code != CodeRateLimited {
		t.Fatalf("超过日上限应返回 RATE_LIMITED，实际 %v", err)
	}
}

// 真实夸克接口对错 cookie 的反应：这里只验证「错误被翻成 COOKIE_EXPIRED」，
// 不做任何写操作；没有网络时跳过，别让 CI 红。
func TestQuarkCheckBadCookie(t *testing.T) {
	q := newQuark("b_uid=1; kps=definitely-invalid")
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	_, err := q.Check(ctx)
	if err == nil {
		t.Skip("坏 cookie 居然通过了，可能夸克改了校验方式")
	}
	var de *Error
	if !errors.As(err, &de) {
		t.Fatalf("应为 *Error，得到 %T", err)
	}
	if de.Code == CodeNetwork {
		t.Skipf("无网络或被墙，跳过：%v", err)
	}
	if de.Code != CodeCookieExpired {
		t.Fatalf("坏 cookie 的错误码应为 %s，实际 %s（%s）", CodeCookieExpired, de.Code, de.Msg)
	}
}
