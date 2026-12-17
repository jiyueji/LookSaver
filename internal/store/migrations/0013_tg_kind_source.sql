-- 频道分类：book（书籍）/ video（影视）/ music（音乐）。
-- 抓来的分享按频道分类落 kind；以前一律落 book，音乐/影视频道里的帖子
-- 会被当成书混进书架结果里。
ALTER TABLE tg_channels ADD COLUMN kind TEXT NOT NULL DEFAULT 'book';

-- 这条分享是从哪个频道抓来的（频道名，不带 @）；手工导入的留空。
-- 搜索卡片上「来自 @xxx」和「改分类后回填老数据」都要靠它。
ALTER TABLE share_links ADD COLUMN source TEXT NOT NULL DEFAULT '';

CREATE INDEX IF NOT EXISTS idx_share_links_source ON share_links(source);