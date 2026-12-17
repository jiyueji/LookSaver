package api

// 转存时「链接属于哪个网盘」必须和「账号是哪个网盘」一致。
// 用户真遇到过：夸克链接 + 百度账号，后端一路跑到百度驱动去解析夸克链接，
// 只回一个看不懂的 errno，前端也照样弹「转存成功」的假象。

import (
	"strings"
	"testing"
)

func TestSharePlatformCheck(t *testing.T) {
	s := &Server{}
	cases := []struct {
		name      string
		shareURL  string
		driveType string
		wantCode  string
		wantWord  string // 报错文案里必须出现的平台名，给用户「该换哪个」的指引
	}{
		{"夸克链接配夸克账号", "https://pan.quark.cn/s/abc123", "quark", "", ""},
		{"百度链接配百度账号", "https://pan.baidu.com/s/1abc", "baidu", "", ""},
		{"115 链接配 115 账号", "https://115.com/s/abc", "115", "", ""},
		{"夸克链接配百度账号", "https://pan.quark.cn/s/abc123", "baidu", "SHARE_PLATFORM_MISMATCH", "夸克"},
		{"百度链接配夸克账号", "https://pan.baidu.com/s/1abc", "quark", "SHARE_PLATFORM_MISMATCH", "百度"},
		{"陌生链接放行（交给驱动自己判断）", "https://t.me/somechannel/12", "quark", "", ""},
		{"模拟盘不参与判定", "https://pan.quark.cn/s/abc123", "mock", "", ""},
	}
	for _, c := range cases {
		code, msg := s.sharePlatformCheck(c.shareURL, c.driveType)
		if code != c.wantCode {
			t.Fatalf("%s：code = %q，期望 %q", c.name, code, c.wantCode)
		}
		if c.wantWord == "" {
			continue
		}
		if !strings.Contains(msg, c.wantWord) {
			t.Fatalf("%s：文案里没有「%s」：%s", c.name, c.wantWord, msg)
		}
		if !strings.Contains(msg, "只能存到") {
			t.Fatalf("%s：文案没说清能不能存：%s", c.name, msg)
		}
	}
}
