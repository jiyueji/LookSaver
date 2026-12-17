package media

// 源冷却（熔断）：搜索时顺手记账，连续失败的源按阶梯停用一段时间，
// 免得每次搜索都去等那几条早就死掉的采集站。
//
// 跟「体检」是两件事，故意分开：
//   - 体检是你主动点按钮 → 立刻去敲一下源站，结果只用来挂绿点 / 红点；
//   - 冷却是搜索时被动记账 → 失败两次才开始停，停的时间逐级拉长。
//
// 一条源恢复健康的办法有两个：冷却到期后自动放出去再试一次，
// 或者你在来源页点「立即重试」／单条体检成功，记账立刻清零。
//
// 记账落在 data/media_health.json，跟 media_sources.json 放一起，方便整目录备份。

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	// 冷却走指数退避：1 → 2 → 4 → 8 → 15 → 30 分钟封顶。
	// 以前一次 403 就锁 24 小时、第二次 72 小时，实际用起来是
	// 「上游抽风一分钟，本地一整天没片可搜」，得不偿失。
	cooldownBase = time.Minute
	// 连续失败的源会一路退避到这里：死站不该每半小时被叫醒一次，
	// 但也不能一次失败就锁一整天。2 小时是「今天别再来烦我」的量级。
	cooldownMax = 2 * time.Hour

	// 连续失败两次才进冷却：采集站偶尔抽风一次很常见，
	// 一次就停会把本来能用的源误伤掉，用户搜不到东西还以为源坏了。
	failThreshold = 2
)

type healthRecord struct {
	Fail      int       `json:"fail"`
	Level     int       `json:"level"`
	Until     time.Time `json:"until,omitempty"`
	LastError string    `json:"lastError,omitempty"`
	LastOK    time.Time `json:"lastOk,omitempty"`
}

type healthFile struct {
	Entries map[string]healthRecord `json:"entries"`
}

// HealthState 是回给来源页的一条冷却信息。
type HealthState struct {
	Name          string `json:"name"`
	Type          string `json:"type"`
	Cooling       bool   `json:"cooling"`
	Until         string `json:"until,omitempty"`
	RemainSeconds int64  `json:"remainSeconds,omitempty"`
	Fails         int    `json:"fails"`
	LastError     string `json:"lastError,omitempty"`
}

// healthKey 用「类型|名字」当键：同名的影视源和音乐源不会互相覆盖。
func healthKey(typ, name string) string { return typ + "|" + name }

func (e *Engine) healthPath() string {
	dir := filepath.Dir(e.cfg.DBPath)
	if dir == "" {
		dir = "."
	}
	return filepath.Join(dir, "media_health.json")
}

func (e *Engine) loadHealthLocked() {
	if e.healthLoaded {
		return
	}
	e.healthLoaded = true
	if e.health == nil {
		e.health = map[string]healthRecord{}
	}
	raw, err := os.ReadFile(e.healthPath())
	if err != nil {
		return
	}
	var f healthFile
	if json.Unmarshal(raw, &f) != nil || f.Entries == nil {
		return
	}
	e.health = f.Entries
	// 旧版本的记录里可能还挂着 24/72 小时的冷却，读进来先收敛到新上限，
	// 否则改了退避策略也得等一整天。
	now := time.Now()
	for k, rec := range e.health {
		if d := rec.Until.Sub(now); d > cooldownMax {
			rec.Until = now.Add(cooldownMax)
			e.health[k] = rec
		}
	}
}

func (e *Engine) saveHealthLocked() {
	raw, err := json.MarshalIndent(healthFile{Entries: e.health}, "", "  ")
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(e.healthPath()), 0o755); err != nil {
		return
	}
	_ = os.WriteFile(e.healthPath(), raw, 0o644)
}

func cooldownFor(level int) time.Duration {
	if level < 1 {
		level = 1
	}
	d := cooldownBase
	for i := 1; i < level; i++ {
		d *= 2
		if d >= cooldownMax {
			return cooldownMax
		}
	}
	if d > cooldownMax {
		return cooldownMax
	}
	return d
}

// NoteSourceResult 记一次搜索结果：err 为 nil 就把这条源恢复成健康，
// 否则累加失败次数，够了就进冷却。
func (e *Engine) NoteSourceResult(typ, name string, err error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return
	}
	e.hmu.Lock()
	defer e.hmu.Unlock()
	e.loadHealthLocked()

	k := healthKey(typ, name)
	rec := e.health[k]
	now := time.Now()
	if err == nil {
		// 搜成功（哪怕 0 条结果）就说明端口是通的，清零
		rec.Fail = 0
		rec.Level = 0
		rec.Until = time.Time{}
		rec.LastError = ""
		rec.LastOK = now
		e.health[k] = rec
		e.saveHealthLocked()
		return
	}
	rec.Fail++
	rec.LastError = humanErr(err)
	if rec.Fail >= failThreshold {
		rec.Level++
		if rec.Level > 6 {
			rec.Level = 6
		}
		rec.Until = now.Add(cooldownFor(rec.Level))
	}
	e.health[k] = rec
	e.saveHealthLocked()
}

// FailsOf 连续失败次数：源状态里显示「连续失败 N 次」，用户才知道该不该停用它。
func (e *Engine) FailsOf(typ, name string) int {
	e.hmu.Lock()
	defer e.hmu.Unlock()
	e.loadHealthLocked()
	return e.health[healthKey(typ, name)].Fail
}

// CoolingOf 这条源是否还在冷却期，返回还要等多久。
func (e *Engine) CoolingOf(typ, name string) (time.Duration, bool) {
	e.hmu.Lock()
	defer e.hmu.Unlock()
	e.loadHealthLocked()
	rec, ok := e.health[healthKey(typ, name)]
	if !ok {
		return 0, false
	}
	d := time.Until(rec.Until)
	if d <= 0 {
		return 0, false
	}
	return d, true
}

// ClearCooldown 手动解除冷却：用户点了「立即重试」，或在体检里测通了。
func (e *Engine) ClearCooldown(typ, name string) bool {
	e.hmu.Lock()
	defer e.hmu.Unlock()
	e.loadHealthLocked()
	k := healthKey(typ, name)
	if _, ok := e.health[k]; !ok {
		return false
	}
	delete(e.health, k)
	e.saveHealthLocked()
	return true
}

// HealthStates 给来源页：只回「有失败记录或正在冷却」的源，
// 健康的源没必要占带宽，前端不显示就是健康。
func (e *Engine) HealthStates() []HealthState {
	e.hmu.Lock()
	defer e.hmu.Unlock()
	e.loadHealthLocked()

	out := make([]HealthState, 0, len(e.health))
	now := time.Now()
	for k, rec := range e.health {
		if rec.Fail < failThreshold && rec.Until.IsZero() {
			continue
		}
		typ, name := k, ""
		if i := strings.Index(k, "|"); i > 0 {
			typ, name = k[:i], k[i+1:]
		}
		st := HealthState{Name: name, Type: typ, Fails: rec.Fail, LastError: rec.LastError}
		if d := rec.Until.Sub(now); d > 0 {
			st.Cooling = true
			st.RemainSeconds = int64(d.Seconds())
			st.Until = rec.Until.Format(time.RFC3339)
		}
		out = append(out, st)
	}
	return out
}

// humanDuration 把冷却剩余时间说成人话，列表里就一行，不能太啰嗦。
func humanDuration(d time.Duration) string {
	if d < time.Minute {
		return "不到 1 分钟"
	}
	if d < time.Hour {
		return fmt.Sprintf("%d 分钟", int(d.Minutes()))
	}
	if d < 48*time.Hour {
		return fmt.Sprintf("%d 小时", int(d.Hours()))
	}
	return fmt.Sprintf("%d 天", int(d.Hours()/24))
}
