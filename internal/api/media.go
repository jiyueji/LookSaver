package api

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/jiyueji/LookSaver/internal/media"
)

// 二期影音接口。全部沿用一期的响应约定（writeJSON / writeErr），
// 区别只有一点：播放地址不再依赖 Authorization 头，而是自带签名，
// 因为 <video> / <audio> 发不了自定义头。

func (s *Server) handleMediaSearch(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		writeErr(w, r, http.StatusBadRequest, "EMPTY_QUERY", "请输入关键词")
		return
	}
	res, err := s.media.Search(r.Context(), q)
	if err != nil {
		writeErr(w, r, http.StatusInternalServerError, "MEDIA_SEARCH", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// mediaDetailBody 在作品基础上补三个计数，省得前端自己遍历。
type mediaDetailBody struct {
	media.Item
	Counts media.Counts `json:"counts"`
}

func (s *Server) handleMediaDetail(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	it, err := s.media.Get(id)
	if err != nil {
		writeErr(w, r, http.StatusNotFound, "MEDIA_NOT_FOUND", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, mediaDetailBody{Item: it, Counts: countsOf(it)})
}

func countsOf(it media.Item) media.Counts {
	var c media.Counts
	for _, e := range it.Editions {
		switch e.Carrier {
		case media.CarrierLive:
			c.Live++
		case media.CarrierNetdisk:
			c.Netdisk++
		case media.CarrierDownload:
			c.Download++
		}
	}
	return c
}

// baseURL 拼出前端能直接用的绝对地址。反代后面也能拿到正确的 scheme。
func baseURL(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if p := r.Header.Get("X-Forwarded-Proto"); p != "" {
		scheme = p
	}
	return scheme + "://" + r.Host
}

func (s *Server) handlePlayInfo(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	item := q.Get("item")
	e := atoi(q.Get("e"))
	ep := atoi(q.Get("ep"))
	if item == "" {
		writeErr(w, r, http.StatusBadRequest, "BAD_PARAM", "缺少 item")
		return
	}
	info, err := s.media.Info(r.Context(), item, e, ep, baseURL(r))
	if err != nil {
		writeErr(w, r, http.StatusNotFound, "PLAY_INFO", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, info)
}

// handlePlayLyric 取音乐歌词（LRC）。电影/剧集没有歌词，直接说明白。
func (s *Server) handlePlayLyric(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	item := q.Get("item")
	if item == "" {
		writeErr(w, r, http.StatusBadRequest, "BAD_PARAM", "缺少 item")
		return
	}
	lrc, tlrc, err := s.media.Lyric(r.Context(), item, atoi(q.Get("e")), atoi(q.Get("ep")))
	if err != nil {
		writeErr(w, r, http.StatusNotFound, "LYRIC", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"lrc":    lrc,
		"tlyric": tlrc,
	})
}

// handleMediaSpeedTest 线路测速：并发要一次首集首字节，返回每条线路的毫秒数。
// 只读，不动缓存也不记健康度——它量的是速度，不是源的死活。
func (s *Server) handleMediaSpeedTest(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	item := q.Get("item")
	if item == "" {
		writeErr(w, r, http.StatusBadRequest, "BAD_PARAM", "缺少 item")
		return
	}
	list, err := s.media.SpeedTest(r.Context(), item, atoi(q.Get("ep")))
	if err != nil {
		writeErr(w, r, http.StatusNotFound, "SPEED_TEST", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"lines":   list,
		"fastest": media.FastestEdition(list),
	})
}

// handlePlayManifest 返回重写后的 playlist。签名里绑定了 item/e/ep。
func (s *Server) handlePlayManifest(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	item := q.Get("item")
	e := atoi(q.Get("e"))
	ep := atoi(q.Get("ep"))
	exp := int64(atoi(q.Get("exp")))
	if item == "" || !s.media.Verify(media.PlayPayload(item, e, ep), q.Get("sig"), exp) {
		http.Error(w, "播放链接无效或已过期", http.StatusForbidden)
		return
	}
	s.media.Manifest(r.Context(), w, r, item, e, ep)
}

// handlePlaySeg 代理 ts / key / mp4。签名绑定上游地址 + Referer，
// 单个地址泄露也只能放行这一个分段。
func (s *Server) handlePlaySeg(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	upstream, err := media.B64Decode(q.Get("u"))
	if err != nil || upstream == "" {
		http.Error(w, "参数错误", http.StatusBadRequest)
		return
	}
	referer := ""
	if v := q.Get("rf"); v != "" {
		referer, _ = media.B64Decode(v)
	}
	exp := int64(atoi(q.Get("exp")))
	if !s.media.Verify(segPayloadOf(upstream, referer), q.Get("sig"), exp) {
		http.Error(w, "播放链接无效或已过期", http.StatusForbidden)
		return
	}
	s.media.Seg(r.Context(), w, r, upstream, referer)
}

// segPayloadOf 与 media 包里的签名载荷保持同一形状。
func segPayloadOf(upstream, referer string) string {
	return "seg|" + upstream + "|" + referer
}

func (s *Server) handlePlayAudio(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	item := q.Get("item")
	e := atoi(q.Get("e"))
	ep := atoi(q.Get("ep"))
	exp := int64(atoi(q.Get("exp")))
	payload := "audio|" + item + "|" + strconv.Itoa(e) + "|" + strconv.Itoa(ep)
	if item == "" || !s.media.Verify(payload, q.Get("sig"), exp) {
		http.Error(w, "播放链接无效或已过期", http.StatusForbidden)
		return
	}
	s.media.Audio(r.Context(), w, r, item, e, ep)
}

// handleMediaSources 读源配置。普通用户也能看到列表：他们需要知道
// “为什么搜不到”——是没配源，还是源挂了。
func (s *Server) handleMediaSources(w http.ResponseWriter, r *http.Request) {
	list, err := s.media.LoadSources()
	if err != nil {
		writeErr(w, r, http.StatusInternalServerError, "MEDIA_SOURCES", err.Error())
		return
	}
	if list == nil {
		list = []media.SourceConfig{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"sources": list,
		"path":    s.media.SourcesPath(),
		// 冷却中的源：搜索会跳过它们，列表里要能看出来「为什么没搜」
		"health": s.media.HealthStates(),
	})
}

// handleMediaSourcesRecommend 读本机推荐清单（data/recommend_sources.json）。
// 仓库不带任何源地址，这里只负责把用户自己那份读出来。
func (s *Server) handleMediaSourcesRecommend(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.media.LoadRecommend())
}

// handleMediaCooldownReset 手动解除一条源的冷却。
// 只在用户点「立即重试」时调用，之后前端会顺手测一次。
func (s *Server) handleMediaCooldownReset(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name string `json:"name"`
		Type string `json:"type"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeErr(w, r, http.StatusBadRequest, "BAD_BODY", "请求体格式不对")
		return
	}
	if strings.TrimSpace(in.Name) == "" {
		writeErr(w, r, http.StatusBadRequest, "BAD_REQUEST", "缺少源名字")
		return
	}
	s.media.ClearCooldown(in.Type, in.Name)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleMediaSourcesToggle 按名字批量启停源。
// 搜索页的源状态弹窗里点「停用」就走这里：死站不用跳去来源页一条条关，
// 停用后下一轮搜索直接跳过，页面也不会再等它的超时。
func (s *Server) handleMediaSourcesToggle(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Names   []string `json:"names"`
		Enabled bool     `json:"enabled"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeErr(w, r, http.StatusBadRequest, "BAD_BODY", "请求体格式不对")
		return
	}
	n, err := s.media.SetSourcesEnabled(in.Names, in.Enabled)
	if err != nil {
		writeErr(w, r, http.StatusInternalServerError, "SAVE_SOURCES", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "changed": n})
}

// handleMediaSourcesHealth 给「来源」页列表做体检：每条源绿点 / 红点 + 原因。
// 普通用户也能调，读的是同一份配置，不会泄露别的信息。
func (s *Server) handleMediaSourcesHealth(w http.ResponseWriter, r *http.Request) {
	// ?name=红牛资源 只测这一条；不带参数就是全量。
	// 名字可能含中文和空格，用 uq 逗号分隔更好，但浏览器会把空格转义成 %20，
	// Query().Get 已经解过了，直接用即可。
	var only []string
	for _, n := range strings.Split(r.URL.Query().Get("name"), ",") {
		if n = strings.TrimSpace(n); n != "" {
			only = append(only, n)
		}
	}
	var (
		list []media.SourceHealth
		err  error
	)
	if len(only) == 0 {
		list, err = s.media.ProbeAll(r.Context())
	} else {
		list, err = s.media.ProbeSelected(r.Context(), only)
	}
	if err != nil {
		writeErr(w, r, http.StatusInternalServerError, "MEDIA_HEALTH", err.Error())
		return
	}
	if list == nil {
		list = []media.SourceHealth{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"sources": list})
}

// handleMediaSourcesSave 整份覆盖写。只在设置页用，管理员权限。
func (s *Server) handleMediaSourcesSave(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Sources []media.SourceConfig `json:"sources"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, r, http.StatusBadRequest, "BAD_BODY", "请求体格式不对")
		return
	}
	// 先把明显填错的地方挑出来，回 400 说清楚是哪个源；
	// 不然写进去之后只能靠搜一次、看「源无响应」来猜。
	//
	// 只校验「这次新加的 / 改过的」：整份覆盖写是全量提交，如果配置里本来就
	// 躺着一条历史遗留的坏源（比如早先收下的 LX 脚本），每次保存都会被它拦下，
	// 结果连删它、改别的源都做不了——只能手工改 JSON 文件。
	old, _ := s.media.LoadSources()
	type key struct{ typ, name, base string }
	known := make(map[key]bool, len(old))
	for _, o := range old {
		known[key{o.Type, o.Name, o.Base}] = true
	}
	for _, s := range body.Sources {
		if !s.Enabled {
			continue
		}
		if known[key{s.Type, s.Name, s.Base}] {
			continue
		}
		if err := media.ValidateSource(s); err != nil {
			writeErr(w, r, http.StatusBadRequest, "BAD_SOURCE", err.Error())
			return
		}
	}
	if err := s.media.SaveSources(body.Sources); err != nil {
		writeErr(w, r, http.StatusInternalServerError, "MEDIA_SOURCES_SAVE", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "count": len(body.Sources)})
}

// handleMediaSourcesDetect 接受「一条地址」，判断它是哪种源，把表单预填好。
//
// 只在用户点了「识别」时调用，不参与页面加载 —— 它会真的去访问那个地址。
func (s *Server) handleMediaSourcesDetect(w http.ResponseWriter, r *http.Request) {
	var in struct {
		URL  string `json:"url"`
		Kind string `json:"kind"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeErr(w, r, http.StatusBadRequest, "BAD_BODY", "请求体格式不对")
		return
	}
	res := s.media.DetectSource(r.Context(), in.URL, in.Kind)
	res.Detail = strings.TrimSpace(res.Detail)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":              res.OK,
		"type":            res.Type,
		"base":            res.Base,
		"name":            res.Name,
		"user":            res.User,
		"password":        res.Password,
		"detail":          res.Detail,
		"tvboxSites":      res.TVBoxSites,
		"tvboxWarehouses": res.TVBoxWarehouses,
		"sites":           res.Sites,
	})
}

// handleMediaSourcesTVBox 读一份 TVBox / 影视仓 配置，返回里面能用的站点。
//
// 只读不写：返回清单让前端勾选，用户确认后照常走 /sources 保存。
// 这样「导入」和「保存」两步分开，导错了不会污染配置。
func (s *Server) handleMediaSourcesTVBox(w http.ResponseWriter, r *http.Request) {
	var in struct {
		URL  string `json:"url"`
		Text string `json:"text"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeErr(w, r, http.StatusBadRequest, "BAD_BODY", "请求体格式不对")
		return
	}
	src := strings.TrimSpace(in.Text)
	if src == "" {
		src = strings.TrimSpace(in.URL)
	}
	if src == "" {
		writeErr(w, r, http.StatusBadRequest, "EMPTY_SOURCE", "先粘一个配置地址，或把 JSON 贴进来")
		return
	}
	imp, err := s.media.ImportTVBox(r.Context(), src)
	if err != nil {
		writeErr(w, r, http.StatusBadRequest, "TVBOX_IMPORT", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, imp)
}

func atoi(s string) int {
	v, _ := strconv.Atoi(strings.TrimSpace(s))
	return v
}
