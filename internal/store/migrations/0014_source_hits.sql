-- 书源命中统计：以前搜索永远只跑固定的前 24 条（按 probe/tier/weight 排序），
-- 库里两千多条源里 99% 一辈子轮不到。这里记两件事：
--   hits        这条源真正搜出过结果的次数（解析成功但零结果不算）
--   last_hit_at 最近一次出结果的时间（用来让"很久没出结果"的源自然下沉）
-- 排序改成「先按是否出过结果、再按命中率、最后按原来的 probe/tier」，
-- 再配合 API 层的轮转偏移，保证长尾源也能被轮到。
ALTER TABLE sources ADD COLUMN hits INTEGER NOT NULL DEFAULT 0;
ALTER TABLE sources ADD COLUMN last_hit_at INTEGER NOT NULL DEFAULT 0;
