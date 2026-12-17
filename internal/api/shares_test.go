package api

import "testing"

// 导入解析是这个功能唯一容易出错的地方：格式五花八门，还要求「收不了的要说清楚为什么」。
func TestParseShareText(t *testing.T) {
	// 1) 从频道里直接复制出来的行：标题 | 链接 | 码
	items, skips := parseShareText(`# 我的书单
诡秘之主 全本+番外 | https://pan.quark.cn/s/abc123 | 8f2k
大奉打更人 https://pan.quark.cn/s/def456 提取码: ab12
https://www.baidu.com/s/1xyz 某个不是夸克的
这一行没有链接`)

	if len(items) != 2 {
		t.Fatalf("应收到 2 条，实际 %d：%+v", len(items), items)
	}
	if items[0].Title != "诡秘之主 全本+番外" || items[0].Passcode != "8f2k" {
		t.Fatalf("第 1 条解析不对：%+v", items[0])
	}
	if items[0].DriveType != "quark" {
		t.Fatalf("网盘类型应识别为 quark，实际 %q", items[0].DriveType)
	}
	if items[1].Title != "大奉打更人" || items[1].Passcode != "ab12" {
		t.Fatalf("第 2 条解析不对：%+v", items[1])
	}
	// 百度那条、以及没有链接的那条都要报出来，不能悄悄吞掉
	if len(skips) != 2 {
		t.Fatalf("应有 2 行被跳过，实际 %+v", skips)
	}
	if skips[0].Line != 4 || skips[1].Line != 5 {
		t.Fatalf("跳过的行号不对：%+v", skips)
	}

	// 2) JSON 数组
	items, skips = parseShareText(`[{"name":"剑来","author":"烽火戏诸侯","url":"https://pan.quark.cn/s/zzz9","passcode":"1a2b","size":"120MB"},{"title":"坏的","url":"ftp://x"}]`)
	if len(items) != 1 || items[0].Title != "剑来" || items[0].Author != "烽火戏诸侯" {
		t.Fatalf("JSON 解析不对：%+v", items)
	}
	if len(skips) != 1 {
		t.Fatalf("ftp 链接应被跳过，实际 %+v", skips)
	}

	// 3) 只有链接：标题退化成「分享 id」，不能是空标题
	items, _ = parseShareText("https://pan.quark.cn/s/onlylink1")
	if len(items) != 1 || items[0].Title == "" {
		t.Fatalf("只有链接时也该有一条且标题非空：%+v", items)
	}
}
