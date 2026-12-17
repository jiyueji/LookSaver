-- 0010_library.sql · 三期：书 / 影 / 音 合并成一套「库」
--
-- 为什么合并：一本书、一部剧、一张专辑在数据上长得一模一样 ——
-- 「我收进来的一个作品 + 若干条目（章 / 集 / 曲）+ 进度 + 来源」。
-- 拆三张表等于把「已收录判断」「来源反查」「任务关联」各写三遍。
--
-- 兼容策略：books / book_sources / chapters 完全不动（阅读链路依赖它们），
-- library_item 里 kind='book' 的行用 ref_id 指回 books.id；
-- shelves 表保留为历史数据来源，之后书架读写都走 library_item。

CREATE TABLE IF NOT EXISTS library_item (
  id                INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id           INTEGER NOT NULL,
  kind              TEXT    NOT NULL,              -- book | movie | tv | variety | anime | music
  source_key        TEXT    NOT NULL,              -- 幂等键：book:<books.id> / media:<作品ID> / manual:<n>
  ref_id            INTEGER NOT NULL DEFAULT 0,    -- kind=book 时为 books.id，其余为 0
  title             TEXT    NOT NULL,
  title_norm        TEXT    NOT NULL DEFAULT '',
  subtitle          TEXT    NOT NULL DEFAULT '',   -- 作者 / 导演 / 歌手
  year              INTEGER NOT NULL DEFAULT 0,
  poster            TEXT    NOT NULL DEFAULT '',
  overview          TEXT    NOT NULL DEFAULT '',
  rating            REAL    NOT NULL DEFAULT 0,
  status            TEXT    NOT NULL DEFAULT 'want',   -- want | doing | done
  progress          REAL    NOT NULL DEFAULT 0,        -- 0~1
  total_units       INTEGER NOT NULL DEFAULT 0,        -- 章数 / 集数 / 曲目数
  scrape_state      TEXT    NOT NULL DEFAULT 'none',   -- none | pending | ok | failed
  scrape_source     TEXT    NOT NULL DEFAULT '',
  locked_fields     TEXT    NOT NULL DEFAULT '[]',     -- 用户改过、不许被刮削覆盖的字段
  source_channel_id INTEGER NOT NULL DEFAULT 0,        -- 来自哪个频道（0=搜索 / 手工）
  external_ids      TEXT    NOT NULL DEFAULT '{}',
  created_at        INTEGER NOT NULL,
  updated_at        INTEGER NOT NULL
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_lib_user_key ON library_item(user_id, source_key);
CREATE INDEX IF NOT EXISTS idx_lib_user_kind ON library_item(user_id, kind, updated_at);
CREATE INDEX IF NOT EXISTS idx_lib_ref ON library_item(ref_id);

CREATE TABLE IF NOT EXISTS library_entry (
  id        INTEGER PRIMARY KEY AUTOINCREMENT,
  item_id   INTEGER NOT NULL REFERENCES library_item(id) ON DELETE CASCADE,
  idx       INTEGER NOT NULL,
  title     TEXT    NOT NULL DEFAULT '',
  url       TEXT    NOT NULL DEFAULT '',   -- 上游播放地址；music:xxx 是占位，播放时现解析
  provider  TEXT    NOT NULL DEFAULT '',   -- 源名，用来补 Referer
  quality   TEXT    NOT NULL DEFAULT '',
  duration  INTEGER NOT NULL DEFAULT 0,
  size      INTEGER NOT NULL DEFAULT 0,
  available INTEGER NOT NULL DEFAULT 1
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_entry_uniq ON library_entry(item_id, idx);

CREATE TABLE IF NOT EXISTS playlist (
  id           INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id      INTEGER NOT NULL,
  name         TEXT    NOT NULL,
  kind         TEXT    NOT NULL DEFAULT 'local',  -- local | channel | imported
  external_ref TEXT    NOT NULL DEFAULT '',
  created_at   INTEGER NOT NULL
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_playlist_name ON playlist(user_id, name);

CREATE TABLE IF NOT EXISTS playlist_track (
  playlist_id INTEGER NOT NULL REFERENCES playlist(id) ON DELETE CASCADE,
  item_id     INTEGER NOT NULL REFERENCES library_item(id) ON DELETE CASCADE,
  idx         INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (playlist_id, item_id)
);

-- 把已有书架搬进来：一次搬完，之后书架读写都走新表。
INSERT INTO library_item (user_id, kind, source_key, ref_id, title, title_norm, subtitle, poster, overview,
                          rating, status, progress, total_units, scrape_state, created_at, updated_at)
SELECT sh.user_id, 'book', 'book:' || b.id, b.id, b.title, b.title_norm, b.author,
       COALESCE(b.cover, ''), COALESCE(b.intro, ''), COALESCE(b.rating, 0),
       CASE sh.status WHEN 'done' THEN 'done' WHEN 'reading' THEN 'doing' ELSE 'want' END,
       0,
       COALESCE((SELECT MAX(bs.chapter_count) FROM book_sources bs WHERE bs.book_id = b.id), 0),
       'none', sh.added_at, sh.added_at
FROM shelves sh
JOIN books b ON b.id = sh.book_id
WHERE NOT EXISTS (
  SELECT 1 FROM library_item li WHERE li.user_id = sh.user_id AND li.source_key = 'book:' || b.id
);

-- 频道源：一个频道只负责一类内容（小说 / 影视 / 音乐），搜索时按类型分流。
ALTER TABLE share_links ADD COLUMN kind TEXT NOT NULL DEFAULT 'book';
ALTER TABLE tg_channels ADD COLUMN kind TEXT NOT NULL DEFAULT 'book';

CREATE INDEX IF NOT EXISTS idx_share_links_kind ON share_links(kind);