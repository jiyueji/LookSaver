package store

// 导出任务：复用 jobs 表（type='export'），payload 里放 book_source_id 与 format。
// 任务只在当前进程内跑（没有常驻 worker 池），所以进程重启时会把残留的 running 标成 failed，
// 用户重新点一次即可——比留一个永远 32% 的假进度更诚实。

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

const (
	JobTypeExport   = "export"
	JobTypeTransfer = "transfer"
	JobTypeUpload   = "upload"
	// JobTypeMedia 是二期影音下载：把某一集 / 一首歌拼成文件落到 data/downloads。
	JobTypeMedia = "mediadl"
)

// JobRow 是一条任务记录。
type JobRow struct {
	ID         int64
	Type       string
	UserID     int64
	Payload    string
	Status     string // queued | running | done | failed
	Progress   int
	Result     string // 结果统计 JSON：章数 / 失败章数 / 写入章数
	ErrorCode  string
	ErrorMsg   string
	CreatedAt  time.Time
	FinishedAt time.Time
}

// ExportPayload 是导出任务的入参。
type ExportPayload struct {
	BookSourceID int64  `json:"bookSourceId"`
	Format       string `json:"format"` // txt | epub
}

// UploadPayload 是「把导出产物推到自己网盘」任务的入参。
// 记 ExportJobID 而不是文件路径：产物按 job 号命名，路径由 api 层算，
// 库里存路径只会多一份能对不上的真相。
type UploadPayload struct {
	ExportJobID int64  `json:"exportJobId"`
	DriveID     int64  `json:"driveId"`
	Dir         string `json:"dir"`
	// Title 是这本书的名字，只为了任务中心那一行能显示「诡秘之主」而不是「（已删除的书）」：
	// 上传任务本身不需要书名，但列表要能认出它是哪一本。
	Title string `json:"title"`
	// FileName 同理：失败时文件根本没写进网盘，拿不到名字，只能靠建任务时带上。
	FileName string `json:"fileName"`
}

func (s *Store) CreateJob(ctx context.Context, jobType string, userID int64, payload any) (int64, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return 0, err
	}
	now := time.Now().Unix()
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO jobs (type, user_id, payload, status, progress, next_run_at, created_at)
		 VALUES (?, ?, ?, 'queued', 0, ?, ?)`,
		jobType, userID, string(raw), now, now)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (s *Store) UpdateJob(ctx context.Context, id int64, status string, progress int, errCode, errMsg string) error {
	finished := int64(0)
	if status == "done" || status == "failed" {
		finished = time.Now().Unix()
	}
	_, err := s.db.ExecContext(ctx,
		`UPDATE jobs SET status = ?, progress = ?,
		   error_code = CASE WHEN ? = '' THEN error_code ELSE ? END,
		   error_msg  = CASE WHEN ? = '' THEN error_msg  ELSE ? END,
		   finished_at = CASE WHEN ? = 0 THEN finished_at ELSE ? END
		 WHERE id = ?`,
		status, progress, errCode, errCode, errMsg, errMsg, finished, finished, id)
	return err
}

func (s *Store) GetJob(ctx context.Context, id int64) (JobRow, error) {
	var j JobRow
	var created, finished int64
	err := s.rdb.QueryRowContext(ctx, `
		SELECT id, type, COALESCE(user_id,0), payload, status, progress,
		       COALESCE(error_code,''), COALESCE(error_msg,''), COALESCE(result,''), created_at, COALESCE(finished_at,0)
		FROM jobs WHERE id = ?`, id).
		Scan(&j.ID, &j.Type, &j.UserID, &j.Payload, &j.Status, &j.Progress,
			&j.ErrorCode, &j.ErrorMsg, &j.Result, &created, &finished)
	if errors.Is(err, sql.ErrNoRows) {
		return j, ErrNotFound
	}
	if err != nil {
		return j, err
	}
	j.CreatedAt = time.Unix(created, 0)
	if finished > 0 {
		j.FinishedAt = time.Unix(finished, 0)
	}
	return j, nil
}

func (s *Store) ListJobs(ctx context.Context, userID int64, limit int) ([]JobRow, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	rows, err := s.rdb.QueryContext(ctx, `
		SELECT id, type, COALESCE(user_id,0), payload, status, progress,
		       COALESCE(error_code,''), COALESCE(error_msg,''), COALESCE(result,''), created_at, COALESCE(finished_at,0)
		FROM jobs WHERE user_id = ? ORDER BY id DESC LIMIT ?`, userID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]JobRow, 0, limit)
	for rows.Next() {
		var j JobRow
		var created, finished int64
		if err := rows.Scan(&j.ID, &j.Type, &j.UserID, &j.Payload, &j.Status, &j.Progress,
			&j.ErrorCode, &j.ErrorMsg, &j.Result, &created, &finished); err != nil {
			return nil, err
		}
		j.CreatedAt = time.Unix(created, 0)
		if finished > 0 {
			j.FinishedAt = time.Unix(finished, 0)
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

// UpdateJobResult 写入结果统计（成功/失败章数），不改变状态。
func (s *Store) UpdateJobResult(ctx context.Context, id int64, result string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE jobs SET result = ? WHERE id = ?`, result, id)
	return err
}

// DeleteJob 删任务记录（文件由 api 层负责删）。
func (s *Store) DeleteJob(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM jobs WHERE id = ?`, id)
	return err
}

// FailStaleJobs 在启动时清理上一次进程遗留的 queued/running 任务。
func (s *Store) FailStaleJobs(ctx context.Context) (int64, error) {
	res, err := s.db.ExecContext(ctx, `
		UPDATE jobs SET status = 'failed', error_code = 'INTERRUPTED',
		       error_msg = '服务重启，任务中断', finished_at = ?
		WHERE status IN ('queued','running') AND type IN (?, ?, ?, ?)`, time.Now().Unix(),
		JobTypeExport, JobTypeTransfer, JobTypeUpload, JobTypeMedia)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// CountJobsSince 统计某用户某类任务在 since（unix 秒）之后建了多少条。
// 配额只数用户主动发起的任务，所以用 created_at 而不是 finished_at：
// 失败的任务也消耗了抓取次数，不能让他靠「失败重试」绕过上限。
func (s *Store) CountJobsSince(ctx context.Context, userID int64, jobType string, since int64) (int, error) {
	var n int
	err := s.rdb.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM jobs WHERE user_id = ? AND type = ? AND created_at >= ?`,
		userID, jobType, since).Scan(&n)
	return n, err
}

// ErrQuotaExceeded 表示当日任务数已达上限，api 层翻成 429。
var ErrQuotaExceeded = errors.New("QUOTA_EXCEEDED")

// CreateJobLimited 与 CreateJob 一样建任务，但把「数今天已建的任务」和「插入新任务」
// 放进同一事务：并发狂点时没有 check-then-create 的窗口——不然 N 个并发请求
// 都看到 used=limit-1，一起放行，日上限形同虚设。dailyLimit <= 0 表示不限额，
// 等价于 CreateJob。since 是统计起点（当天 0 点），与 CountJobsSince 同口径。
func (s *Store) CreateJobLimited(ctx context.Context, jobType string, userID int64, payload any, dailyLimit int, since int64) (int64, error) {
	if dailyLimit <= 0 {
		return s.CreateJob(ctx, jobType, userID, payload)
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return 0, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	var used int
	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM jobs WHERE user_id = ? AND type = ? AND created_at >= ?`,
		userID, jobType, since).Scan(&used); err != nil {
		return 0, err
	}
	if used >= dailyLimit {
		return 0, ErrQuotaExceeded
	}
	now := time.Now().Unix()
	res, err := tx.ExecContext(ctx,
		`INSERT INTO jobs (type, user_id, payload, status, progress, next_run_at, created_at)
		 VALUES (?, ?, ?, 'queued', 0, ?, ?)`,
		jobType, userID, string(raw), now, now)
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	return id, tx.Commit()
}
