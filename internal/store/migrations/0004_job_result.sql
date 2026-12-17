-- 导出任务结果统计：成功章数、失败章数、文件字节数。
-- 单独一列而不是塞进 error_msg：失败章数在「任务成功」时也需要展示。
ALTER TABLE jobs ADD COLUMN result TEXT NOT NULL DEFAULT '';
