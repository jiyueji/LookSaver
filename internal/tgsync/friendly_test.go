package tgsync

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/jiyueji/LookSaver/internal/tgsrc"
)

// 「抓不到帖子」至少有三种成色，返回的处置建议必须不一样：
// 受限频道只能手工贴链接、没有网页预览只能自己导入、内容全是图片则本来就无链接可抽。
func TestFriendlyExplainsNoPreview(t *testing.T) {
	cases := []struct {
		name   string
		err    error
		expect string
	}{
		{
			name: "受限频道",
			err: &tgsrc.NoPreviewError{
				Channel: "x",
				Notice:  "This channel can't be displayed because it was used to spread pornographic content.",
			},
			expect: "限制了网页展示",
		},
		{
			name: "被跳到频道主页",
			err: &tgsrc.NoPreviewError{
				Channel: "x",
				Notice:  "Telegram: Contact @x",
				Bounced: true,
			},
			expect: "没有开启网页预览",
		},
		{
			name: "名字不存在",
			err: &tgsrc.NoPreviewError{
				Channel: "x",
				Notice:  "If you have Telegram, you can contact @x right away.",
				Bounced: true,
			},
			expect: "名字多半写错了",
		},
		{
			name: "频道存在但没开预览",
			err: &tgsrc.NoPreviewError{
				Channel: "x",
				Notice:  "95 members, 2 online",
				Bounced: true,
			},
			expect: "频道是存在的",
		},
		{
			name:   "预览页能开但只有图片帖",
			err:    &tgsrc.NoPreviewError{Channel: "x", Notice: "书虫频道"},
			expect: "只有图片和视频",
		},
		{
			name:   "没有页面提示时给保守文案",
			err:    tgsrc.ErrNoPreview,
			expect: "私密频道/邀请链接",
		},
	}
	for _, c := range cases {
		got := Friendly(c.err)
		if !strings.Contains(got, c.expect) {
			t.Fatalf("%s：文案没命中 %q，实际为 %q", c.name, c.expect, got)
		}
	}
}

// 网络类错误要保住代理提示，别被新分支吃掉。
func TestFriendlyKeepsProxyHint(t *testing.T) {
	got := Friendly(fmt.Errorf("连不上 https://t.me：%w", errors.New("i/o timeout")))
	if !strings.Contains(got, "LOOKSAVER_TG_PROXY") {
		t.Fatalf("代理提示丢了：%q", got)
	}
}
