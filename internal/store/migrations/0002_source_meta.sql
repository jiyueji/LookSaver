-- 0002_source_meta.sql · 书源导入需要的扩展字段
-- 说明：0001 的 sources 表只存了 config 与健康分，导入器需要按 URL 去重、
-- 按规则等级筛选，因此补充 url / tier / probe_* 几列。

ALTER TABLE sources ADD COLUMN url TEXT NOT NULL DEFAULT '';
ALTER TABLE sources ADD COLUMN tier TEXT NOT NULL DEFAULT 'unknown';
ALTER TABLE sources ADD COLUMN probe_status TEXT NOT NULL DEFAULT 'unprobed';
ALTER TABLE sources ADD COLUMN probe_latency_ms INTEGER;
ALTER TABLE sources ADD COLUMN rule_meta TEXT NOT NULL DEFAULT '{}';

CREATE INDEX IF NOT EXISTS idx_source_tier ON sources(type, tier);
CREATE INDEX IF NOT EXISTS idx_source_url ON sources(type, url);
