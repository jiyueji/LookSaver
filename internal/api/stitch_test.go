package api

import "testing"

func TestChapterKey(t *testing.T) {
	cases := []struct{ in, key, bare string }{
		{"第一章 绯红", "第一章绯红", "绯红"},
		{"第1章 绯红", "第1章绯红", "绯红"},
		{"　第十二章　仪式（上）", "第十二章仪式上", "仪式上"},
		{"第100章 新的开始", "第100章新的开始", "新的开始"},
		{"番外 一个普通人的日常（七）", "番外一个普通人的日常七", "番外一个普通人的日常七"},
		{"", "", ""},
	}
	for _, c := range cases {
		key, bare := chapterKey(c.in)
		if key != c.key || bare != c.bare {
			t.Fatalf("chapterKey(%q) = (%q,%q)，期望 (%q,%q)", c.in, key, bare, c.key, c.bare)
		}
	}
}

// 两个源对同一章的写法差异，应当归一到同一个 key，或至少落到同一个 bare。
func TestChapterKeyCrossSource(t *testing.T) {
	pairs := [][2]string{
		{"第一章 绯红", "第1章 绯红"},
		{"第三十八章 业余爱好者", "第38章 业余爱好者"},
		{"第五章 仪式", "第5章 仪式"},
	}
	for _, p := range pairs {
		k1, b1 := chapterKey(p[0])
		k2, b2 := chapterKey(p[1])
		if k1 != k2 && b1 != b2 {
			t.Fatalf("%q 与 %q 未能归一：(%q,%q) vs (%q,%q)", p[0], p[1], k1, b1, k2, b2)
		}
	}
}
