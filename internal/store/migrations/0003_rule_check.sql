-- 规则体检：用真实关键词跑一次 searchUrl，记录这条源到底能不能搜出书。
-- 与 probe_status（只探站点根地址是否可达）互补：可达 ≠ 规则能解析。
ALTER TABLE sources ADD COLUMN rule_status TEXT NOT NULL DEFAULT '';
ALTER TABLE sources ADD COLUMN rule_hits INTEGER NOT NULL DEFAULT 0;
ALTER TABLE sources ADD COLUMN rule_error TEXT NOT NULL DEFAULT '';
ALTER TABLE sources ADD COLUMN rule_keyword TEXT NOT NULL DEFAULT '';
ALTER TABLE sources ADD COLUMN rule_tested_at INTEGER;

CREATE INDEX idx_source_rule ON sources(rule_status);
CREATE INDEX idx_source_rule_tested ON sources(rule_tested_at);
