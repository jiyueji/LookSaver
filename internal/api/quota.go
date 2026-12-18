package api

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/jiyueji/LookSaver/internal/store"
)

// 配额：每账号每天能发起多少次导出、多少次转存。
//
// 为什么按「任务条数」而不是字节数：导出一次可能只有 200 章的小书，
// 也可能是 1 万章的大部头，但真正压垮源站和本机的是「同时抓多少个站」。
// 条数好解释、好配置（LOOKSAVER_DAILY_*_LIMIT），用户也不会觉得被暗中算计。
//
// 0 = 不限：单机自用的人不该被限制；把链接发给朋友时才需要打开。

// quotaSince 取「今天 0 点」的本地时间戳：按自然日算，比滚动 24 小时好理解。
func quotaSince(now time.Time) int64 {
	y, m, d := now.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, now.Location()).Unix()
}

// checkQuota 超限时写 429 并返回 false。limit <= 0 直接放行。
func (s *Server) checkQuota(w http.ResponseWriter, r *http.Request, userID int64, jobType string, limit int, label string) bool {
	if limit <= 0 {
		return true
	}
	used, err := s.st.CountJobsSince(r.Context(), userID, jobType, quotaSince(time.Now()))
	if err != nil {
		// 数不出来不让用户卡住：放行比误拦好，代价只是这一次可能多跑
		return true
	}
	if used >= limit {
		writeErr(w, r, http.StatusTooManyRequests, "QUOTA_EXCEEDED",
			"今天的"+label+"次数已用完（"+itoa(used)+"/"+itoa(limit)+"），明天再来；管理员可调 LOOKSAVER_DAILY_"+quotaEnvSuffix(jobType)+"_LIMIT")
		return false
	}
	return true
}

// createJobLimited 是配额的权威闸门：把「数今天的任务」和「插入新任务」放进
// 同一事务（store.CreateJobLimited），并发请求没有 check-then-create 的窗口。
// checkQuota 仍保留做干活之前的前置报错；真被抢完名额时在这里翻成 429。
func (s *Server) createJobLimited(w http.ResponseWriter, r *http.Request, userID int64, jobType string, limit int, label string, payload any) (int64, bool) {
	id, err := s.st.CreateJobLimited(r.Context(), jobType, userID, payload, limit, quotaSince(time.Now()))
	if err == nil {
		return id, true
	}
	if errors.Is(err, store.ErrQuotaExceeded) {
		used, _ := s.st.CountJobsSince(r.Context(), userID, jobType, quotaSince(time.Now()))
		writeErr(w, r, http.StatusTooManyRequests, "QUOTA_EXCEEDED",
			"今天的"+label+"次数已用完（"+itoa(used)+"/"+itoa(limit)+"），明天再来；管理员可调 LOOKSAVER_DAILY_"+quotaEnvSuffix(jobType)+"_LIMIT")
		return 0, false
	}
	writeErr(w, r, http.StatusInternalServerError, "DB_ERROR", "创建任务失败")
	return 0, false
}

// dailyUsage 给设置页展示用：每个账号今天的用量。
func (s *Server) dailyUsage(ctx context.Context, userID int64) map[string]int {
	since := quotaSince(time.Now())
	out := map[string]int{"exports": 0, "transfers": 0}
	if n, err := s.st.CountJobsSince(ctx, userID, store.JobTypeExport, since); err == nil {
		out["exports"] = n
	}
	if n, err := s.st.CountJobsSince(ctx, userID, store.JobTypeTransfer, since); err == nil {
		out["transfers"] = n
	}
	return out
}

func quotaEnvSuffix(jobType string) string {
	switch jobType {
	case store.JobTypeTransfer:
		return "TRANSFER"
	case store.JobTypeExport:
		return "EXPORT"
	case store.JobTypeMedia:
		return "MEDIA"
	default:
		return "TASK"
	}
}

// itoa 只是为了让上面的错误文案不用 fmt.Sprintf 拼一串。
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}
