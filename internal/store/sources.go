package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// SourceInput 是导入器交给存储层的一条书源。
type SourceInput struct {
	Name    string
	URL     string
	Group   string
	Tier    string
	Meta    string // JSON：规则统计、JS 字段、缺失项
	Config  string // JSON：原始书源（保留完整规则）
	Enabled bool
	Weight  float64
}

// ImportResult 汇报一次导入的去重结果。
type ImportResult struct {
	Inserted int `json:"inserted"`
	Updated  int `json:"updated"`
	Skipped  int `json:"skipped"`
}

// SourceRow 是列表页需要的最小字段集。
type SourceRow struct {
	ID             int64      `json:"id"`
	Name           string     `json:"name"`
	URL            string     `json:"url"`
	Group          string     `json:"group"`
	Tier           string     `json:"tier"`
	Enabled        bool       `json:"enabled"`
	ProbeStatus    string     `json:"probeStatus"`
	ProbeLatencyMS *int64     `json:"probeLatencyMs,omitempty"`
	ProbeAt        *time.Time `json:"probeAt,omitempty"`
	RuleStatus     string     `json:"ruleStatus"`   // '' | ok | empty | fail
	RuleHits       int        `json:"ruleHits"`     // 最近一次体检命中几本
	RuleError      string     `json:"ruleError"`    // 失败原因，最长 300 字
	RuleKeyword    string     `json:"ruleKeyword"`  // 体检用的关键词
	RuleTestedAt   *time.Time `json:"ruleTestedAt"` // 最近体检时间
	// 近 7 天探测成功次数 / 总次数。0/0 表示这周没测过。
	Probe7dOK    int       `json:"probe7dOk"`
	Probe7dTotal int       `json:"probe7dTotal"`
	CreatedAt    time.Time `json:"createdAt"`
	Meta         string    `json:"-"`
}

// SourceFilter 控制列表查询。
type SourceFilter struct {
	Query       string
	Tier        string
	OnlyEnabled bool
	Page        int
	Size        int
}

// SourceStats 是来源页顶部那排数字。
type SourceStats struct {
	Total      int            `json:"total"`
	Enabled    int            `json:"enabled"`
	ByTier     map[string]int `json:"byTier"`
	ByStatus   map[string]int `json:"byStatus"`
	ByRule     map[string]int `json:"byRule"` // '' | ok | empty | fail
	Probed     int            `json:"probed"`
	Reachable  int            `json:"reachable"`
	Usable     int            `json:"usable"`     // rule_status = ok
	RuleTested int            `json:"ruleTested"` // 做过规则体检的条数
}

const sourceTypeLegado = "legado"

// UpsertSources 以 (type, url) 为幂等键：重复导入只更新规则，不重置用户的启用开关。
//
// 分批提交：一次导入两千多条源时，单个大事务能把唯一的连接占住好几秒，
// 期间搜索 SSE、播放进度上报全在排队。500 条一批，批次之间让别人写得进。
// 幂等键保证了中断后重导不会有副作用，所以批次化不破坏正确性。
func (s *Store) UpsertSources(ctx context.Context, inputs []SourceInput) (ImportResult, error) {
	var res ImportResult
	const batch = 500
	for start := 0; start < len(inputs); start += batch {
		end := start + batch
		if end > len(inputs) {
			end = len(inputs)
		}
		if err := s.upsertSourceBatch(ctx, inputs[start:end], &res); err != nil {
			return res, err
		}
	}
	return res, nil
}

func (s *Store) upsertSourceBatch(ctx context.Context, inputs []SourceInput, res *ImportResult) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	now := time.Now().Unix()
	for _, in := range inputs {
		if strings.TrimSpace(in.Name) == "" || strings.TrimSpace(in.URL) == "" {
			res.Skipped++
			continue
		}

		var id int64
		err := tx.QueryRowContext(ctx,
			`SELECT id FROM sources WHERE type = ? AND url = ?`, sourceTypeLegado, in.URL).Scan(&id)
		switch {
		case err == nil:
			_, updateErr := tx.ExecContext(ctx, `UPDATE sources
				SET name = ?, group_name = ?, tier = ?, rule_meta = ?, config = ?, weight = ?
				WHERE id = ?`,
				in.Name, in.Group, in.Tier, in.Meta, in.Config, in.Weight, id)
			if updateErr != nil && isUniqueErr(updateErr) {
				// 同一 URL 换了名字，而新名字已被另一行占用：保留原名字，只刷新规则
				_, updateErr = tx.ExecContext(ctx, `UPDATE sources
					SET group_name = ?, tier = ?, rule_meta = ?, config = ?, weight = ?
					WHERE id = ?`,
					in.Group, in.Tier, in.Meta, in.Config, in.Weight, id)
			}
			if updateErr != nil {
				return updateErr
			}
			res.Updated++
		case errors.Is(err, sql.ErrNoRows):
			_, err := tx.ExecContext(ctx, `INSERT INTO sources
				(type, name, url, group_name, config, tier, rule_meta, enabled, weight, created_at)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				sourceTypeLegado, in.Name, in.URL, in.Group, in.Config, in.Tier, in.Meta, boolInt(in.Enabled), in.Weight, now)
			if err != nil {
				if isUniqueErr(err) {
					// 同名不同站：保留先导入的那一条，计入跳过，避免个别重名让整批失败
					res.Skipped++
					continue
				}
				return err
			}
			res.Inserted++
		default:
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) ListSources(ctx context.Context, f SourceFilter) ([]SourceRow, int, error) {
	if f.Page < 1 {
		f.Page = 1
	}
	if f.Size < 1 || f.Size > 200 {
		f.Size = 50
	}

	where := []string{"type = ?"}
	args := []any{sourceTypeLegado}
	if q := strings.TrimSpace(f.Query); q != "" {
		where = append(where, "(name LIKE ? OR url LIKE ?)")
		like := "%" + q + "%"
		args = append(args, like, like)
	}
	if t := strings.TrimSpace(f.Tier); t != "" && t != "all" {
		where = append(where, "tier = ?")
		args = append(args, t)
	}
	if f.OnlyEnabled {
		where = append(where, "enabled = 1")
	}
	cond := strings.Join(where, " AND ")

	var total int
	if err := s.rdb.QueryRowContext(ctx, `SELECT COUNT(1) FROM sources WHERE `+cond, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	args = append(args, f.Size, (f.Page-1)*f.Size)
	// 近 7 天成功率：probe_logs 以前只写不读，其实是唯一能看出「这条源是
	// 一直挂在跑、还是某一次抽风」的数据。单次探测只有一个点，容易被一次
	// 网络抖动带偏。两个相关子查询各走 idx_probe(source_id, created_at)，
	// 每页 50 行不会有明显开销。
	since7d := time.Now().Add(-probeLogRetention).Unix()
	rows, err := s.rdb.QueryContext(ctx, `SELECT id, name, url, group_name, tier, enabled,
			probe_status, probe_latency_ms, last_probe_at, created_at, rule_meta,
			rule_status, rule_hits, rule_error, rule_keyword, rule_tested_at,
			(SELECT COUNT(1) FROM probe_logs pl WHERE pl.source_id = sources.id AND pl.created_at >= ?) AS p7_total,
			(SELECT COUNT(1) FROM probe_logs pl WHERE pl.source_id = sources.id AND pl.created_at >= ? AND pl.ok = 1) AS p7_ok
		FROM sources WHERE `+cond+` ORDER BY enabled DESC, tier ASC, name ASC LIMIT ? OFFSET ?`,
		append([]any{since7d, since7d}, args...)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	out := make([]SourceRow, 0, f.Size)
	for rows.Next() {
		var r SourceRow
		var enabled int
		var latency sql.NullInt64
		var probedAt sql.NullInt64
		var ruleAt sql.NullInt64
		var created int64
		if err := rows.Scan(&r.ID, &r.Name, &r.URL, &r.Group, &r.Tier, &enabled,
			&r.ProbeStatus, &latency, &probedAt, &created, &r.Meta,
			&r.RuleStatus, &r.RuleHits, &r.RuleError, &r.RuleKeyword, &ruleAt,
			&r.Probe7dTotal, &r.Probe7dOK); err != nil {
			return nil, 0, err
		}
		r.Enabled = enabled == 1
		if latency.Valid {
			v := latency.Int64
			r.ProbeLatencyMS = &v
		}
		if probedAt.Valid {
			t := time.Unix(probedAt.Int64, 0)
			r.ProbeAt = &t
		}
		if ruleAt.Valid {
			t := time.Unix(ruleAt.Int64, 0)
			r.RuleTestedAt = &t
		}
		r.CreatedAt = time.Unix(created, 0)
		out = append(out, r)
	}
	return out, total, rows.Err()
}

func (s *Store) SourceStats(ctx context.Context) (SourceStats, error) {
	st := SourceStats{ByTier: map[string]int{}, ByStatus: map[string]int{}, ByRule: map[string]int{}}

	err := s.rdb.QueryRowContext(ctx,
		`SELECT COUNT(1), COALESCE(SUM(enabled), 0),
		        COALESCE(SUM(CASE WHEN probe_status <> 'unprobed' THEN 1 ELSE 0 END), 0),
		        COALESCE(SUM(CASE WHEN probe_status = 'ok' THEN 1 ELSE 0 END), 0),
		        COALESCE(SUM(CASE WHEN rule_status = 'ok' THEN 1 ELSE 0 END), 0),
		        COALESCE(SUM(CASE WHEN rule_status <> '' THEN 1 ELSE 0 END), 0)
		 FROM sources WHERE type = ?`, sourceTypeLegado).
		Scan(&st.Total, &st.Enabled, &st.Probed, &st.Reachable, &st.Usable, &st.RuleTested)
	if err != nil {
		return st, err
	}

	rows, err := s.rdb.QueryContext(ctx,
		`SELECT tier, COUNT(1) FROM sources WHERE type = ? GROUP BY tier`, sourceTypeLegado)
	if err != nil {
		return st, err
	}
	defer rows.Close()
	for rows.Next() {
		var tier string
		var n int
		if err := rows.Scan(&tier, &n); err != nil {
			return st, err
		}
		st.ByTier[tier] = n
	}
	if err := rows.Err(); err != nil {
		return st, err
	}
	rows.Close()

	statusRows, err := s.rdb.QueryContext(ctx,
		`SELECT probe_status, COUNT(1) FROM sources WHERE type = ? GROUP BY probe_status`, sourceTypeLegado)
	if err != nil {
		return st, err
	}
	for statusRows.Next() {
		var status string
		var n int
		if err := statusRows.Scan(&status, &n); err != nil {
			statusRows.Close()
			return st, err
		}
		st.ByStatus[status] = n
	}
	if err := statusRows.Err(); err != nil {
		statusRows.Close()
		return st, err
	}
	statusRows.Close()

	ruleRows, err := s.rdb.QueryContext(ctx,
		`SELECT rule_status, COUNT(1) FROM sources WHERE type = ? GROUP BY rule_status`, sourceTypeLegado)
	if err != nil {
		return st, err
	}
	defer ruleRows.Close()
	for ruleRows.Next() {
		var status string
		var n int
		if err := ruleRows.Scan(&status, &n); err != nil {
			return st, err
		}
		if status == "" {
			// JSON 对象的键不能为空串，客户端（PowerShell 等）会解析失败
			status = "untested"
		}
		st.ByRule[status] = n
	}
	return st, ruleRows.Err()
}

func (s *Store) SetSourceEnabled(ctx context.Context, id int64, enabled bool) error {
	res, err := s.db.ExecContext(ctx, `UPDATE sources SET enabled = ? WHERE id = ? AND type = ?`,
		boolInt(enabled), id, sourceTypeLegado)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) DeleteSource(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM sources WHERE id = ? AND type = ?`, id, sourceTypeLegado)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SearchSource 是搜索时真正要跑的一条源。
type SearchSource struct {
	ID          int64   `json:"id"`
	Name        string  `json:"name"`
	URL         string  `json:"url"`
	Config      string  `json:"-"`
	Weight      float64 `json:"weight"`
	ProbeStatus string  `json:"probeStatus"`
}

// SearchSources 排出本轮要跑的源。
//
// 排序逻辑（这是「为什么搜不到」的关键）：
//  1. 出过结果的源优先（hits > 0），它们证明了自己对当前站点的规则是通的；
//     出过结果的源之间按命中次数排，但不是纯次数——次数被 id 小的老源垄断，
//     所以再叠一个 tier/weight 兜底。
//  2. 没出过结果的源按探测状态和权重排。
//  3. 最后统一 `LIMIT limit OFFSET offset`：offset 由 API 层每轮递增，
//     让长尾源也有机会上场（以前固定 offset=0，两千多条源里永远只跑前 24 条）。
//
// 返回的 total 是符合条件（启用 + 可用层级 + 未被探测判死）的源总数，前端拿它显示
// 「已查 16 / 2265 条源」，用户才知道边界在哪，而不是以为全网都没有。
func (s *Store) SearchSources(ctx context.Context, limit, offset int) ([]SearchSource, int, error) {
	if limit <= 0 {
		limit = 20
	}
	if limit > 120 {
		limit = 120
	}
	if offset < 0 {
		offset = 0
	}

	var total int
	if err := s.rdb.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM sources
		WHERE type = ? AND enabled = 1 AND tier IN ('l1', 'l2_js', 'needs_js')
		  AND COALESCE(probe_status, '') NOT IN ('blocked', 'unreachable')`,
		sourceTypeLegado).Scan(&total); err != nil {
		return nil, 0, err
	}
	if total == 0 {
		return nil, 0, nil
	}
	// 偏移超过池子就绕回开头，别出现「第 30 次搜索一条源都不跑」
	offset %= total

	rows, err := s.rdb.QueryContext(ctx, `
		SELECT id, name, url, COALESCE(config, ''), COALESCE(weight, 0), COALESCE(probe_status, '')
		FROM sources
		WHERE type = ? AND enabled = 1 AND tier IN ('l1', 'l2_js', 'needs_js')
		  AND COALESCE(probe_status, '') NOT IN ('blocked', 'unreachable')
		ORDER BY
			CASE WHEN COALESCE(hits, 0) > 0 THEN 0 ELSE 1 END,
			CASE COALESCE(probe_status, '')
				WHEN 'ok' THEN 0
				WHEN 'unprobed' THEN 1
				WHEN '' THEN 1
				ELSE 2
			END,
			COALESCE(hits, 0) DESC,
			CASE tier WHEN 'l1' THEN 0 ELSE 1 END,
			COALESCE(weight, 0) DESC,
			id ASC
		LIMIT ? OFFSET ?`, sourceTypeLegado, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	out := make([]SearchSource, 0, limit)
	for rows.Next() {
		var r SearchSource
		if err := rows.Scan(&r.ID, &r.Name, &r.URL, &r.Config, &r.Weight, &r.ProbeStatus); err != nil {
			return nil, 0, err
		}
		out = append(out, r)
	}
	return out, total, rows.Err()
}

// RecordSourceHit 记一次「这条源真的搜出了结果」。
// 只增不减：站点偶尔抽风不该把一条好源的功劳抹掉，真有问题的源会被熔断/停用。
func (s *Store) RecordSourceHit(ctx context.Context, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	now := time.Now().Unix()
	for _, id := range ids {
		if _, err := s.db.ExecContext(ctx,
			`UPDATE sources SET hits = COALESCE(hits, 0) + 1, last_hit_at = ? WHERE id = ?`, now, id); err != nil {
			return err
		}
	}
	return nil
}

// GetSourceConfig 按 id 取一条源的原始配置，供单源调试用。
func (s *Store) GetSourceConfig(ctx context.Context, id int64) (name, url, config string, err error) {
	row := s.rdb.QueryRowContext(ctx,
		`SELECT name, url, COALESCE(config, '') FROM sources WHERE id = ? AND type = ?`, id, sourceTypeLegado)
	switch err = row.Scan(&name, &url, &config); {
	case errors.Is(err, sql.ErrNoRows):
		return "", "", "", ErrNotFound
	default:
		return name, url, config, err
	}
}

// RuleCheckTarget 是待做规则体检的一条源。
type RuleCheckTarget struct {
	ID     int64
	Name   string
	Config string
}

// RuleCheck 是一次体检的结果。
type RuleCheck struct {
	ID      int64
	Status  string // ok | empty | fail
	Hits    int
	Error   string
	Keyword string
}

// RuleCheckTargets 挑出这一轮要体检的源。
//
// 排序意图：先测没测过的，再测上次抽到空结果的，最后重测失败或已通过的。
// 取 l1 与 l2_js（含 @js/<js> 的源，引擎现在能跑）；incomplete 缺关键规则，跑了也没含义。
// needs_js 是旧版本评级的存量值，等价于 l2_js，一并纳入。
func (s *Store) RuleCheckTargets(ctx context.Context, ids []int64, limit int) ([]RuleCheckTarget, error) {
	if limit <= 0 {
		limit = 8
	}
	if limit > 30 {
		limit = 30
	}
	q := `SELECT id, name, COALESCE(config, '') FROM sources
		WHERE type = ? AND tier IN ('l1', 'l2_js', 'needs_js')`
	args := []any{sourceTypeLegado}
	if len(ids) > 0 {
		ph := make([]string, len(ids))
		for i, id := range ids {
			ph[i] = "?"
			args = append(args, id)
		}
		q += ` AND id IN (` + strings.Join(ph, ",") + `)`
	}
	q += ` ORDER BY
			CASE COALESCE(rule_status, '')
				WHEN '' THEN 0
				WHEN 'empty' THEN 1
				WHEN 'fail' THEN 2
				ELSE 3
			END,
			COALESCE(rule_tested_at, 0) ASC,
			COALESCE(weight, 0) DESC,
			id ASC
		LIMIT ?`
	args = append(args, limit)

	rows, err := s.rdb.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]RuleCheckTarget, 0, limit)
	for rows.Next() {
		var t RuleCheckTarget
		if err := rows.Scan(&t.ID, &t.Name, &t.Config); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// RuleCheckRemaining 统计还有多少条可执行源没做过体检（l1 与 l2_js）。
func (s *Store) RuleCheckRemaining(ctx context.Context) (int, error) {
	var n int
	err := s.rdb.QueryRowContext(ctx,
		`SELECT COUNT(1) FROM sources WHERE type = ? AND tier IN ('l1', 'l2_js', 'needs_js') AND COALESCE(rule_status, '') = ''`,
		sourceTypeLegado).Scan(&n)
	return n, err
}

// SaveRuleChecks 批量写回体检结果。
func (s *Store) SaveRuleChecks(ctx context.Context, checks []RuleCheck) error {
	if len(checks) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	now := time.Now().Unix()
	for _, c := range checks {
		if _, err := tx.ExecContext(ctx, `UPDATE sources
			SET rule_status = ?, rule_hits = ?, rule_error = ?, rule_keyword = ?, rule_tested_at = ?
			WHERE id = ? AND type = ?`,
			c.Status, c.Hits, truncate(c.Error, 300), c.Keyword, now, c.ID, sourceTypeLegado); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// ProbeTarget 是待探测的站点。
type ProbeTarget struct {
	ID  int64
	URL string
}

// ProbeTargets 取出需要探测的源；ids 为空表示全部启用中的源。
func (s *Store) ProbeTargets(ctx context.Context, ids []int64) ([]ProbeTarget, error) {
	q := `SELECT id, url FROM sources WHERE type = ? AND url <> ''`
	args := []any{sourceTypeLegado}
	if len(ids) > 0 {
		placeholders := make([]string, len(ids))
		for i, id := range ids {
			placeholders[i] = "?"
			args = append(args, id)
		}
		q += ` AND id IN (` + strings.Join(placeholders, ",") + `)`
	} else {
		q += ` AND enabled = 1`
	}
	// 「继续探测（剩 N）」要真的往前推进：按上次探测时间从旧到新排，
	// 没探测过的排最前。原来没有 ORDER BY，SQLite 按 rowid 返回，
	// 每次点都重探同一批前 200 条，后面的一直轮不到。
	q += ` ORDER BY (last_probe_at IS NULL) DESC, last_probe_at ASC, id ASC`

	rows, err := s.rdb.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]ProbeTarget, 0, 64)
	for rows.Next() {
		var t ProbeTarget
		if err := rows.Scan(&t.ID, &t.URL); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// ProbeUpdate 是一次探测的结果。
type ProbeUpdate struct {
	ID        int64
	Status    string
	LatencyMS int64
	Score     float64
}

// probeLogRetention 是探测日志的保留时长。表里只用来复盘「什么时候探过、
// 通没通」，超过一周的没有价值，留着只会把库撑大。
const probeLogRetention = 7 * 24 * time.Hour

func (s *Store) SaveProbes(ctx context.Context, updates []ProbeUpdate) error {
	if len(updates) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	now := time.Now().Unix()
	for _, u := range updates {
		if _, err := tx.ExecContext(ctx,
			`UPDATE sources SET probe_status = ?, probe_latency_ms = ?, health_score = ?, last_probe_at = ?
			 WHERE id = ?`, u.Status, u.LatencyMS, u.Score, now, u.ID); err != nil {
			return fmt.Errorf("保存探测结果失败: %w", err)
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO probe_logs (source_id, stage, ok, latency_ms, created_at) VALUES (?, 'reach', ?, ?, ?)`,
			u.ID, boolInt(u.Status == "ok"), u.LatencyMS, now); err != nil {
			return err
		}
	}
	// 每小时最多清一次：全量探测会连着调很多次 SaveProbes，
	// 每次都删没必要，但也不能一直不删。
	last := s.probePrunedAt.Load()
	if now-last > 3600 {
		if _, err := tx.ExecContext(ctx,
			`DELETE FROM probe_logs WHERE created_at < ?`, time.Now().Add(-probeLogRetention).Unix()); err != nil {
			return err
		}
		s.probePrunedAt.Store(now)
	}
	return tx.Commit()
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// isUniqueErr 判断是否是唯一约束冲突。modernc/sqlite 的错误串形如
// "constraint failed: UNIQUE constraint failed: sources.type, sources.name (2067)"。
func isUniqueErr(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(strings.ToUpper(err.Error()), "UNIQUE CONSTRAINT")
}
