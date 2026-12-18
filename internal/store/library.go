package store

// 三期「库」的存储层：书 / 影 / 音共用 library_item + library_entry。
//
// 设计取舍：
//   - 一个作品一行（library_item），条目（章 / 集 / 曲）在 library_entry；
//   - 幂等键是 (user_id, source_key)：同一部片子重复「入库」只是刷新，不会多一张卡；
//   - 书籍的正文仍在 books / book_sources / chapters，这里只存引用（ref_id）；
//   - 播放地址落库（library_entry.url）而不是只放内存缓存：
//     二期的作品缓存 1 小时就没了、进程一重启也没了，影库里存的片子必须还能播。

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"
	"time"
)

// itoa 只在本包的 SQL 拼接里用：source_key 形如 book:<id>。
func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// 作品状态
const (
	LibWant  = "want"
	LibDoing = "doing"
	LibDone  = "done"
)

// 刮削状态
const (
	ScrapeNone    = "none"
	ScrapePending = "pending"
	ScrapeOK      = "ok"
	ScrapeFailed  = "failed"
)

// LibraryItem 是「我收进来的一个作品」。
// 字段都带 json tag：它会被直接嵌进接口响应，前端按小驼峰读。
type LibraryItem struct {
	ID              int64     `json:"id"`
	UserID          int64     `json:"userId"`
	Kind            string    `json:"kind"`
	SourceKey       string    `json:"sourceKey"`
	RefID           int64     `json:"refId"`
	Title           string    `json:"title"`
	TitleNorm       string    `json:"-"`
	Subtitle        string    `json:"subtitle"`
	Year            int       `json:"year"`
	Poster          string    `json:"poster"`
	Overview        string    `json:"overview"`
	Rating          float64   `json:"rating"`
	Status          string    `json:"status"`
	Progress        float64   `json:"progress"`
	TotalUnits      int       `json:"totalUnits"`
	ScrapeState     string    `json:"scrapeState"`
	ScrapeSource    string    `json:"scrapeSource"`
	LockedFields    string    `json:"-"`
	SourceChannelID int64     `json:"sourceChannelId"`
	ExternalIDs     string    `json:"-"`
	CreatedAt       time.Time `json:"createdAt"`
	UpdatedAt       time.Time `json:"updatedAt"`

	// 续播：上次看到第几条线路、第几集、第几秒。0 表示没看过。
	// 存在服务端而不是浏览器，是为了换设备、换浏览器还能接着看。
	LastEdition   int `json:"lastEdition"`
	LastEpisode   int `json:"lastEpisode"`
	LastSeconds   int `json:"lastSeconds"`
	LastWatchedAt int `json:"lastWatchedAt"`

	// 列表用：数一下有几个条目，前端显示「12 集 / 8 章」不用再发一次请求
	Entries int `json:"entries"`

	// MediaID 是从 source_key（media:<作品ID>）里拆出来的，
	// 不入库：前端拿它去播放页 / 上报进度，书籍行为空。
	MediaID string `json:"mediaId,omitempty"`
}

// LibraryEntry 是一章 / 一集 / 一首歌。
type LibraryEntry struct {
	ID        int64
	ItemID    int64
	Idx       int
	Title     string
	URL       string
	Provider  string
	Quality   string
	Duration  int
	Size      int64
	Available bool
}

// LibraryFilter 是列表筛选。Kind 为空表示全部。
type LibraryFilter struct {
	Kinds  []string
	Status string
	Query  string
	Sort   string // recent | title | rating | year
	Limit  int
	Offset int
}

// IsVideoKind 判断是否属于影库。
func IsVideoKind(kind string) bool {
	switch kind {
	case "movie", "tv", "variety", "anime":
		return true
	}
	return false
}

// NormalizeKind 把外部传来的写法收敛到六个取值，脏数据一律当 book 处理。
func NormalizeKind(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "movie", "film":
		return "movie"
	case "tv", "series":
		return "tv"
	case "variety":
		return "variety"
	case "anime":
		return "anime"
	case "music", "audio":
		return "music"
	case "book", "":
		return "book"
	}
	return "book"
}

func scanLibraryItem(sc interface {
	Scan(dest ...any) error
}) (LibraryItem, error) {
	var it LibraryItem
	var created, updated int64
	err := sc.Scan(&it.ID, &it.UserID, &it.Kind, &it.SourceKey, &it.RefID, &it.Title, &it.TitleNorm,
		&it.Subtitle, &it.Year, &it.Poster, &it.Overview, &it.Rating, &it.Status, &it.Progress,
		&it.TotalUnits, &it.ScrapeState, &it.ScrapeSource, &it.LockedFields, &it.SourceChannelID,
		&it.ExternalIDs, &created, &updated, &it.Entries,
		&it.LastEdition, &it.LastEpisode, &it.LastSeconds, &it.LastWatchedAt)
	if err != nil {
		return LibraryItem{}, err
	}
	it.CreatedAt = time.Unix(created, 0)
	it.UpdatedAt = time.Unix(updated, 0)
	// 只有影音行才有 mediaId；书是 book:<id>，前缀不对就留空，
	// 否则前端会拿 "book:2" 去当播放页的 id。
	if strings.HasPrefix(it.SourceKey, "media:") {
		it.MediaID = strings.TrimPrefix(it.SourceKey, "media:")
	}
	return it, nil
}

const libItemCols = `id, user_id, kind, source_key, ref_id, title, title_norm, subtitle, year, poster,
	overview, rating, status, progress, total_units, scrape_state, scrape_source, locked_fields,
	source_channel_id, external_ids, created_at, updated_at,
	(SELECT COUNT(1) FROM library_entry e WHERE e.item_id = library_item.id),
	last_edition, last_episode, last_seconds, last_watched_at`

// ListLibrary 按库、状态、关键词筛。关键词只做子串匹配，规模到几万条再上 FTS。
func (s *Store) ListLibrary(ctx context.Context, userID int64, f LibraryFilter) ([]LibraryItem, error) {
	where := []string{"user_id = ?"}
	args := []any{userID}

	if len(f.Kinds) > 0 {
		ph := make([]string, 0, len(f.Kinds))
		for _, k := range f.Kinds {
			ph = append(ph, "?")
			args = append(args, NormalizeKind(k))
		}
		where = append(where, "kind IN ("+strings.Join(ph, ",")+")")
	}
	if st := strings.TrimSpace(f.Status); st != "" && st != "all" {
		where = append(where, "status = ?")
		args = append(args, st)
	}
	if q := strings.TrimSpace(f.Query); q != "" {
		like := "%" + escapeLike(q) + "%"
		where = append(where, "(title LIKE ? ESCAPE '\\' OR subtitle LIKE ? ESCAPE '\\')")
		args = append(args, like, like)
	}

	order := "updated_at DESC"
	switch f.Sort {
	case "title":
		order = "title_norm ASC"
	case "rating":
		order = "rating DESC, updated_at DESC"
	case "year":
		order = "year DESC, updated_at DESC"
	}

	limit := f.Limit
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	if f.Offset < 0 {
		f.Offset = 0
	}
	args = append(args, limit, f.Offset)

	rows, err := s.rdb.QueryContext(ctx,
		`SELECT `+libItemCols+` FROM library_item WHERE `+strings.Join(where, " AND ")+
			` ORDER BY `+order+` LIMIT ? OFFSET ?`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]LibraryItem, 0, 32)
	for rows.Next() {
		it, err := scanLibraryItem(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// CountLibraryByKind 给导航和库页顶部统计用。
func (s *Store) CountLibraryByKind(ctx context.Context, userID int64) (map[string]int, error) {
	rows, err := s.rdb.QueryContext(ctx,
		`SELECT kind, COUNT(1) FROM library_item WHERE user_id = ? GROUP BY kind`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var k string
		var n int
		if err := rows.Scan(&k, &n); err != nil {
			return nil, err
		}
		out[k] = n
	}
	return out, rows.Err()
}

// GetLibraryItem 取一个作品（校验归属）。
func (s *Store) GetLibraryItem(ctx context.Context, userID, id int64) (LibraryItem, error) {
	row := s.rdb.QueryRowContext(ctx,
		`SELECT `+libItemCols+` FROM library_item WHERE id = ? AND user_id = ?`, id, userID)
	it, err := scanLibraryItem(row)
	if errors.Is(err, sql.ErrNoRows) {
		return LibraryItem{}, ErrNotFound
	}
	return it, err
}

// FindLibraryByKey 按幂等键查。
func (s *Store) FindLibraryByKey(ctx context.Context, userID int64, key string) (LibraryItem, bool, error) {
	row := s.rdb.QueryRowContext(ctx,
		`SELECT `+libItemCols+` FROM library_item WHERE user_id = ? AND source_key = ?`, userID, key)
	it, err := scanLibraryItem(row)
	if errors.Is(err, sql.ErrNoRows) {
		return LibraryItem{}, false, nil
	}
	if err != nil {
		return LibraryItem{}, false, err
	}
	return it, true, nil
}

// CreateLibraryItem 新建一个作品，返回 id。
func (s *Store) CreateLibraryItem(ctx context.Context, it LibraryItem) (int64, error) {
	now := time.Now().Unix()
	if it.Status == "" {
		it.Status = LibWant
	}
	if it.ScrapeState == "" {
		it.ScrapeState = ScrapeNone
	}
	if it.LockedFields == "" {
		it.LockedFields = "[]"
	}
	if it.ExternalIDs == "" {
		it.ExternalIDs = "{}"
	}
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO library_item (user_id, kind, source_key, ref_id, title, title_norm, subtitle, year,
			poster, overview, rating, status, progress, total_units, scrape_state, scrape_source,
			locked_fields, source_channel_id, external_ids, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		it.UserID, NormalizeKind(it.Kind), it.SourceKey, it.RefID, it.Title, NormalizeKey(it.Title),
		it.Subtitle, it.Year, it.Poster, it.Overview, it.Rating, it.Status, it.Progress,
		it.TotalUnits, it.ScrapeState, it.ScrapeSource, it.LockedFields, it.SourceChannelID,
		it.ExternalIDs, now, now)
	if err != nil {
		if isUniqueViolation(err) {
			// 并发入库：另一个请求刚插进去，回到「已存在」分支
			if cur, ok, ferr := s.FindLibraryByKey(ctx, it.UserID, it.SourceKey); ferr == nil && ok {
				return cur.ID, nil
			}
		}
		return 0, err
	}
	return res.LastInsertId()
}

// PatchLibraryItem 只写传进来的字段（nil = 不动）。用户手改过的字段记进 locked_fields，
// 由上层决定要不要保护；这里只负责存。
type LibraryPatch struct {
	Title        *string
	Subtitle     *string
	Year         *int
	Poster       *string
	Overview     *string
	Rating       *float64
	Status       *string
	Progress     *float64
	TotalUnits   *int
	ScrapeState  *string
	ScrapeSource *string
	LockedFields *string
	// ExternalIDs 存刮削回来的外部 id（tmdb:12345 / media_type），方便二次匹配
	ExternalIDs *string
}

// PatchLibraryItem 局部更新，并顺手把 updated_at 推到 now（列表按它排序）。
func (s *Store) PatchLibraryItem(ctx context.Context, userID, id int64, p LibraryPatch) error {
	sets := []string{"updated_at = ?"}
	args := []any{time.Now().Unix()}
	add := func(expr string, v any) {
		sets = append(sets, expr+" = ?")
		args = append(args, v)
	}
	if p.Title != nil {
		add("title", *p.Title)
		add("title_norm", NormalizeKey(*p.Title))
	}
	if p.Subtitle != nil {
		add("subtitle", *p.Subtitle)
	}
	if p.Year != nil {
		add("year", *p.Year)
	}
	if p.Poster != nil {
		add("poster", *p.Poster)
	}
	if p.Overview != nil {
		add("overview", *p.Overview)
	}
	if p.Rating != nil {
		add("rating", *p.Rating)
	}
	if p.Status != nil {
		add("status", *p.Status)
	}
	if p.Progress != nil {
		v := *p.Progress
		if v < 0 {
			v = 0
		}
		if v > 1 {
			v = 1
		}
		add("progress", v)
	}
	if p.TotalUnits != nil {
		add("total_units", *p.TotalUnits)
	}
	if p.ScrapeState != nil {
		add("scrape_state", *p.ScrapeState)
	}
	if p.ScrapeSource != nil {
		add("scrape_source", *p.ScrapeSource)
	}
	if p.LockedFields != nil {
		add("locked_fields", *p.LockedFields)
	}
	if p.ExternalIDs != nil {
		add("external_ids", *p.ExternalIDs)
	}
	args = append(args, id, userID)
	res, err := s.db.ExecContext(ctx,
		`UPDATE library_item SET `+strings.Join(sets, ", ")+` WHERE id = ? AND user_id = ?`, args...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// TouchLibraryItem 只把 updated_at 顶上去：重复入库时用，不覆盖用户改过的字段。
func (s *Store) TouchLibraryItem(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE library_item SET updated_at = ? WHERE id = ?`, time.Now().Unix(), id)
	return err
}

// DeleteLibraryItem 删作品，条目由外键级联删（PRAGMA foreign_keys=1 已在 Open 里开）。
func (s *Store) DeleteLibraryItem(ctx context.Context, userID, id int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM library_item WHERE id = ? AND user_id = ?`, id, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ReplaceEntries 用新的一批条目覆盖旧的：同 idx 更新，多余的删掉。
// 整季重刮、换线路都会走这里，因此必须幂等。
func (s *Store) ReplaceEntries(ctx context.Context, itemID int64, entries []LibraryEntry) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	keep := make(map[int]bool, len(entries))
	for _, e := range entries {
		keep[e.Idx] = true
	}

	rows, err := tx.QueryContext(ctx, `SELECT idx FROM library_entry WHERE item_id = ?`, itemID)
	if err != nil {
		return err
	}
	var stale []int
	for rows.Next() {
		var idx int
		if err := rows.Scan(&idx); err != nil {
			rows.Close()
			return err
		}
		if !keep[idx] {
			stale = append(stale, idx)
		}
	}
	rows.Close()

	for _, idx := range stale {
		if _, err := tx.ExecContext(ctx, `DELETE FROM library_entry WHERE item_id = ? AND idx = ?`, itemID, idx); err != nil {
			return err
		}
	}

	stmt, err := tx.PrepareContext(ctx, `
		INSERT INTO library_entry (item_id, idx, title, url, provider, quality, duration, size, available)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(item_id, idx) DO UPDATE SET
			title = excluded.title, url = excluded.url, provider = excluded.provider,
			quality = excluded.quality, duration = excluded.duration, size = excluded.size,
			available = excluded.available`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	for _, e := range entries {
		avail := 0
		if e.Available {
			avail = 1
		}
		if _, err := stmt.ExecContext(ctx, itemID, e.Idx, e.Title, e.URL, e.Provider, e.Quality,
			e.Duration, e.Size, avail); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ListEntries 取条目，按 idx 升序。
func (s *Store) ListEntries(ctx context.Context, itemID int64) ([]LibraryEntry, error) {
	rows, err := s.rdb.QueryContext(ctx, `
		SELECT id, item_id, idx, title, url, provider, quality, duration, size, available
		FROM library_entry WHERE item_id = ? ORDER BY idx ASC`, itemID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]LibraryEntry, 0, 16)
	for rows.Next() {
		var e LibraryEntry
		var avail int
		if err := rows.Scan(&e.ID, &e.ItemID, &e.Idx, &e.Title, &e.URL, &e.Provider, &e.Quality,
			&e.Duration, &e.Size, &avail); err != nil {
			return nil, err
		}
		e.Available = avail == 1
		out = append(out, e)
	}
	return out, rows.Err()
}

// GetEntry 取一条，带归属校验：别人的条目不能拿来播。
func (s *Store) GetEntry(ctx context.Context, userID, itemID, idx int64) (LibraryEntry, error) {
	var e LibraryEntry
	var avail int
	err := s.rdb.QueryRowContext(ctx, `
		SELECT e.id, e.item_id, e.idx, e.title, e.url, e.provider, e.quality, e.duration, e.size, e.available
		FROM library_entry e JOIN library_item i ON i.id = e.item_id
		WHERE e.item_id = ? AND e.idx = ? AND i.user_id = ?`, itemID, idx, userID).
		Scan(&e.ID, &e.ItemID, &e.Idx, &e.Title, &e.URL, &e.Provider, &e.Quality, &e.Duration, &e.Size, &avail)
	if errors.Is(err, sql.ErrNoRows) {
		return LibraryEntry{}, ErrNotFound
	}
	if err != nil {
		return LibraryEntry{}, err
	}
	e.Available = avail == 1
	return e, nil
}

// GetEntryByID 给下载任务用（签名里只有条目 id，没有再走一次归属校验，任务本身已绑 user）。
func (s *Store) GetEntryByID(ctx context.Context, id int64) (LibraryEntry, error) {
	var e LibraryEntry
	var avail int
	err := s.rdb.QueryRowContext(ctx, `
		SELECT id, item_id, idx, title, url, provider, quality, duration, size, available
		FROM library_entry WHERE id = ?`, id).
		Scan(&e.ID, &e.ItemID, &e.Idx, &e.Title, &e.URL, &e.Provider, &e.Quality, &e.Duration, &e.Size, &avail)
	if errors.Is(err, sql.ErrNoRows) {
		return LibraryEntry{}, ErrNotFound
	}
	if err != nil {
		return LibraryEntry{}, err
	}
	e.Available = avail == 1
	return e, nil
}

// SetEntryAvailable 标记「这集还有没有」。整季下载 / 播放失败会调它，
// 前端据此把那一集灰掉并给「去搜索」。
func (s *Store) SetEntryAvailable(ctx context.Context, itemID int64, idx int, ok bool) error {
	v := 0
	if ok {
		v = 1
	}
	_, err := s.db.ExecContext(ctx,
		`UPDATE library_entry SET available = ? WHERE item_id = ? AND idx = ?`, v, itemID, idx)
	return err
}

// ---- 歌单 ----

// Playlist 是音仓左侧那一栏。
type Playlist struct {
	ID          int64     `json:"id"`
	UserID      int64     `json:"userId"`
	Name        string    `json:"name"`
	Kind        string    `json:"kind"`
	ExternalRef string    `json:"externalRef"`
	CreatedAt   time.Time `json:"createdAt"`
	Tracks      int       `json:"tracks"`
}

func (s *Store) ListPlaylists(ctx context.Context, userID int64) ([]Playlist, error) {
	rows, err := s.rdb.QueryContext(ctx, `
		SELECT p.id, p.user_id, p.name, p.kind, p.external_ref, p.created_at,
		       (SELECT COUNT(1) FROM playlist_track t WHERE t.playlist_id = p.id)
		FROM playlist p WHERE p.user_id = ? ORDER BY p.id ASC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Playlist, 0, 8)
	for rows.Next() {
		var p Playlist
		var created int64
		if err := rows.Scan(&p.ID, &p.UserID, &p.Name, &p.Kind, &p.ExternalRef, &created, &p.Tracks); err != nil {
			return nil, err
		}
		p.CreatedAt = time.Unix(created, 0)
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) CreatePlaylist(ctx context.Context, userID int64, name, kind, ref string) (int64, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return 0, errors.New("歌单名不能为空")
	}
	if kind == "" {
		kind = "local"
	}
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO playlist (user_id, name, kind, external_ref, created_at) VALUES (?, ?, ?, ?, ?)`,
		userID, name, kind, ref, time.Now().Unix())
	if err != nil {
		if isUniqueViolation(err) {
			return 0, ErrUserExists
		}
		return 0, err
	}
	return res.LastInsertId()
}

// FindPlaylistByName 按名字找歌单：同名导入应当是「往同一个歌单里补歌」，
// 而不是第二次就报「建歌单失败」。
func (s *Store) FindPlaylistByName(ctx context.Context, userID int64, name string) (Playlist, bool, error) {
	var p Playlist
	var created int64
	err := s.rdb.QueryRowContext(ctx,
		`SELECT id, user_id, name, kind, external_ref, created_at,
		        (SELECT COUNT(1) FROM playlist_track t WHERE t.playlist_id = playlist.id)
		 FROM playlist WHERE user_id = ? AND LOWER(name) = LOWER(?) LIMIT 1`,
		userID, strings.TrimSpace(name)).
		Scan(&p.ID, &p.UserID, &p.Name, &p.Kind, &p.ExternalRef, &created, &p.Tracks)
	if errors.Is(err, sql.ErrNoRows) {
		return Playlist{}, false, nil
	}
	if err != nil {
		return Playlist{}, false, err
	}
	p.CreatedAt = time.Unix(created, 0)
	return p, true, nil
}

func (s *Store) DeletePlaylist(ctx context.Context, userID, id int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM playlist WHERE id = ? AND user_id = ?`, id, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// AddPlaylistTrack 把某个音乐作品加进歌单（幂等），排在末尾。
func (s *Store) AddPlaylistTrack(ctx context.Context, userID, playlistID, itemID int64) error {
	return s.AddPlaylistTrackAt(ctx, userID, playlistID, itemID, 0)
}

// AddPlaylistTrackAt 指定次序加入：idx<=0 表示追加到末尾。
// 导入外部歌单时要保留原来的顺序，光靠标题排序会把「第 1 首」打散。
func (s *Store) AddPlaylistTrackAt(ctx context.Context, userID, playlistID, itemID int64, idx int) error {
	var owner int64
	if err := s.rdb.QueryRowContext(ctx, `SELECT user_id FROM playlist WHERE id = ?`, playlistID).Scan(&owner); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	if owner != userID {
		return ErrNotFound
	}
	if idx > 0 {
		_, err := s.db.ExecContext(ctx,
			`INSERT INTO playlist_track (playlist_id, item_id, idx) VALUES (?, ?, ?)
			 ON CONFLICT(playlist_id, item_id) DO NOTHING`, playlistID, itemID, idx)
		return err
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO playlist_track (playlist_id, item_id, idx)
		 SELECT ?, ?, COALESCE((SELECT MAX(idx) FROM playlist_track WHERE playlist_id = ?), 0) + 1
		 ON CONFLICT(playlist_id, item_id) DO NOTHING`, playlistID, itemID, playlistID)
	return err
}

func (s *Store) RemovePlaylistTrack(ctx context.Context, userID, playlistID, itemID int64) error {
	var owner int64
	if err := s.rdb.QueryRowContext(ctx, `SELECT user_id FROM playlist WHERE id = ?`, playlistID).Scan(&owner); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	if owner != userID {
		return ErrNotFound
	}
	_, err := s.db.ExecContext(ctx,
		`DELETE FROM playlist_track WHERE playlist_id = ? AND item_id = ?`, playlistID, itemID)
	return err
}

// ListPlaylistTracks 返回歌单里的音乐作品，按加入时的次序（导入的歌单保留原顺序）。
func (s *Store) ListPlaylistTracks(ctx context.Context, userID, playlistID int64) ([]LibraryItem, error) {
	rows, err := s.rdb.QueryContext(ctx,
		`SELECT `+libItemCols+` FROM library_item
		 WHERE user_id = ? AND id IN (SELECT item_id FROM playlist_track WHERE playlist_id = ?)
		 ORDER BY (SELECT t.idx FROM playlist_track t WHERE t.playlist_id = ? AND t.item_id = library_item.id) ASC,
		          title_norm ASC`, userID, playlistID, playlistID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]LibraryItem, 0, 16)
	for rows.Next() {
		it, err := scanLibraryItem(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}
