-- 0011_resume_playlist.sql · 续看落到服务端 + 歌单可改名排序
--
-- 为什么加列而不是塞进 progress：progress 是 0~1 的比例，只能画进度条，
-- 恢复播放还得知道「第几线路、第几集、第几秒」。四列都是整数，加列最省事。

ALTER TABLE library_item ADD COLUMN last_edition   INTEGER NOT NULL DEFAULT 0;  -- 第几条线路
ALTER TABLE library_item ADD COLUMN last_episode   INTEGER NOT NULL DEFAULT 0;  -- 第几集 / 第几章
ALTER TABLE library_item ADD COLUMN last_seconds   INTEGER NOT NULL DEFAULT 0;  -- 该集看到第几秒
ALTER TABLE library_item ADD COLUMN last_watched_at INTEGER NOT NULL DEFAULT 0; -- 最后观看时间，0 = 没看过

CREATE INDEX IF NOT EXISTS idx_lib_last_watched ON library_item(user_id, last_watched_at);