package tgsrc

// 频道内关键词搜索。
//
// t.me 的公开预览页自带搜索：`/s/<channel>?q=<关键词>` 由 Telegram 服务端过滤，
// 能命中几百条之前的老帖（实测 @BooksRealm 搜「亚特兰蒂斯」命中 4 条，
// 最早的一条是 id=1934，而频道最新 id 已经 9800+），并且支持 `?before=<id>`
// 继续往前翻。
//
// 这条能力决定了产品形态：不必把频道几万帖全抓下来再在本地搜，
// 用户在找书页搜索时，顺手在已登记的每个频道里搜一遍就够了。

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jiyueji/LookSaver/internal/sharelink"
)

// Search 在一个频道里按关键词搜索，抽出的链接结构与 Collect 一致。
//
// 与 Collect 的区别：这里「0 条结果」是正常结果（频道里确实没有这本书），
// 不返回 NoPreviewError；只有请求本身失败才算错误。
func Search(ctx context.Context, c *http.Client, base, channel, query string, pages int) (Result, error) {
	res := Result{Channel: strings.TrimPrefix(strings.TrimSpace(channel), "@")}
	query = strings.TrimSpace(query)
	if query == "" {
		return res, fmt.Errorf("搜索关键词为空")
	}
	if pages <= 0 {
		pages = 1
	}
	if pages > 5 {
		pages = 5
	}

	seen := make(map[string]bool, 32)
	before := int64(0)
	for page := 1; page <= pages; page++ {
		p, err := fetchSearchPage(ctx, c, base, res.Channel, query, before)
		if err != nil {
			if page == 1 {
				return res, err
			}
			res.Errors = append(res.Errors, fmt.Sprintf("第 %d 页失败：%v", page, err))
			break
		}
		if res.Title == "" {
			res.Title = p.Title
		}
		if len(p.Posts) == 0 {
			break // 没有命中，或搜索结果已经翻到底；这一页不算进 Pages
		}
		res.Pages++
		minID := int64(0)
		for _, post := range p.Posts {
			if post.ID > res.MaxID {
				res.MaxID = post.ID
			}
			if minID == 0 || post.ID < minID {
				minID = post.ID
			}
			res.Posts++
			note := fmt.Sprintf("TG @%s #%d", res.Channel, post.ID)
			textHits := sharelink.Extract(post.Text)
			postTitle := titleFromPostText(post.Text)
			titleHint := ""
			if len(textHits) > 0 && usableTitle(textHits[0].Title) {
				titleHint = textHits[0].Title
			}
			if titleHint == "" {
				titleHint = postTitle
			}
			passHint := ""
			for _, f := range textHits {
				if passHint == "" {
					passHint = f.Passcode
				}
				t := f.Title
				if t == "" || sharelink.IsDriveLabel(t) {
					t = titleHint
				}
				addLink(&res, seen, f.URL, f.Passcode, t, note)
			}
			for _, l := range post.URLs {
				code := l.Passcode
				if code == "" {
					code = passHint
				}
				addLink(&res, seen, l.URL, code, titleHint, note)
			}
		}
		if minID == 0 || minID == before {
			break
		}
		before = minID
	}
	return res, nil
}

// fetchSearchPage 拉一页搜索结果。before > 0 表示取比它更早的命中。
// 和 FetchPage 共用同一套重试：连不上时重试，搜到 0 条是正常结果、不当失败。
func fetchSearchPage(ctx context.Context, c *http.Client, base, channel, query string, before int64) (*Page, error) {
	if base == "" {
		base = DefaultBase
	}
	u := strings.TrimRight(base, "/") + "/s/" + url.PathEscape(channel) + "?q=" + url.QueryEscape(query)
	if before > 0 {
		u += "&before=" + strconv.FormatInt(before, 10)
	}
	var lastErr error
	for attempt := 1; attempt <= fetchAttempts; attempt++ {
		if attempt > 1 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(time.Duration(300*(1<<(attempt-2))) * time.Millisecond):
			}
		}
		p, _, err := fetchOnce(ctx, c, u, base, channel)
		if err == nil {
			return p, nil
		}
		lastErr = err
		if !retryable(err) {
			return nil, err
		}
	}
	return nil, lastErr
}
