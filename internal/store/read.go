package store

// 阅读链路的数据层：书 ↔ 源映射、目录缓存、正文缓存、书架、进度。
//
// 一条原则：**缓存只挂在 book_sources 上**。同一本书在不同源上是不同的正文，
// 按书缓存会让"换个源继续读"读到别的站的章节；按 (源, 章节 url) 缓存才不会串。

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
	"unicode"
)

// ChapterRow 是目录里的一章（缓存行）。
type ChapterRow struct {
	Idx     int    `json:"idx"`
	Title   string `json:"title"`
	URL     string `json:"url"`
	Volume  string `json:"volume,omitempty"`
	Fetched bool   `json:"fetched"`
}

// BookSourceRef 指向「某本书在某个源上的那条记录」。
type BookSourceRef struct {
	BookSourceID  int64  `json:"bookSourceId"`
	BookID        int64  `json:"bookId"`
	SourceID      int64  `json:"sourceId"`
	BookURL       string `json:"bookUrl,omitempty"`
	Title         string `json:"title"`
	Author        string `json:"author"`
	Cover         string `json:"cover"`
	Intro         string `json:"intro"`
	LatestChapter string `json:"latestChapter"`
	ChapterCount  int    `json:"chapterCount"`
}

// ShelfItem 是书架里的一本书（含来源与进度）。
type ShelfItem struct {
	BookSourceRef
	SourceName string    `json:"sourceName"`
	ChapterIdx int       `json:"chapterIdx"`
	ScrollPct  float64   `json:"scrollPct"`
	AddedAt    time.Time `json:"addedAt"`
	LastReadAt time.Time `json:"lastReadAt,omitempty"`
}

// Fingerprint 生成书的去重指纹：书名 + 作者，去掉大小写、空白与常见标点。
// 与搜索页的合并口径保持一致，避免"搜到 3 本、书架里 2 本"。
func Fingerprint(title, author string) string {
	return normalizeForMatch(title) + "|" + normalizeForMatch(author)
}

func normalizeForMatch(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case unicode.IsSpace(r):
			continue
		case r == '《' || r == '》' || r == '（' || r == '）' || r == '(' || r == ')' ||
			r == '【' || r == '】' || r == '·' || r == '•' || r == '-' || r == '_' || r == '—':
			continue
		}
		b.WriteRune(unicode.ToLower(r))
	}
	return b.String()
}

// NormalizeKey 是 normalizeForMatch 的导出形态：三期把「标题归一化」用在
// 书 / 影 / 音三类作品上，别的地方也需要同一套口径，避免各写一份。
func NormalizeKey(s string) string { return normalizeForMatch(s) }

// UpsertBookSource 建档：books 按指纹去重、book_sources 按 (source_id,url) 去重。
// 返回 book_sources.id 与 books.id。
func (s *Store) UpsertBookSource(ctx context.Context, sourceID int64, url, title, author, cover, intro, latestChapter string, chapterCount int) (int64, int64, error) {
	title = strings.TrimSpace(title)
	author = strings.TrimSpace(author)
	if title == "" {
		return 0, 0, errors.New("书名不能为空")
	}
	if strings.TrimSpace(url) == "" {
		return 0, 0, errors.New("书籍地址不能为空")
	}
	now := time.Now().Unix()
	fp := Fingerprint(title, author)

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, err
	}
	defer func() { _ = tx.Rollback() }()

	var bookID int64
	// 同一 (源, 地址) 就是同一本书：复用已有的 book_id，顺手把书目信息修正为最新的，
	// 避免"作者清洗前后指纹不同"导致书架指向一条旧记录。
	reuse := true
	switch err := tx.QueryRowContext(ctx,
		`SELECT book_id FROM book_sources WHERE source_id = ? AND url = ?`, sourceID, url).Scan(&bookID); {
	case err == nil:
		if _, err := tx.ExecContext(ctx,
			`UPDATE books SET title = ?, title_norm = ?, author = ?, author_norm = ?,
			   cover = CASE WHEN COALESCE(cover,'') = '' THEN ? ELSE cover END,
			   intro = CASE WHEN COALESCE(intro,'') = '' THEN ? ELSE intro END,
			   updated_at = ?
			 WHERE id = ?`,
			title, normalizeForMatch(title), author, normalizeForMatch(author), cover, intro, now, bookID); err != nil {
			return 0, 0, err
		}
	case errors.Is(err, sql.ErrNoRows):
		reuse = false
	default:
		return 0, 0, err
	}

	if !reuse {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO books (title, title_norm, author, author_norm, fingerprint, cover, intro, created_at, updated_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
			 ON CONFLICT(fingerprint) DO UPDATE SET
			   updated_at = excluded.updated_at,
			   cover = CASE WHEN COALESCE(books.cover,'') = '' THEN excluded.cover ELSE books.cover END,
			   intro = CASE WHEN COALESCE(books.intro,'') = '' THEN excluded.intro ELSE books.intro END`,
			title, normalizeForMatch(title), author, normalizeForMatch(author), fp, cover, intro, now, now); err != nil {
			return 0, 0, err
		}

		if err := tx.QueryRowContext(ctx, `SELECT id FROM books WHERE fingerprint = ?`, fp).Scan(&bookID); err != nil {
			return 0, 0, err
		}
	}

	if _, err := tx.ExecContext(ctx,
		`INSERT INTO book_sources (book_id, source_id, source_book_id, url, latest_chapter, chapter_count, readable, updated_at)
		 VALUES (?, ?, '', ?, ?, ?, 1, ?)
		 ON CONFLICT(source_id, url) DO UPDATE SET
		   book_id = excluded.book_id,
		   latest_chapter = CASE WHEN excluded.latest_chapter = '' THEN book_sources.latest_chapter ELSE excluded.latest_chapter END,
		   chapter_count = CASE WHEN excluded.chapter_count = 0 THEN book_sources.chapter_count ELSE excluded.chapter_count END,
		   updated_at = excluded.updated_at`,
		bookID, sourceID, url, latestChapter, chapterCount, now); err != nil {
		return 0, 0, err
	}

	var bsID int64
	if err := tx.QueryRowContext(ctx,
		`SELECT id FROM book_sources WHERE source_id = ? AND url = ?`, sourceID, url).Scan(&bsID); err != nil {
		return 0, 0, err
	}
	return bsID, bookID, tx.Commit()
}

// SaveChapters 整体替换某条 book_sources 的目录。
// 用整体替换而不是增量 upsert：章节序号会因站点插入广告章而整体位移，增量会把新旧混在一起。
func (s *Store) SaveChapters(ctx context.Context, bookSourceID int64, chapters []ChapterRow) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `DELETE FROM chapters WHERE book_source_id = ?`, bookSourceID); err != nil {
		return err
	}
	stmt, err := tx.PrepareContext(ctx,
		`INSERT INTO chapters (book_source_id, idx, title, url, volume, word_count, fetched) VALUES (?, ?, ?, ?, ?, 0, 0)`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	for i, ch := range chapters {
		idx := ch.Idx
		if idx <= 0 {
			idx = i + 1
		}
		if _, err := stmt.ExecContext(ctx, bookSourceID, idx, ch.Title, ch.URL, nullIfEmpty(ch.Volume)); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE book_sources SET chapter_count = ?, updated_at = ? WHERE id = ?`,
		len(chapters), time.Now().Unix(), bookSourceID); err != nil {
		return err
	}
	return tx.Commit()
}

// ListChapters 读目录缓存。
func (s *Store) ListChapters(ctx context.Context, bookSourceID int64) ([]ChapterRow, error) {
	rows, err := s.rdb.QueryContext(ctx,
		`SELECT idx, title, url, COALESCE(volume,''), fetched FROM chapters WHERE book_source_id = ? ORDER BY idx`,
		bookSourceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]ChapterRow, 0, 256)
	for rows.Next() {
		var c ChapterRow
		if err := rows.Scan(&c.Idx, &c.Title, &c.URL, &c.Volume, &c.Fetched); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// GetChapter 取单章元信息（正文抓取需要它的 url）。
func (s *Store) GetChapter(ctx context.Context, bookSourceID int64, idx int) (ChapterRow, error) {
	var c ChapterRow
	err := s.rdb.QueryRowContext(ctx,
		`SELECT idx, title, url, COALESCE(volume,''), fetched FROM chapters WHERE book_source_id = ? AND idx = ?`,
		bookSourceID, idx).Scan(&c.Idx, &c.Title, &c.URL, &c.Volume, &c.Fetched)
	if errors.Is(err, sql.ErrNoRows) {
		return c, ErrNotFound
	}
	return c, err
}

// GetChapterContent 读正文缓存；第二个返回值表示是否命中。
func (s *Store) GetChapterContent(ctx context.Context, bookSourceID int64, idx int) (string, bool, error) {
	var content string
	err := s.rdb.QueryRowContext(ctx,
		`SELECT content FROM chapter_contents WHERE book_source_id = ? AND idx = ?`, bookSourceID, idx).Scan(&content)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return content, true, nil
}

// SaveChapterContent 写正文缓存并标记该章已抓。
func (s *Store) SaveChapterContent(ctx context.Context, bookSourceID int64, idx int, content string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx,
		`INSERT INTO chapter_contents (book_source_id, idx, content, fetched_at) VALUES (?, ?, ?, ?)
		 ON CONFLICT(book_source_id, idx) DO UPDATE SET content = excluded.content, fetched_at = excluded.fetched_at`,
		bookSourceID, idx, content, time.Now().Unix()); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE chapters SET fetched = 1 WHERE book_source_id = ? AND idx = ?`, bookSourceID, idx); err != nil {
		return err
	}
	return tx.Commit()
}

// LookupBookSource 按 (源, 书籍地址) 找已有映射，找不到返回 ErrNotFound。
func (s *Store) LookupBookSource(ctx context.Context, sourceID int64, url string) (int64, int64, error) {
	var bsID, bookID int64
	err := s.rdb.QueryRowContext(ctx,
		`SELECT id, book_id FROM book_sources WHERE source_id = ? AND url = ?`, sourceID, url).Scan(&bsID, &bookID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, 0, ErrNotFound
	}
	return bsID, bookID, err
}

// ListSiblingBookSources 取同一本书在其他书源上的记录，用于缺章缝合。
// 按「章节数多、最近更新」优先，缝合时先试最可能全的那个源。
func (s *Store) ListSiblingBookSources(ctx context.Context, bookID, excludeBSID int64) ([]BookSourceRef, error) {
	rows, err := s.rdb.QueryContext(ctx, `
		SELECT bs.id, b.id, bs.source_id, COALESCE(bs.url,''), b.title, b.author, COALESCE(b.cover,''), COALESCE(b.intro,''),
		       COALESCE(bs.latest_chapter,''), COALESCE(bs.chapter_count,0)
		FROM book_sources bs JOIN books b ON b.id = bs.book_id
		WHERE bs.book_id = ? AND bs.id <> ? AND COALESCE(bs.url,'') <> ''
		ORDER BY COALESCE(bs.chapter_count,0) DESC, bs.updated_at DESC`, bookID, excludeBSID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []BookSourceRef
	for rows.Next() {
		var r BookSourceRef
		if err := rows.Scan(&r.BookSourceID, &r.BookID, &r.SourceID, &r.BookURL, &r.Title, &r.Author,
			&r.Cover, &r.Intro, &r.LatestChapter, &r.ChapterCount); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// GetBookSourceRef 取一条 book_sources 及其所属书的信息。
func (s *Store) GetBookSourceRef(ctx context.Context, bsID int64) (BookSourceRef, error) {
	var ref BookSourceRef
	err := s.rdb.QueryRowContext(ctx, `
		SELECT bs.id, b.id, bs.source_id, COALESCE(bs.url,''), b.title, b.author, COALESCE(b.cover,''), COALESCE(b.intro,''),
		       COALESCE(bs.latest_chapter,''), COALESCE(bs.chapter_count,0)
		FROM book_sources bs JOIN books b ON b.id = bs.book_id WHERE bs.id = ?`, bsID).
		Scan(&ref.BookSourceID, &ref.BookID, &ref.SourceID, &ref.BookURL, &ref.Title, &ref.Author,
			&ref.Cover, &ref.Intro, &ref.LatestChapter, &ref.ChapterCount)
	if errors.Is(err, sql.ErrNoRows) {
		return ref, ErrNotFound
	}
	return ref, err
}

// SetBookTitleIfPlaceholder 只在书名还是占位值时覆盖。
//
// 为什么需要：从搜索页直接下载的书，如果库里早有记录（之前从阅读页建过档、当时详情页
// 规则失配留下了「未命名」），ensureBookRecord 的快路径会直接复用旧记录，搜索页带过来的
// 真实书名就被丢掉了——结果任务列表、导出文件名全是「未命名」。这里给一条只修占位值的
// 通道：真书名一旦有了，就再也不该被覆盖成别的（不同源对同一本书可能叫法不同）。
func (s *Store) SetBookTitleIfPlaceholder(ctx context.Context, bsID int64, title string) error {
	title = strings.TrimSpace(title)
	if title == "" || title == "未命名" {
		return nil
	}
	_, err := s.db.ExecContext(ctx, `
		UPDATE books SET title = ?, title_norm = ?, updated_at = ?
		WHERE (title = '' OR title = '未命名')
		  AND id = (SELECT book_id FROM book_sources WHERE id = ?)`,
		title, normalizeForMatch(title), time.Now().Unix(), bsID)
	return err
}

// AddShelf 把书放进书架（幂等）。
//
// 三期起书架不再写 shelves 表，而是写 library_item(kind='book')：
// 书架就是「库里的书」，和影库、音仓同一张表，只是 kind 不同。
// shelves 表保留为历史数据，迁移时已经把里面的行搬过来了。
func (s *Store) AddShelf(ctx context.Context, userID, bookID int64) error {
	var title, author, cover, intro string
	var rating float64
	err := s.rdb.QueryRowContext(ctx,
		`SELECT title, COALESCE(author,''), COALESCE(cover,''), COALESCE(intro,''), COALESCE(rating,0)
		 FROM books WHERE id = ?`, bookID).Scan(&title, &author, &cover, &intro, &rating)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	var units int
	if err := s.rdb.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(chapter_count),0) FROM book_sources WHERE book_id = ?`, bookID).Scan(&units); err != nil {
		return err
	}
	now := time.Now().Unix()
	_, err = s.db.ExecContext(ctx, `
		INSERT INTO library_item (user_id, kind, source_key, ref_id, title, title_norm, subtitle,
			poster, overview, rating, status, progress, total_units, scrape_state, created_at, updated_at)
		VALUES (?, 'book', ?, ?, ?, ?, ?, ?, ?, ?, 'doing', 0, ?, 'none', ?, ?)
		ON CONFLICT(user_id, source_key) DO UPDATE SET updated_at = excluded.updated_at`,
		userID, "book:"+itoa(bookID), bookID, title, normalizeForMatch(title), author,
		cover, intro, rating, units, now, now)
	return err
}

// ListShelf 书架列表：每本书带上默认阅读源、进度与来源名。
// 数据源是 library_item(kind='book')，正文链路仍走 books / book_sources。
func (s *Store) ListShelf(ctx context.Context, userID int64) ([]ShelfItem, error) {
	rows, err := s.rdb.QueryContext(ctx, `
		SELECT b.id, b.title, b.author, COALESCE(b.cover,''), COALESCE(b.intro,''),
		       li.created_at,
		       COALESCE(bs.id, 0), COALESCE(bs.source_id, 0), COALESCE(bs.url,''), COALESCE(bs.latest_chapter,''), COALESCE(bs.chapter_count, 0),
		       COALESCE(src.name, ''),
		       COALESCE(rp.chapter_idx, 0), COALESCE(rp.scroll_pct, 0), COALESCE(rp.updated_at, 0)
		FROM library_item li
		JOIN books b ON b.id = li.ref_id
		LEFT JOIN read_progress rp ON rp.user_id = li.user_id AND rp.book_id = b.id
		LEFT JOIN book_sources bs ON bs.id = COALESCE(
			/* 上次读的是哪个源就用哪个源：换过源的书，按「最近更新」挑会挑回老源，书架点继续读就跳错地方 */
			(SELECT bs3.id FROM book_sources bs3 WHERE bs3.id = rp.book_source_id LIMIT 1),
			(SELECT bs2.id FROM book_sources bs2 WHERE bs2.book_id = b.id ORDER BY bs2.readable DESC, bs2.updated_at DESC LIMIT 1)
		)
		LEFT JOIN sources src ON src.id = bs.source_id
		WHERE li.user_id = ? AND li.kind = 'book' AND li.ref_id > 0
		ORDER BY COALESCE(rp.updated_at, li.updated_at) DESC, li.created_at DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]ShelfItem, 0, 32)
	for rows.Next() {
		var it ShelfItem
		var added, readAt int64
		if err := rows.Scan(&it.BookID, &it.Title, &it.Author, &it.Cover, &it.Intro, &added,
			&it.BookSourceID, &it.SourceID, &it.BookURL, &it.LatestChapter, &it.ChapterCount,
			&it.SourceName, &it.ChapterIdx, &it.ScrollPct, &readAt); err != nil {
			return nil, err
		}
		it.AddedAt = time.Unix(added, 0)
		if readAt > 0 {
			it.LastReadAt = time.Unix(readAt, 0)
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// RemoveShelf 从书架移除（只影响当前用户，不删书本身）。
func (s *Store) RemoveShelf(ctx context.Context, userID, bookID int64) error {
	// 前端弹窗明确说「阅读进度会一起清掉」，那就真清：只删条目的话，
	// 重新加回书架会从上次那一章继续，承诺对不上。
	if _, err := s.db.ExecContext(ctx,
		`DELETE FROM library_item WHERE user_id = ? AND kind = 'book' AND source_key = ?`,
		userID, "book:"+itoa(bookID)); err != nil {
		return err
	}
	// shelves 是历史表，顺手一起清，避免老数据被别的查询读到
	if _, err := s.db.ExecContext(ctx, `DELETE FROM shelves WHERE user_id = ? AND book_id = ?`, userID, bookID); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM read_progress WHERE user_id = ? AND book_id = ?`, userID, bookID)
	return err
}

// SaveProgress 记录阅读进度。scroll_pct 为 0~1。
func (s *Store) SaveProgress(ctx context.Context, userID, bookID, bookSourceID int64, chapterIdx int, scrollPct float64) error {
	if scrollPct < 0 {
		scrollPct = 0
	}
	if scrollPct > 1 {
		scrollPct = 1
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO read_progress (user_id, book_id, book_source_id, chapter_idx, scroll_pct, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?)
		 ON CONFLICT(user_id, book_id) DO UPDATE SET
		   book_source_id = excluded.book_source_id,
		   chapter_idx = excluded.chapter_idx,
		   scroll_pct = excluded.scroll_pct,
		   updated_at = excluded.updated_at`,
		userID, bookID, nullIfZero(bookSourceID), chapterIdx, scrollPct, time.Now().Unix())
	return err
}

// GetProgress 读进度，没有记录时返回零值。
func (s *Store) GetProgress(ctx context.Context, userID, bookID int64) (bookSourceID int64, chapterIdx int, scrollPct float64, err error) {
	err = s.rdb.QueryRowContext(ctx,
		`SELECT COALESCE(book_source_id,0), chapter_idx, scroll_pct FROM read_progress WHERE user_id = ? AND book_id = ?`,
		userID, bookID).Scan(&bookSourceID, &chapterIdx, &scrollPct)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, 0, 0, nil
	}
	return bookSourceID, chapterIdx, scrollPct, err
}

func nullIfEmpty(s string) any {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return s
}

func nullIfZero(n int64) any {
	if n == 0 {
		return nil
	}
	return n
}
