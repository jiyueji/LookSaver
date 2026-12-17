-- 网盘账号：0001 建表时没有「什么时候绑的 / 什么时候校验过」，
-- 前端要显示「3 分钟前校验通过」，所以补两列；同一账号同一网盘只允许绑一个。
ALTER TABLE drive_accounts ADD COLUMN created_at INTEGER NOT NULL DEFAULT 0;
ALTER TABLE drive_accounts ADD COLUMN checked_at INTEGER;

CREATE UNIQUE INDEX IF NOT EXISTS idx_da_uniq ON drive_accounts(owner_user_id, drive_type);
