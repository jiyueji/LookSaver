-- 探测日志按时间清理：没有这个索引，DELETE 会全表扫。
CREATE INDEX IF NOT EXISTS idx_probe_created ON probe_logs(created_at);
