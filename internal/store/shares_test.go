package store

import "testing"

// LIKE 里的通配符必须转义，否则搜一个 % 就把整库拉出来。
func TestEscapeLike(t *testing.T) {
	if got := escapeLike("%_\\"); got != "\\%\\_\\\\" {
		t.Fatalf("escapeLike 结果不对：%q", got)
	}
	if got := escapeLike("诡秘之主"); got != "诡秘之主" {
		t.Fatalf("普通中文不该被改动：%q", got)
	}
}
