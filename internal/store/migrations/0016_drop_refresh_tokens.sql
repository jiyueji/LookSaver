-- 删除 refresh_tokens 死表：这张表从 0001 建出来后只有 UPDATE revoked 的语句、
-- 从来没有 INSERT（见 0009 的说明），实际的吊销一直由 users.token_ver 承担。
-- 留着它只是让每个读 schema 的人多困惑一次。
DROP TABLE IF EXISTS refresh_tokens;
