package legado

import "testing"

func TestChapterOrdinal(t *testing.T) {
	cases := []struct {
		name string
		want int
		ok   bool
	}{
		{"第12章 风起", 12, true},
		{"第十二节 归途", 12, true},
		{"第一百二十回", 120, true},
		{"第3章 2002年的第一场雪", 3, true}, // 优先「第N章」，不能取到 2002
		{"1205", 1205, true},
		{"序章", 0, false},
		{"楔子", 0, false},
	}
	for _, c := range cases {
		got, ok := chapterOrdinal(c.name)
		if ok != c.ok || got != c.want {
			t.Errorf("%q → (%d,%v)，想要 (%d,%v)", c.name, got, ok, c.want, c.ok)
		}
	}
}

func TestReorderIfDescending(t *testing.T) {
	// 正序不动
	asc := []Chapter{{Name: "第1章"}, {Name: "第2章"}, {Name: "第3章"}, {Name: "第4章"},
		{Name: "第5章"}, {Name: "第6章"}, {Name: "第7章"}}
	if got := reorderIfDescending(asc); got[0].Name != "第1章" {
		t.Fatalf("正序被反转了：%v", got)
	}

	// 倒序（最新章节在最前）整体反转
	desc := []Chapter{{Name: "第7章"}, {Name: "第6章"}, {Name: "第5章"}, {Name: "第4章"},
		{Name: "第3章"}, {Name: "第2章"}, {Name: "第1章"}}
	got := reorderIfDescending(desc)
	if got[0].Name != "第1章" || got[len(got)-1].Name != "第7章" {
		t.Fatalf("倒序没被修正：%v", got)
	}

	// 只有「序章」这类没有编号的，别动
	noNum := []Chapter{{Name: "序章"}, {Name: "第一章"}, {Name: "第二章"}}
	if got := reorderIfDescending(noNum); got[0].Name != "序章" {
		t.Fatalf("不足采样数不该动：%v", got)
	}
}
