-- 让 refresh token 的撤销真的生效：改用 users.token_ver 版本号。
-- 改密 / 停用 / 账号删除 / 登出 时 token_ver + 1，旧 refresh 里带的 ver 对不上，续期直接被拒。
-- 原来的 refresh_tokens 表只有 UPDATE revoked 的语句、从没有 INSERT，所以"撤销"其实从未发生。
ALTER TABLE users ADD COLUMN token_ver INTEGER NOT NULL DEFAULT 0;
