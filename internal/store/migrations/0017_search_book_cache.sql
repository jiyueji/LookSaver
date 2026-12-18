-- 搜索聚合结果按用户缓存最近 300 本，让 /book/:key 深链在换设备、
-- 清 localStorage 或从聊天里直接打开时还能回查。
-- 只存前端详情页需要的 JSON，不参与书源/章节关系，清理时整行删。
CREATE TABLE IF NOT EXISTS search_books (
  user_id    INTEGER NOT NULL,
  key        TEXT NOT NULL,
  data       TEXT NOT NULL,
  updated_at INTEGER NOT NULL,
  PRIMARY KEY (user_id, key)
);
CREATE INDEX IF NOT EXISTS idx_search_books_user_time
  ON search_books(user_id, updated_at DESC);
