package store

// Telegram 频道订阅表（tg_channels）。
//
// 只记公开频道名和「上次抓到哪条」，不存 api_id/api_hash、不存登录态：
// 抓的是 t.me/s/<channel> 的网页预览，任何一份凭据都不该落在库里。

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// TGChannel 是一个被订阅的公开频道。
type TGChannel struct {
	ID      int64
	Channel string
	Note    string
	// Kind 是这个频道主要发什么：book / video / music。
	// 抓来的分享按它落 share_links.kind，决定进书架、影库还是音仓。
	Kind       string
	Enabled    bool
	LastPostID int64
	LastSyncAt time.Time
	LastStatus string
	LastFound  int
	CreatedAt  time.Time
}

const tgChannelCols = `id, channel, COALESCE(note,''), COALESCE(kind,'book'), enabled, last_post_id, last_sync_at,
	COALESCE(last_status,''), last_found, created_at`

// 频道分类的取值。给前端的下拉和入库映射都用它，避免各处写死字符串。
//
// mixed 是「综合」：频道书影音混着发，定不出统一分类，
// 抓取时按每条帖子的标题自己判断（见 GuessShareKind）。
const (
	ChannelBook  = "book"
	ChannelVideo = "video"
	ChannelMusic = "music"
	ChannelMixed = "mixed"
)

// NormalizeChannelKind 收敛频道分类的写法。认不出来的按书籍处理：
// 老数据没有这一列，默认就是 book，行为跟改之前一致。
func NormalizeChannelKind(k string) string {
	switch strings.ToLower(strings.TrimSpace(k)) {
	case ChannelVideo, "movie", "tv", "anime", "variety", "film":
		return ChannelVideo
	case ChannelMusic, "audio", "song":
		return ChannelMusic
	case ChannelMixed, "auto", "general", "all", "综合", "綜合":
		return ChannelMixed
	default:
		return ChannelBook
	}
}

// ShareKindOfChannel 把频道分类翻成分享条目自己的 kind
// （分享的 kind 更细：movie / tv / variety / anime / music / book）。
// 影视频道没有更细的信息，统一记 tv——影库只区分「视频」和「音乐」。
//
// 综合频道这里返回 book 只是兜底：真正的入库路径（tgsync.upsertLinks）
// 会先判 mixed，再逐条调 GuessShareKind，不会走到这里。
func ShareKindOfChannel(k string) string {
	switch NormalizeChannelKind(k) {
	case ChannelVideo:
		return "tv"
	case ChannelMusic:
		return "music"
	default:
		return "book"
	}
}

// UpsertTGChannel 幂等添加：同一个频道重复添加只更新备注 / 分类，不报错。
func (s *Store) UpsertTGChannel(ctx context.Context, channel, note, kind string) (TGChannel, error) {
	channel = strings.TrimSpace(channel)
	now := time.Now().Unix()
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO tg_channels (channel, note, kind, enabled, created_at)
		VALUES (?, ?, ?, 1, ?)
		ON CONFLICT(channel) DO UPDATE SET
			note = CASE WHEN excluded.note <> '' THEN excluded.note ELSE tg_channels.note END,
			kind = excluded.kind,
			enabled = 1`, channel, strings.TrimSpace(note), NormalizeChannelKind(kind), now)
	if err != nil {
		return TGChannel{}, err
	}
	return s.TGChannelByName(ctx, channel)
}

// UpdateTGChannel 改一个已有频道的频道名 / 备注 / 分类。
// 改频道名 = 换一个抓取对象，游标必须清零，否则新频道会从旧频道的水位线开始抓，
// 前面几百条帖子永久漏掉。
func (s *Store) UpdateTGChannel(ctx context.Context, id int64, channel, note, kind string) (TGChannel, error) {
	old, err := s.TGChannelByID(ctx, id)
	if err != nil {
		return TGChannel{}, err
	}
	channel = strings.TrimSpace(channel)
	if channel == "" {
		channel = old.Channel
	}
	rename := channel != old.Channel
	_, err = s.db.ExecContext(ctx, `
		UPDATE tg_channels
		SET channel = ?, note = ?, kind = ?,
		    last_post_id = CASE WHEN ? THEN 0 ELSE last_post_id END,
		    last_status = CASE WHEN ? THEN '' ELSE last_status END,
		    last_found = CASE WHEN ? THEN 0 ELSE last_found END
		WHERE id = ?`,
		channel, strings.TrimSpace(note), NormalizeChannelKind(kind), rename, rename, rename, id)
	if err != nil {
		return TGChannel{}, err
	}
	return s.TGChannelByID(ctx, id)
}

func (s *Store) TGChannelByName(ctx context.Context, channel string) (TGChannel, error) {
	row := s.rdb.QueryRowContext(ctx, `SELECT `+tgChannelCols+` FROM tg_channels WHERE channel = ?`, channel)
	return scanTGChannel(row)
}

func (s *Store) TGChannelByID(ctx context.Context, id int64) (TGChannel, error) {
	row := s.rdb.QueryRowContext(ctx, `SELECT `+tgChannelCols+` FROM tg_channels WHERE id = ?`, id)
	return scanTGChannel(row)
}

// ListTGChannels 给管理页用：带 disabled 一起列，方便看出哪些被停掉了。
func (s *Store) ListTGChannels(ctx context.Context) ([]TGChannel, error) {
	rows, err := s.rdb.QueryContext(ctx, `SELECT `+tgChannelCols+` FROM tg_channels ORDER BY id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]TGChannel, 0, 8)
	for rows.Next() {
		c, err := scanTGChannel(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// EnabledTGChannels 给批量抓取用。
func (s *Store) EnabledTGChannels(ctx context.Context) ([]TGChannel, error) {
	all, err := s.ListTGChannels(ctx)
	if err != nil {
		return nil, err
	}
	out := all[:0]
	for _, c := range all {
		if c.Enabled {
			out = append(out, c)
		}
	}
	return out, nil
}

func (s *Store) DeleteTGChannel(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM tg_channels WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// MarkTGSync 记一次抓取结果。lastPostID 只往前走，避免并发/重放把它退回去。
func (s *Store) MarkTGSync(ctx context.Context, id, lastPostID int64, status string, found int) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE tg_channels
		SET last_sync_at = ?, last_status = ?, last_found = ?,
		    last_post_id = CASE WHEN ? > last_post_id THEN ? ELSE last_post_id END
		WHERE id = ?`,
		time.Now().Unix(), TrimStatus(status), found, lastPostID, lastPostID, id)
	return err
}

// TrimStatus 状态文案限长，别让一个超长报错把列表撑坏。
func TrimStatus(s string) string {
	s = strings.TrimSpace(s)
	if len([]rune(s)) > 160 {
		return string([]rune(s)[:160]) + "…"
	}
	return s
}

func scanTGChannel(row interface{ Scan(...any) error }) (TGChannel, error) {
	var c TGChannel
	var enabled int
	var syncAt, created int64
	err := row.Scan(&c.ID, &c.Channel, &c.Note, &c.Kind, &enabled, &c.LastPostID, &syncAt,
		&c.LastStatus, &c.LastFound, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return TGChannel{}, ErrNotFound
	}
	if err != nil {
		return TGChannel{}, err
	}
	c.Enabled = enabled != 0
	if syncAt > 0 {
		c.LastSyncAt = time.Unix(syncAt, 0)
	}
	c.CreatedAt = time.Unix(created, 0)
	return c, nil
}
