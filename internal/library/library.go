// Package library 是三期的「库」：书 / 影 / 音三处共用的业务层。
//
// 它只做三件事：
//   - 入库（把搜索结果 / 详情页的一个作品变成库里的一张卡 + 条目）；
//   - 出库（列表、详情、状态与进度、删除）；
//   - 播放（把库里存的条目地址换成一个带签名的、能直接喂给 <video> 的地址）。
//
// 为什么不用二期的作品缓存：缓存只活 1 小时，进程重启也没了，
// 而影库里躺着的东西是要能随时点开的。所以条目地址落库，播放走本包的签名代理。
package library

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jiyueji/LookSaver/internal/media"
	"github.com/jiyueji/LookSaver/internal/store"
)

// ErrEntryGone 表示这一集没有可用地址（缺集 / 只有网盘分享）。
var ErrEntryGone = errors.New("这一条暂时没有可播的地址")

// Service 是库的业务层。
type Service struct {
	st  *store.Store
	eng *media.Engine
}

func New(st *store.Store, eng *media.Engine) *Service {
	return &Service{st: st, eng: eng}
}

// IngestResult 回给前端：是新建还是本来就有。
type IngestResult struct {
	Item    store.LibraryItem `json:"item"`
	Created bool              `json:"created"`
	Entries int               `json:"entries"`
}

// Ingest 把一个影音作品收进库。幂等：同一个作品重复入库只刷新来源与条目。
//
// 选线路的规则：能在线看的优先（live），其次网盘（netdisk），最后下载（download）；
// 同类里取集数最多的那条。用户之后可以在详情页手动换线路（P1）。
func (s *Service) Ingest(ctx context.Context, userID int64, mediaID string, channelID int64) (IngestResult, error) {
	mediaID = strings.TrimSpace(mediaID)
	if mediaID == "" {
		return IngestResult{}, errors.New("缺少作品 ID")
	}
	it, err := s.eng.Get(mediaID)
	if err != nil {
		return IngestResult{}, fmt.Errorf("取作品失败（缓存可能已过期，重新搜一次再入库）：%w", err)
	}

	kind := store.NormalizeKind(string(it.Kind))
	key := "media:" + it.ID

	ed, eps := pickEdition(it)
	now := time.Now()
	item := store.LibraryItem{
		UserID:          userID,
		Kind:            kind,
		SourceKey:       key,
		Title:           it.Title,
		TitleNorm:       store.NormalizeKey(it.Title),
		Subtitle:        it.Sub,
		Year:            it.Year,
		Poster:          it.Poster,
		Overview:        it.Overview,
		Rating:          it.Rating,
		Status:          store.LibWant,
		TotalUnits:      len(eps),
		SourceChannelID: channelID,
		ScrapeState:     store.ScrapeNone,
		ScrapeSource:    "source",
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	if it.Poster != "" || it.Overview != "" {
		item.ScrapeState = store.ScrapeOK
	}
	ext := map[string]any{"mediaId": it.ID}
	if ed.ID != "" {
		ext["editionId"] = ed.ID
	}
	if ed.ShareURL != "" {
		ext["shareUrl"] = ed.ShareURL
		ext["shareCode"] = ed.ShareCode
		ext["driveType"] = ed.DriveType
	}
	raw, _ := json.Marshal(ext)
	item.ExternalIDs = string(raw)

	created := false
	cur, ok, err := s.st.FindLibraryByKey(ctx, userID, key)
	if err != nil {
		return IngestResult{}, err
	}
	var itemID int64
	if ok {
		itemID = cur.ID
		// 已经有的卡不覆盖标题/海报：用户可能手动改过（locked_fields 那套在 P1 落地）
		if err := s.st.TouchLibraryItem(ctx, itemID); err != nil {
			return IngestResult{}, err
		}
		item = cur
	} else {
		itemID, err = s.st.CreateLibraryItem(ctx, item)
		if err != nil {
			return IngestResult{}, err
		}
		item.ID = itemID
		created = true
	}

	entries := make([]store.LibraryEntry, 0, len(eps)+1)
	for i, ep := range eps {
		title := strings.TrimSpace(ep.Title)
		if title == "" {
			title = fmt.Sprintf("第 %02d 集", i+1)
		}
		entries = append(entries, store.LibraryEntry{
			ItemID:    itemID,
			Idx:       i + 1,
			Title:     title,
			URL:       ep.URL,
			Provider:  ed.Provider,
			Quality:   ed.Quality,
			Duration:  ep.Duration,
			Available: ep.URL != "",
		})
	}
	// 只有网盘分享、没有在线剧集的片子：留一条占位条目，前端据此显示「去转存」
	if len(entries) == 0 && ed.ShareURL != "" {
		entries = append(entries, store.LibraryEntry{
			ItemID: itemID, Idx: 1, Title: "网盘分享（未转存）",
			URL: ed.ShareURL, Provider: "netdisk", Available: false,
		})
	}
	if len(entries) > 0 {
		if err := s.st.ReplaceEntries(ctx, itemID, entries); err != nil {
			return IngestResult{}, err
		}
	}
	_ = s.st.PatchLibraryItem(ctx, userID, itemID, store.LibraryPatch{TotalUnits: intPtr(len(entries))})

	fresh, err := s.st.GetLibraryItem(ctx, userID, itemID)
	if err != nil {
		return IngestResult{}, err
	}
	return IngestResult{Item: fresh, Created: created, Entries: len(entries)}, nil
}

func intPtr(n int) *int { return &n }

// pickEdition 挑一条最值得入的线路。
func pickEdition(it media.Item) (media.Edition, []media.Episode) {
	rank := func(e media.Edition) int {
		switch e.Carrier {
		case media.CarrierLive:
			return 0
		case media.CarrierNetdisk:
			return 1
		case media.CarrierDownload:
			return 2
		}
		return 3
	}
	var best media.Edition
	bestScore := -1
	var bestEps []media.Episode
	for _, e := range it.Editions {
		// 分数越小越好；同分取集数多的
		score := rank(e) * 1000
		score -= len(e.Episodes)
		if bestScore < 0 || score < bestScore {
			bestScore = score
			best = e
			bestEps = e.Episodes
		}
	}
	return best, bestEps
}

// Detail 取作品 + 全部条目。
func (s *Service) Detail(ctx context.Context, userID, id int64) (store.LibraryItem, []store.LibraryEntry, error) {
	it, err := s.st.GetLibraryItem(ctx, userID, id)
	if err != nil {
		return store.LibraryItem{}, nil, err
	}
	entries, err := s.st.ListEntries(ctx, id)
	if err != nil {
		return store.LibraryItem{}, nil, err
	}
	return it, entries, nil
}

// PlayTarget 是前端播放器要的东西。跟二期 PlayInfo 结构对齐，前端播放页可以复用。
type PlayTarget struct {
	Mode     string `json:"mode"` // hls | file | audio
	URL      string `json:"url"`
	Title    string `json:"title"`
	Poster   string `json:"poster,omitempty"`
	Quality  string `json:"quality,omitempty"`
	Provider string `json:"provider,omitempty"`
	Episodes int    `json:"episodes"`
	Index    int    `json:"index"`
	ItemID   int64  `json:"itemId"`
}

// PlayTarget 给某一集生成播放地址：签名里绑条目 id，2 小时有效。
// 前端不接触上游地址，源站的 Referer / 防盗链都由服务端补。
func (s *Service) PlayTarget(ctx context.Context, userID, itemID int64, idx int, base string) (PlayTarget, error) {
	it, err := s.st.GetLibraryItem(ctx, userID, itemID)
	if err != nil {
		return PlayTarget{}, err
	}
	entries, err := s.st.ListEntries(ctx, itemID)
	if err != nil {
		return PlayTarget{}, err
	}
	if len(entries) == 0 {
		return PlayTarget{}, ErrEntryGone
	}
	if idx < 1 || idx > len(entries) {
		idx = 1
	}
	e := entries[idx-1]
	if strings.TrimSpace(e.URL) == "" {
		return PlayTarget{}, ErrEntryGone
	}

	title := e.Title
	if title == "" {
		title = it.Title
	}
	out := PlayTarget{
		Title:    title,
		Poster:   it.Poster,
		Quality:  e.Quality,
		Provider: e.Provider,
		Episodes: len(entries),
		Index:    e.Idx,
		ItemID:   itemID,
	}
	if strings.HasPrefix(e.URL, "music:") {
		out.Mode = "audio"
	} else {
		out.Mode = s.eng.ProbeMode(ctx, e.Provider, e.URL)
	}

	sig, exp := s.eng.SignPath(streamPayload(e.ID), 2*time.Hour)
	out.URL = fmt.Sprintf("%s/api/v1/library/stream?e=%d&exp=%d&sig=%s", base, e.ID, exp, sig)
	return out, nil
}

func streamPayload(entryID int64) string {
	return fmt.Sprintf("lib|%d", entryID)
}

// Lyric 给库里的音乐条目取歌词。条目地址就是 music:<songID>，
// 所以不必再回查作品，直接找源要 LRC。
func (s *Service) Lyric(ctx context.Context, userID, itemID int64, idx int) (lrc, tlyric string, err error) {
	// 和 Detail / PlayTarget / EntryRefs 同一口径：先确认这条目属于这个用户。
	// 以前直接按 itemID 列条目，等于拿着 id 就能枚举别人音仓里的歌词。
	if _, err := s.st.GetLibraryItem(ctx, userID, itemID); err != nil {
		return "", "", err
	}
	entries, err := s.st.ListEntries(ctx, itemID)
	if err != nil {
		return "", "", err
	}
	if len(entries) == 0 {
		return "", "", ErrEntryGone
	}
	if idx < 1 || idx > len(entries) {
		idx = 1
	}
	e := entries[idx-1]
	u := strings.TrimSpace(e.URL)
	if !strings.HasPrefix(u, "music:") {
		return "", "", errors.New("只有音乐作品有歌词")
	}
	return s.eng.LyricBySong(ctx, e.Provider, u)
}

// EntryForStream 验签后取条目。
func (s *Service) EntryForStream(ctx context.Context, entryID int64, sig string, exp int64) (store.LibraryEntry, error) {
	if !s.eng.Verify(streamPayload(entryID), sig, exp) {
		return store.LibraryEntry{}, errors.New("播放链接无效或已过期")
	}
	e, err := s.st.GetEntryByID(ctx, entryID)
	if err != nil {
		return store.LibraryEntry{}, err
	}
	if strings.TrimSpace(e.URL) == "" {
		return store.LibraryEntry{}, ErrEntryGone
	}
	return e, nil
}

// RefFromEntry 把库里的一条转成下载器能吃的结构（不依赖作品缓存）。
func RefFromEntry(it store.LibraryItem, e store.LibraryEntry) media.EpisodeRef {
	return media.EpisodeRef{
		ItemTitle: it.Title,
		EpTitle:   e.Title,
		Episode:   e.Idx,
		Provider:  e.Provider,
		Quality:   e.Quality,
		Music:     strings.HasPrefix(e.URL, "music:"),
		URL:       e.URL,
	}
}

// EntryRefs 批量取（单集 / 整季）。idxs 为空表示整季。
func (s *Service) EntryRefs(ctx context.Context, userID, itemID int64, idxs []int) ([]media.EpisodeRef, error) {
	it, err := s.st.GetLibraryItem(ctx, userID, itemID)
	if err != nil {
		return nil, err
	}
	entries, err := s.st.ListEntries(ctx, itemID)
	if err != nil {
		return nil, err
	}
	want := map[int]bool{}
	for _, i := range idxs {
		want[i] = true
	}
	out := make([]media.EpisodeRef, 0, len(entries))
	for _, e := range entries {
		if len(want) > 0 && !want[e.Idx] {
			continue
		}
		if strings.TrimSpace(e.URL) == "" {
			continue
		}
		out = append(out, RefFromEntry(it, e))
	}
	if len(out) == 0 {
		return nil, ErrEntryGone
	}
	return out, nil
}
