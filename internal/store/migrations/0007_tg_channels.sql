-- Telegram 频道订阅：只登记「公开频道名」，不存任何凭据。
-- 抓取走 t.me/s/<channel> 的网页预览，靠 last_post_id 做增量，不重复抽老链接。
CREATE TABLE IF NOT EXISTS tg_channels (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    channel      TEXT NOT NULL UNIQUE,
    note         TEXT NOT NULL DEFAULT '',
    enabled      INTEGER NOT NULL DEFAULT 1,
    last_post_id INTEGER NOT NULL DEFAULT 0,
    last_sync_at INTEGER NOT NULL DEFAULT 0,
    last_status  TEXT NOT NULL DEFAULT '',
    last_found   INTEGER NOT NULL DEFAULT 0,
    created_at   INTEGER NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_tg_channels_enabled ON tg_channels(enabled);
