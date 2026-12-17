package media

// 源订阅：把「别人的清单」当成一个长期来源。
//
// 为什么要这个：采集站换域名比你换手机还勤，手填一次两周后就全红。
// 订阅一个远程清单（TVBox 配置 / 一份 JSON），每小时对一次，
// 就能自动把新增的站补进来、把挂掉的站交给健康度熔断去处理。
//
// 三条硬规矩：
//   1. 只增不删。用户自己加的源，订阅永远不许动；
//   2. 连续失败 3 次自动暂停。挂掉的地址不该每小时再骚扰一次；
//   3. 每份订阅单独记账（拉了多久、拉到几条、上次错在哪），
//      前端直接把这张表画出来，不用再去翻日志。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Subscription 是一份远程源清单的订阅状态。
type Subscription struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	URL  string `json:"url"`
	// Kind 现在只有 tv（影视采集站清单）。音乐、书源以后可以接，字段先留着
	Kind string `json:"kind"`
	// IntervalDays 是刷新间隔（天），只允许 1/3/7/14/30
	IntervalDays int  `json:"intervalDays"`
	Enabled      bool `json:"enabled"`
	// Paused 是「连续失败 3 次自动暂停」，手动点「继续」会清掉
	Paused bool `json:"paused"`

	Fails     int    `json:"fails"`
	Count     int    `json:"count"`
	LastRun   int64  `json:"lastRun"`
	LastOK    int64  `json:"lastOK"`
	LastError string `json:"lastError,omitempty"`
}

// 允许的刷新间隔，别让用户填个 0.2 天把源站按在地上摩擦
var subIntervals = []int{1, 3, 7, 14, 30}

// subFailsToPause 连续失败几次就暂停
const subFailsToPause = 3

type subDoc struct {
	Items []Subscription `json:"items"`
}

// SubPath 是订阅清单落盘的位置（和 media_sources.json 放一起）。
func (e *Engine) SubPath() string {
	return filepath.Join(filepath.Dir(e.SourcesPath()), "subscriptions.json")
}

var subMu sync.Mutex

// LoadSubscriptions 每次读盘：改完不用重启。
func (e *Engine) LoadSubscriptions() ([]Subscription, error) {
	subMu.Lock()
	defer subMu.Unlock()
	raw, err := os.ReadFile(e.SubPath())
	if err != nil {
		if os.IsNotExist(err) {
			return []Subscription{}, nil
		}
		return nil, err
	}
	var doc subDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("订阅文件格式不对：%w", err)
	}
	for i := range doc.Items {
		doc.Items[i].IntervalDays = clampInterval(doc.Items[i].IntervalDays)
		if doc.Items[i].Kind == "" {
			doc.Items[i].Kind = "tv"
		}
	}
	return doc.Items, nil
}

// SaveSubscriptions 整份覆盖写。先写临时文件再改名，断电不会留下半个 JSON。
func (e *Engine) SaveSubscriptions(list []Subscription) error {
	subMu.Lock()
	defer subMu.Unlock()
	path := e.SubPath()
	raw, err := json.MarshalIndent(subDoc{Items: list}, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func clampInterval(d int) int {
	for _, v := range subIntervals {
		if d == v {
			return d
		}
	}
	return 7
}

// ErrSubNotFound 订阅不存在。
var ErrSubNotFound = errors.New("没有这份订阅")

// RefreshSubscription 立刻拉一次某份订阅，并把结果合并进影视源。
// 失败不会返回错误中断调用方：状态记在订阅上，由前端展示。
func (e *Engine) RefreshSubscription(ctx context.Context, id string) (Subscription, error) {
	list, err := e.LoadSubscriptions()
	if err != nil {
		return Subscription{}, err
	}
	idx := -1
	for i := range list {
		if list[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return Subscription{}, ErrSubNotFound
	}
	sub := &list[idx]

	imp, err := e.ImportTVBox(ctx, sub.URL)
	sub.LastRun = time.Now().Unix()
	added, merged := 0, 0
	if err == nil && len(imp.Sites) == 0 {
		err = errors.New("清单里没有可用的站点（可能换域名了，或需要 Referer）")
	}

	if err == nil {
		added, merged, err = e.mergeSites(imp.Sites, "订阅 · "+sub.Name)
	}

	if err != nil {
		sub.Fails++
		sub.LastError = shortErr(err)
		if sub.Fails >= subFailsToPause {
			sub.Paused = true
		}
	} else {
		sub.Fails = 0
		sub.LastError = ""
		sub.LastOK = sub.LastRun
		sub.Count = len(imp.Sites)
		slog.Info("源订阅刷新完成", "name", sub.Name, "sites", len(imp.Sites), "added", added, "merged", merged)
	}
	if serr := e.SaveSubscriptions(list); serr != nil {
		return *sub, serr
	}
	return *sub, err
}

// mergeSites 把清单里的站点并进 media_sources.json。
// 判重看 base（忽略结尾斜杠），同名不同址也算新源——用户可能同时订了两份清单。
func (e *Engine) mergeSites(sites []TVBoxSite, level string) (added, merged int, err error) {
	cfgs, err := e.LoadSources()
	if err != nil {
		return 0, 0, err
	}
	byBase := map[string]int{}
	for i, c := range cfgs {
		byBase[strings.TrimRight(strings.ToLower(c.Base), "/")] = i
	}
	for _, s := range sites {
		key := strings.TrimRight(strings.ToLower(s.Base), "/")
		if key == "" {
			continue
		}
		if i, ok := byBase[key]; ok {
			// 已有这个地址：只把名字补成清单里的（用户改过名字就不动）
			if cfgs[i].Name == "" {
				cfgs[i].Name = s.Name
			}
			cfgs[i].Enabled = true
			if cfgs[i].From == "" {
				cfgs[i].From = level
			}
			merged++
			continue
		}
		cfgs = append(cfgs, SourceConfig{
			Name:    uniqueName(cfgs, s.Name),
			Type:    "cms",
			Base:    s.Base,
			Enabled: true,
			From:    level,
		})
		byBase[key] = len(cfgs) - 1
		added++
	}
	if added == 0 && merged == 0 {
		return 0, 0, nil
	}
	if err := e.SaveSources(cfgs); err != nil {
		return 0, 0, err
	}
	return added, merged, nil
}

// uniqueName 重名时加个序号，避免两行同名分不清。
func uniqueName(list []SourceConfig, name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		name = "未命名采集站"
	}
	exists := func(n string) bool {
		for _, c := range list {
			if c.Name == n {
				return true
			}
		}
		return false
	}
	if !exists(name) {
		return name
	}
	for i := 2; i < 100; i++ {
		n := fmt.Sprintf("%s (%d)", name, i)
		if !exists(n) {
			return n
		}
	}
	return name + " (dup)"
}

// RunDueSubscriptions 把到期的订阅跑一遍。返回这次跑了几份。
// 「到期」= 启用 + 未暂停 + 距上次成功超过 IntervalDays。
func (e *Engine) RunDueSubscriptions(ctx context.Context) int {
	list, err := e.LoadSubscriptions()
	if err != nil {
		slog.Warn("读订阅失败", "err", err)
		return 0
	}
	now := time.Now().Unix()
	ran := 0
	for _, s := range list {
		if !s.Enabled || s.Paused {
			continue
		}
		last := s.LastOK
		if last == 0 {
			last = s.LastRun
		}
		if last > 0 && now-last < int64(s.IntervalDays)*86400 {
			continue
		}
		if _, err := e.RefreshSubscription(ctx, s.ID); err != nil {
			slog.Warn("订阅刷新失败", "name", s.Name, "err", err)
		}
		ran++
	}
	return ran
}

// StartSubscriptionLoop 在服务进程里每小时醒一次。
// 每小时而不是每天：这样「1 天」的间隔误差最多 1 小时，但请求量还是很低。
func (e *Engine) StartSubscriptionLoop(ctx context.Context, every time.Duration) {
	if every <= 0 {
		every = time.Hour
	}
	go func() {
		// 启动后先等 2 分钟：别和搜索、迁移抢带宽
		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Minute):
		}
		for {
			if n := e.RunDueSubscriptions(ctx); n > 0 {
				slog.Info("订阅轮询完成", "refreshed", n)
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(every):
			}
		}
	}()
}
