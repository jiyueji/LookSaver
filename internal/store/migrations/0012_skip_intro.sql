-- 0012_skip_intro.sql · 片头 / 片尾跳过
--
-- 采集站的片头高度统一：每部剧前 90 秒是同一段台标动画，片尾还有 3 分钟演职员表。
-- 这两段时间对追剧的人完全是浪费，而且同一部剧的每一集都一样。
--
-- 存「秒数」而不是「比例」：不同线路时长不同，比例换算会漂；秒数在多数采集站里是恒定值。
-- 0 表示没设过，播放器就不跳。

ALTER TABLE library_item ADD COLUMN skip_intro INTEGER NOT NULL DEFAULT 0; -- 起播后跳过前 N 秒
ALTER TABLE library_item ADD COLUMN skip_outro INTEGER NOT NULL DEFAULT 0; -- 结尾剩 N 秒时直接进下一集