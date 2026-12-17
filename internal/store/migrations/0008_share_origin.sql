-- 分享的来源：manual（人手工贴进来的）/ tg（频道抓来的）。
-- 找书页的二级 tab 要按来源切，「网盘资源」和「电报频道」得能分得开，
-- 不然电报抓来的几百条和手工贴的混在一起，用户没法判断这批链接还新鲜不新鲜。
ALTER TABLE share_links ADD COLUMN origin TEXT NOT NULL DEFAULT 'manual';

CREATE INDEX IF NOT EXISTS idx_share_links_origin ON share_links(origin);
