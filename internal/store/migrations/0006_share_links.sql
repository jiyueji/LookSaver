-- 网盘分享库：把「别人分享在频道/群里的夸克链接」变成一条可搜索的资源。
-- 搜索时它和书源并联，同一本书会被合并成一张卡：左边能读，右边能转存。
CREATE TABLE IF NOT EXISTS share_links (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    title       TEXT    NOT NULL,
    author      TEXT    NOT NULL DEFAULT '',
    url         TEXT    NOT NULL,
    passcode    TEXT    NOT NULL DEFAULT '',
    drive_type  TEXT    NOT NULL DEFAULT 'quark',
    size_text   TEXT    NOT NULL DEFAULT '',
    note        TEXT    NOT NULL DEFAULT '',
    created_at  INTEGER NOT NULL,
    updated_at  INTEGER NOT NULL
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_share_links_url   ON share_links(url);
CREATE INDEX        IF NOT EXISTS idx_share_links_title ON share_links(title);
