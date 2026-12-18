package store

// 网盘分享库（share_links）。定位很明确：这不是抓取器，而是**索引**——
// 频道/群里流转的夸克分享链接先被人（或后续的 TG 抓取器）灌进来，
// 搜索时它和书源并联，同一本书合并成一张卡：能读的读，能转的转。

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/jiyueji/LookSaver/internal/sharelink"
)

// ShareLink 是一条网盘分享。
type ShareLink struct {
	ID        int64
	Title     string
	Author    string
	URL       string
	Passcode  string
	DriveType string
	SizeText  string
	Note      string
	// Origin 记录这条分享从哪来：manual（人手工贴进来）/ tg（电报频道抓来）。
	// 找书页的「网盘资源」「电报频道」两个 tab 靠它区分。
	Origin string
	// Kind 是这条分享属于哪一类：book / movie / tv / variety / anime / music。
	// 频道源按类型分流：书架只吃 book，影库只吃视频，音仓只吃 music。
	Kind string
	// Source 是这条分享从哪个频道抓来的（频道名，不带 @）；手工导入的为空。
	// 卡片上「来自 @xxx」靠它，频道改分类时回填老数据也靠它。
	Source    string
	CreatedAt time.Time
}

// OriginManual / OriginTG / OriginPanSou 是 share_links.origin 的取值。
// pansou 是「盘搜搜出来的」，跟自建频道抓的分开记：频道源页做统计时不混在一起。
const (
	OriginManual = "manual"
	OriginTG     = "tg"
	OriginPanSou = "pansou"
)

// UpsertShares 幂等写入：同一个 url 重复导入只更新标题/提取码，不重复计数。
func (s *Store) UpsertShares(ctx context.Context, items []ShareLink) (int, error) {
	if len(items) == 0 {
		return 0, nil
	}
	now := time.Now().Unix()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	stmt, err := tx.PrepareContext(ctx, `
		INSERT INTO share_links (title, author, url, passcode, drive_type, size_text, note, origin, kind, source, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(url) DO UPDATE SET
			title = CASE WHEN excluded.title <> '' THEN excluded.title ELSE share_links.title END,
			author = CASE WHEN excluded.author <> '' THEN excluded.author ELSE share_links.author END,
			passcode = CASE WHEN excluded.passcode <> '' THEN excluded.passcode ELSE share_links.passcode END,
			size_text = CASE WHEN excluded.size_text <> '' THEN excluded.size_text ELSE share_links.size_text END,
			origin = CASE WHEN excluded.origin <> '' THEN excluded.origin ELSE share_links.origin END,
			kind = CASE WHEN excluded.kind <> '' THEN excluded.kind ELSE share_links.kind END,
			source = CASE WHEN excluded.source <> '' THEN excluded.source ELSE share_links.source END,
			updated_at = excluded.updated_at`)
	if err != nil {
		return 0, err
	}
	defer stmt.Close()

	n := 0
	for _, it := range items {
		dt := it.DriveType
		if dt == "" {
			// 按链接自己认，别一律当成夸克：123、UC、天翼这些盘存不了，
			// 但标错成夸克会让「能不能转存」的判断跟着错。
			dt = sharelink.DriveOf(it.URL)
		}
		if dt == "" {
			dt = "other"
		}
		origin := it.Origin
		if origin == "" {
			origin = OriginManual
		}
		kind := it.Kind
		if kind == "" {
			kind = "book"
		}
		if _, err := stmt.ExecContext(ctx, it.Title, it.Author, it.URL, it.Passcode, dt, it.SizeText, it.Note, origin, NormalizeKind(kind), strings.TrimSpace(it.Source), now, now); err != nil {
			return n, err
		}
		n++
	}
	if err := tx.Commit(); err != nil {
		return n, err
	}
	return n, nil
}

// SearchShares 按书名/作者做子串匹配。几百到几万条的规模，LIKE 足够；
// 真到十万级再换 FTS5，不提前上复杂度。
func (s *Store) SearchShares(ctx context.Context, q string, limit, offset int) ([]ShareLink, error) {
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	if offset < 0 {
		offset = 0
	}
	// 剥书名号、按词拆分：「《胜意昭华》」和「胜意 昭华」都该命中「胜意昭华」
	q = sharelink.NormalizeQuery(q)
	if q == "" {
		return nil, nil
	}
	where, args := shareMatchClause(q)
	args = append(args, limit, offset)
	rows, err := s.rdb.QueryContext(ctx, `
		SELECT id, title, COALESCE(author,''), url, COALESCE(passcode,''), drive_type,
		       COALESCE(size_text,''), COALESCE(note,''), COALESCE(origin,'manual'), COALESCE(kind,'book'),
		       COALESCE(source,''), COALESCE(created_at,0)
		FROM share_links
		WHERE `+where+`
		ORDER BY id DESC LIMIT ? OFFSET ?`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanShares(rows)
}

// shareMatchClause 把关键词拆成词，每个词都要出现在标题或作者里。
// 单字词不参与（「的」「上」会把整库都捞出来），除非整句就只有这个词。
func shareMatchClause(q string) (string, []any) {
	toks := strings.Fields(q)
	if len(toks) <= 1 {
		like := "%" + escapeLike(q) + "%"
		return `title LIKE ? ESCAPE '\' OR author LIKE ? ESCAPE '\'`, []any{like, like}
	}
	parts := make([]string, 0, len(toks))
	args := make([]any, 0, len(toks)*2)
	for _, t := range toks {
		if len([]rune(t)) < 2 && len(toks) > 1 {
			continue
		}
		like := "%" + escapeLike(t) + "%"
		parts = append(parts, `(title LIKE ? ESCAPE '\' OR author LIKE ? ESCAPE '\')`)
		args = append(args, like, like)
	}
	if len(parts) == 0 {
		like := "%" + escapeLike(q) + "%"
		return `title LIKE ? ESCAPE '\' OR author LIKE ? ESCAPE '\'`, []any{like, like}
	}
	return strings.Join(parts, " AND "), args
}

// ListShares 给管理页用：不传 q 就是最近导入的一批。offset 用于「加载更多」。
func (s *Store) ListShares(ctx context.Context, q string, limit, offset int) ([]ShareLink, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	q = strings.TrimSpace(q)
	if q == "" {
		rows, err := s.rdb.QueryContext(ctx, `
			SELECT id, title, COALESCE(author,''), url, COALESCE(passcode,''), drive_type,
			       COALESCE(size_text,''), COALESCE(note,''), COALESCE(origin,'manual'), COALESCE(kind,'book'),
		       COALESCE(source,''), COALESCE(created_at,0)
			FROM share_links ORDER BY id DESC LIMIT ? OFFSET ?`, limit, offset)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		return scanShares(rows)
	}
	return s.SearchShares(ctx, q, limit, offset)
}

// UpdateShareFields 只改用户能改的四个字段：标题、作者、提取码、备注。
// 链接和来源盘不动 —— 改了链接就不是同一条分享了，该删了重导。
func (s *Store) UpdateShareFields(ctx context.Context, id int64, title, author, passcode, note string) error {
	res, err := s.db.ExecContext(ctx, `
		UPDATE share_links SET title = ?, author = ?, passcode = ?, note = ?
		WHERE id = ?`, strings.TrimSpace(title), strings.TrimSpace(author), strings.TrimSpace(passcode), strings.TrimSpace(note), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// CountSharesByQuery 让「带搜索词」的总数也准，前端才能判断还有没有下一页。
func (s *Store) CountSharesByQuery(ctx context.Context, q string) (int, error) {
	q = sharelink.NormalizeQuery(q)
	if q == "" {
		return s.CountShares(ctx)
	}
	where, args := shareMatchClause(q)
	var n int
	err := s.rdb.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM share_links
		WHERE `+where, args...).Scan(&n)
	return n, err
}

func (s *Store) DeleteShare(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM share_links WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// GetShare 取一条，给「编辑」用：PATCH 只传改动的字段，其余从现值兜底。
func (s *Store) GetShare(ctx context.Context, id int64) (ShareLink, bool, error) {
	row := s.rdb.QueryRowContext(ctx, `
		SELECT id, title, COALESCE(author,''), url, COALESCE(passcode,''), drive_type,
		       COALESCE(size_text,''), COALESCE(note,''), COALESCE(origin,'manual'), COALESCE(kind,'book'),
		       COALESCE(source,''), COALESCE(created_at,0)
		FROM share_links WHERE id = ?`, id)
	var it ShareLink
	var ts int64
	err := row.Scan(&it.ID, &it.Title, &it.Author, &it.URL, &it.Passcode, &it.DriveType,
		&it.SizeText, &it.Note, &it.Origin, &it.Kind, &it.Source, &ts)
	if errors.Is(err, sql.ErrNoRows) {
		return ShareLink{}, false, nil
	}
	if err != nil {
		return ShareLink{}, false, err
	}
	if ts > 0 {
		it.CreatedAt = time.Unix(ts, 0)
	}
	return it, true, nil
}

// RenameShareSource 频道改名后，把老分享的 source 一起迁到新名下。
func (s *Store) RenameShareSource(ctx context.Context, oldName, newName string) (int64, error) {
	oldName, newName = strings.TrimSpace(oldName), strings.TrimSpace(newName)
	if oldName == "" || newName == "" || oldName == newName {
		return 0, nil
	}
	res, err := s.db.ExecContext(ctx, `
		UPDATE share_links SET source = ?, updated_at = ? WHERE source = ?`,
		newName, time.Now().Unix(), oldName)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// ReclassifySharesBySource 把一个频道已经抓下来的分享批量改成新分类。
// 用户把「音乐频道」建成音乐之后，之前那批被当成书的条目得跟着改，
// 否则只有以后新抓的才对，老的还在书架里挂着。
//
// 除了 source 列，还认 note 里的「TG @频道名」：这一列是后加的，
// 老数据没填 source，但 note 里一直记着是哪个频道抓的。
func (s *Store) ReclassifySharesBySource(ctx context.Context, source, kind string) (int64, error) {
	source = strings.TrimSpace(source)
	if source == "" {
		return 0, nil
	}
	res, err := s.db.ExecContext(ctx, `
		UPDATE share_links SET kind = ?, updated_at = ?
		WHERE (source = ? OR note LIKE ?) AND kind <> ?`,
		NormalizeKind(kind), time.Now().Unix(), source, "%@"+source+"%", NormalizeKind(kind))
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}

func (s *Store) CountShares(ctx context.Context) (int, error) {
	var n int
	err := s.rdb.QueryRowContext(ctx, `SELECT COUNT(*) FROM share_links`).Scan(&n)
	return n, err
}

func scanShares(rows *sql.Rows) ([]ShareLink, error) {
	out := make([]ShareLink, 0, 16)
	for rows.Next() {
		var it ShareLink
		var created int64
		if err := rows.Scan(&it.ID, &it.Title, &it.Author, &it.URL, &it.Passcode,
			&it.DriveType, &it.SizeText, &it.Note, &it.Origin, &it.Kind, &it.Source, &created); err != nil {
			return nil, err
		}
		it.CreatedAt = time.Unix(created, 0)
		out = append(out, it)
	}
	return out, rows.Err()
}

// escapeLike 把用户输入里的 % _ \ 转义，避免「搜 % 全命中」。
func escapeLike(s string) string {
	s = strings.ReplaceAll(s, "\\", "\\\\")
	s = strings.ReplaceAll(s, "%", "\\%")
	s = strings.ReplaceAll(s, "_", "\\_")
	return s
}
