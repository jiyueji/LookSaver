package tgsync

import (
	"context"
	"errors"
	"testing"

	"github.com/jiyueji/LookSaver/internal/store"
)

// 同一个频道同时只允许一次同步：手动点和定时任务撞上时，
// 后到的那个应该拿到 ErrBusy，而不是把同一批帖子又抓一遍。
func TestChannelRejectsConcurrentSync(t *testing.T) {
	mu := chanLock(42)
	mu.Lock()
	defer mu.Unlock()

	r := &Runner{}
	_, err := r.Channel(context.Background(), store.TGChannel{ID: 42, Channel: "x"}, 1, false)
	if !errors.Is(err, ErrBusy) {
		t.Fatalf("频道被占时应该返回 ErrBusy，实际 %v", err)
	}
}

// 不同频道的锁互不影响，不然「全部同步」会变成串行排队。
func TestChannelLocksArePerChannel(t *testing.T) {
	a := chanLock(1)
	b := chanLock(2)
	if a == b {
		t.Fatal("不同频道应该拿到不同的锁")
	}
	a.Lock()
	defer a.Unlock()
	if !b.TryLock() {
		t.Fatal("频道 1 在同步时，频道 2 不应该被挡住")
	}
	b.Unlock()
}
