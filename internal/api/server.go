package api

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jiyueji/LookSaver/internal/auth"
	"github.com/jiyueji/LookSaver/internal/config"
	"github.com/jiyueji/LookSaver/internal/library"
	"github.com/jiyueji/LookSaver/internal/media"
	"github.com/jiyueji/LookSaver/internal/netguard"
	"github.com/jiyueji/LookSaver/internal/scrape"
	"github.com/jiyueji/LookSaver/internal/source/legado"
	"github.com/jiyueji/LookSaver/internal/store"
)

type Server struct {
	cfg   *config.Config
	st    *store.Store
	webFS fs.FS
	// 封面代理专用：不跟随重定向到奇怪的地方，超时也短一点
	imgClient *http.Client
	// netGuard 拦住书源/远程导入去访问内网（SSRF）。
	// 书源是用户导入的，任何能导入源的人都能把源指到 127.0.0.1:8080。
	netGuard *netguard.Guard
	// tgCache 是「频道内关键词搜索」的进程内缓存：找书页每搜一次就会
	// 到已登记的频道里现搜一遍，同一关键词短时间内不该重复打 t.me。
	tgCache *tgCache
	// tgClient 是抓 t.me 的共享客户端（连接池复用）。代理地址不在这里定，
	// 由 tgsrc.ClientFunc 每次建连前现问，见 config.ProxyNow。
	tgClientMu sync.Mutex
	tgClient   *http.Client
	// scrape 是 TMDB 刮削：默认关闭，只认用户自己填的 key
	scrape *scrape.Service
	// 登录/注册限流：这两个接口一次要跑一遍 Argon2id，不设限就是一个现成的 CPU/内存炸弹
	loginIP   *rateWindow
	loginUser *rateWindow
	// trustedProxies 是 LOOKSAVER_TRUSTED_PROXIES 解析出的网段：只有直连方
	// 落在这些网段里时才采信 X-Forwarded-For（见 limit.go 的 clientIP），
	// 否则伪造 XFF 就能绕过 IP 维度限流。
	trustedProxies []*net.IPNet
	// media 是二期的影视 / 音乐聚合层：搜索、详情、播放代理都走它。
	media *media.Engine
	// 书源轮转游标：每次搜索往后挪一批，让长尾源也能被轮到
	searchRotate atomic.Int64
	// lib 是三期的库业务层：书 / 影 / 音共用的入库、播放、下载地址解析。
	lib *library.Service
	// legadoEngine 是书源引擎。legado.Engine 自称并发安全、整个进程共用一个即可
	// （见 search.go 的注释）；以前每读一章正文都现造一个，等于每次都重新
	// TCP+TLS 握手，对 HTTPS 书源延迟直接翻倍，连接池也形同虚设。
	legadoEngine *legado.Engine
}

func New(cfg *config.Config, st *store.Store, webFS fs.FS) *Server {
	guard := netguard.New(cfg.AllowPrivateSources)
	s := &Server{
		cfg:      cfg,
		st:       st,
		webFS:    webFS,
		netGuard: guard,
		tgCache:  newTGCache(),
		// 同一 IP 每分钟最多 10 次、同一账号每分钟最多 6 次登录尝试
		loginIP:        newRateWindow(time.Minute, 10),
		loginUser:      newRateWindow(time.Minute, 6),
		trustedProxies: parseTrustedProxies(cfg.TrustedProxies),
		imgClient: &http.Client{
			Timeout: 10 * time.Second,
			// 封面代理有 host 预检，但预检与真正连接之间仍有 DNS rebinding 窗口，
			// 这里再加一道拨号级守卫，两个都过才算放行。
			Transport: guard.Transport(false, 16),
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) >= 3 {
					return http.ErrUseLastResponse
				}
				return nil
			},
		},
	}
	// 影音聚合层的缓存与出站客户端都在这里建一次；
	// 它和书源共用同一个 netguard，不给自己开后门。
	s.media = media.NewEngine(cfg, st, guard)
	s.lib = library.New(st, s.media)
	s.scrape = scrape.New(cfg.DBPath)
	s.legadoEngine = legado.NewEngineWithGuard(guard)
	// 导出件不能只进不出：一个 400 章的书就是十几 MB，导几本就把盘吃掉。
	// 后台慢慢清，规则写在 gc.go 里。
	s.startFileGC()
	return s
}

// Media 给 main 用：源订阅的定时轮询要在进程启动时挂上，
// 但它属于影音层，不该在 main 里重新造一个引擎。
func (s *Server) Media() *media.Engine { return s.media }

// engine 返回带 SSRF 守卫的书源引擎（进程内共用一个，连接池才有效）。
// 所有抓取都必须经过这里，不要在图省事的地方直接 legado.NewEngine()——
// 那样守卫就被绕过了。
func (s *Server) engine() *legado.Engine {
	return s.legadoEngine
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.handleHealth)
	mux.HandleFunc("POST /api/v1/setup", s.handleSetup)
	mux.HandleFunc("POST /api/v1/auth/login", s.handleLogin)
	mux.HandleFunc("POST /api/v1/auth/refresh", s.handleRefresh)
	mux.Handle("POST /api/v1/auth/logout", s.requireAuth(http.HandlerFunc(s.handleLogout)))
	mux.HandleFunc("POST /api/v1/auth/register", s.handleRegister)
	mux.HandleFunc("GET /api/v1/auth/register/mode", s.handleRegisterMode)
	mux.Handle("POST /api/v1/invites", s.requireAdmin(s.handleInviteCreate))
	mux.Handle("GET /api/v1/invites", s.requireAdmin(s.handleInviteList))
	mux.Handle("DELETE /api/v1/invites/{id}", s.requireAdmin(s.handleInviteDelete))
	mux.Handle("GET /api/v1/me", s.requireAuth(http.HandlerFunc(s.handleMe)))
	mux.Handle("GET /api/v1/search", s.requireAuth(http.HandlerFunc(s.handleSearch)))
	mux.Handle("GET /api/v1/book", s.requireAuth(http.HandlerFunc(s.handleSearchBook)))

	// ---- 二期：影 / 音 ----
	// 搜索与详情要登录；播放地址用签名自证，<video>/<audio> 才能直接用。
	mux.Handle("GET /api/v1/media/search", s.requireAuth(http.HandlerFunc(s.handleMediaSearch)))
	mux.Handle("GET /api/v1/media/sources", s.requireAuth(http.HandlerFunc(s.handleMediaSources)))
	mux.Handle("GET /api/v1/media/sources/health", s.requireAuth(http.HandlerFunc(s.handleMediaSourcesHealth)))
	// 冷却：搜索会跳过冷却中的源；手动解除要管理员，跟改配置是同一档
	mux.Handle("POST /api/v1/media/sources/cooldown", s.requireAdmin(http.HandlerFunc(s.handleMediaCooldownReset)))
	mux.Handle("POST /api/v1/media/sources/toggle", s.requireAdmin(http.HandlerFunc(s.handleMediaSourcesToggle)))
	// 推荐清单：只读本机 data/recommend_sources.json，仓库不带地址
	mux.Handle("GET /api/v1/media/sources/recommend", s.requireAuth(http.HandlerFunc(s.handleMediaSourcesRecommend)))
	// 源订阅：远程清单定时同步，写配置，所以整组要管理员
	mux.Handle("GET /api/v1/media/subscriptions", s.requireAdmin(http.HandlerFunc(s.handleSubscriptions)))
	mux.Handle("POST /api/v1/media/subscriptions", s.requireAdmin(http.HandlerFunc(s.handleSubscriptionCreate)))
	mux.Handle("PATCH /api/v1/media/subscriptions/{id}", s.requireAdmin(http.HandlerFunc(s.handleSubscriptionPatch)))
	mux.Handle("DELETE /api/v1/media/subscriptions/{id}", s.requireAdmin(http.HandlerFunc(s.handleSubscriptionDelete)))
	mux.Handle("POST /api/v1/media/subscriptions/{id}/refresh", s.requireAdmin(http.HandlerFunc(s.handleSubscriptionRefresh)))
	mux.Handle("PUT /api/v1/media/sources", s.requireAdmin(http.HandlerFunc(s.handleMediaSourcesSave)))
	// 音乐源登录态：扫码拿 Cookie / 手填 Cookie，都会写配置，按改配置的权限走
	mux.Handle("GET /api/v1/media/sources/qr", s.requireAdmin(http.HandlerFunc(s.handleMediaSourceQRNew)))
	mux.Handle("GET /api/v1/media/sources/qr/check", s.requireAdmin(http.HandlerFunc(s.handleMediaSourceQRCheck)))
	mux.Handle("PUT /api/v1/media/sources/cookie", s.requireAdmin(http.HandlerFunc(s.handleMediaSourceCookie)))
	// 识别：粘一个地址，返回它是哪种源。只读配置、不改配置，因此普通用户可用
	mux.Handle("POST /api/v1/media/sources/detect", s.requireAuth(http.HandlerFunc(s.handleMediaSourcesDetect)))
	// 读 TVBox / 影视仓 配置：只解析返回清单，不写配置，所以普通用户也能调
	mux.Handle("POST /api/v1/media/sources/tvbox", s.requireAuth(http.HandlerFunc(s.handleMediaSourcesTVBox)))
	mux.Handle("GET /api/v1/media/{id}", s.requireAuth(http.HandlerFunc(s.handleMediaDetail)))
	// 线路测速：详情页点一下才知道哪条快，不自动跑（免得一进详情就十几个请求）
	mux.Handle("GET /api/v1/media/speed", s.requireAuth(http.HandlerFunc(s.handleMediaSpeedTest)))
	mux.Handle("GET /api/v1/play/info", s.requireAuth(http.HandlerFunc(s.handlePlayInfo)))
	mux.Handle("GET /api/v1/play/lyric", s.requireAuth(http.HandlerFunc(s.handlePlayLyric)))
	mux.HandleFunc("GET /api/v1/play/manifest", s.handlePlayManifest)
	mux.HandleFunc("GET /api/v1/play/seg", s.handlePlaySeg)
	mux.HandleFunc("GET /api/v1/play/audio", s.handlePlayAudio)

	// ---- 直播（IPTV）：配置要管理员，看频道要登录，播放走签名 ----
	mux.Handle("GET /api/v1/live/config", s.requireAuth(http.HandlerFunc(s.handleLiveConfig)))
	mux.Handle("PUT /api/v1/live/config", s.requireAdmin(http.HandlerFunc(s.handleLiveConfigSave)))
	mux.Handle("GET /api/v1/live/channels", s.requireAuth(http.HandlerFunc(s.handleLiveChannels)))
	mux.Handle("GET /api/v1/live/recommend", s.requireAuth(http.HandlerFunc(s.handleLiveRecommend)))
	mux.Handle("POST /api/v1/live/refresh", s.requireAdmin(http.HandlerFunc(s.handleLiveRefresh)))
	mux.Handle("GET /api/v1/live/play", s.requireAuth(http.HandlerFunc(s.handleLivePlay)))
	mux.HandleFunc("GET /api/v1/live/hls", s.handleLiveHLS)

	// 下载：建任务要登录，取文件走签名（浏览器直接下，带不了头）
	mux.Handle("POST /api/v1/media/download", s.requireAuth(http.HandlerFunc(s.handleMediaDownloadCreate)))
	mux.Handle("GET /api/v1/media/download/{id}", s.requireAuth(http.HandlerFunc(s.handleMediaDownloadGet)))
	mux.HandleFunc("GET /api/v1/media/download/{id}/file", s.handleMediaDownloadFile)

	// ---- 三期：书架 / 影库 / 音仓共用一套库接口 ----
	mux.Handle("GET /api/v1/library", s.requireAuth(http.HandlerFunc(s.handleLibraryList)))
	mux.Handle("POST /api/v1/library", s.requireAuth(http.HandlerFunc(s.handleLibraryIngest)))
	mux.Handle("GET /api/v1/library/{id}", s.requireAuth(http.HandlerFunc(s.handleLibraryDetail)))
	mux.Handle("PATCH /api/v1/library/{id}", s.requireAuth(http.HandlerFunc(s.handleLibraryPatch)))
	mux.Handle("DELETE /api/v1/library/{id}", s.requireAuth(http.HandlerFunc(s.handleLibraryDelete)))
	mux.Handle("GET /api/v1/library/{id}/play", s.requireAuth(http.HandlerFunc(s.handleLibraryPlay)))
	mux.Handle("GET /api/v1/library/{id}/lyric", s.requireAuth(http.HandlerFunc(s.handleLibraryLyric)))
	// 续播：播放器上报 / 打开时查询，按媒体作品 ID 而不是库条目 ID
	mux.Handle("POST /api/v1/library/resume", s.requireAuth(http.HandlerFunc(s.handleLibraryResumeSave)))
	mux.Handle("GET /api/v1/library/resume", s.requireAuth(http.HandlerFunc(s.handleLibraryResumeGet)))
	// 片头片尾跳过：设一次，之后每集都生效
	mux.Handle("POST /api/v1/library/skip", s.requireAuth(http.HandlerFunc(s.handleLibrarySkipSave)))
	mux.Handle("GET /api/v1/library/skip", s.requireAuth(http.HandlerFunc(s.handleLibrarySkipGet)))
	// 播放流本身不带 Bearer（<video> 带不了头），靠 URL 里的签名自证
	mux.HandleFunc("GET /api/v1/library/stream", s.handleLibraryStream)
	// 刮削：配置只有管理员能改，候选与写回本人可用
	mux.Handle("GET /api/v1/scrape/config", s.requireAuth(http.HandlerFunc(s.handleScrapeConfig)))
	// 发现页：TMDB 趋势榜，服务端缓存 6 小时，未配 key 时回空列表 + hint
	mux.Handle("GET /api/v1/discover", s.requireAuth(http.HandlerFunc(s.handleDiscover)))
	mux.Handle("PUT /api/v1/scrape/config", s.requireAdmin(http.HandlerFunc(s.handleScrapeConfigSave)))
	mux.Handle("POST /api/v1/library/scrape/batch", s.requireAuth(http.HandlerFunc(s.handleScrapeBatch)))
	mux.Handle("GET /api/v1/library/{id}/scrape/candidates", s.requireAuth(http.HandlerFunc(s.handleScrapeCandidates)))
	mux.Handle("POST /api/v1/library/{id}/scrape", s.requireAuth(http.HandlerFunc(s.handleScrapeApply)))

	// 歌单：音仓左侧那一栏
	mux.Handle("GET /api/v1/playlists", s.requireAuth(http.HandlerFunc(s.handlePlaylistList)))
	mux.Handle("POST /api/v1/playlists", s.requireAuth(http.HandlerFunc(s.handlePlaylistCreate)))
	mux.Handle("POST /api/v1/playlists/import", s.requireAuth(http.HandlerFunc(s.handlePlaylistImport)))
	mux.Handle("DELETE /api/v1/playlists/{id}", s.requireAuth(http.HandlerFunc(s.handlePlaylistDelete)))
	// 改名与排序：音仓里整理歌单，不新增也不删歌
	mux.Handle("PATCH /api/v1/playlists/{id}", s.requireAuth(http.HandlerFunc(s.handlePlaylistRename)))
	mux.Handle("PUT /api/v1/playlists/{id}/order", s.requireAuth(http.HandlerFunc(s.handlePlaylistReorder)))
	mux.Handle("GET /api/v1/playlists/{id}/tracks", s.requireAuth(http.HandlerFunc(s.handlePlaylistTracks)))
	mux.Handle("POST /api/v1/playlists/{id}/tracks", s.requireAuth(http.HandlerFunc(s.handlePlaylistAddTrack)))
	mux.Handle("DELETE /api/v1/playlists/{id}/tracks/{itemId}", s.requireAuth(http.HandlerFunc(s.handlePlaylistRemoveTrack)))

	// 阅读链路：目录 / 正文 / 书架 / 进度
	mux.Handle("GET /api/v1/sources/{id}/toc", s.requireAuth(http.HandlerFunc(s.handleTOC)))
	mux.Handle("GET /api/v1/sources/{id}/chapters/{idx}", s.requireAuth(http.HandlerFunc(s.handleChapter)))
	mux.Handle("GET /api/v1/shelf", s.requireAuth(http.HandlerFunc(s.handleShelfList)))
	mux.Handle("POST /api/v1/shelf", s.requireAuth(http.HandlerFunc(s.handleShelfAdd)))
	mux.Handle("DELETE /api/v1/shelf/{bookId}", s.requireAuth(http.HandlerFunc(s.handleShelfRemove)))
	// 封面代理不吃 Bearer 头（<img> 带不了请求头），只做图片转发，内网地址在 handler 里挡住
	mux.HandleFunc("GET /api/v1/img", s.handleImageProxy)
	mux.Handle("GET /api/v1/progress/{bookId}", s.requireAuth(http.HandlerFunc(s.handleProgressGet)))
	mux.Handle("PUT /api/v1/progress/{bookId}", s.requireAuth(http.HandlerFunc(s.handleProgressPut)))
	mux.Handle("POST /api/v1/exports", s.requireAuth(http.HandlerFunc(s.handleExportCreate)))
	mux.Handle("POST /api/v1/exports/from-source", s.requireAuth(http.HandlerFunc(s.handleExportFromSource)))
	mux.Handle("GET /api/v1/exports/{id}", s.requireAuth(http.HandlerFunc(s.handleExportGet)))
	mux.Handle("GET /api/v1/exports/{id}/file", s.requireAuth(http.HandlerFunc(s.handleExportDownload)))
	mux.Handle("POST /api/v1/exports/{id}/upload", s.requireAuth(http.HandlerFunc(s.handleExportUpload)))
	// 配置导出：只有管理员能导，里面可能带 Jellyfin / Navidrome 的凭据
	mux.Handle("GET /api/v1/config/export", s.requireAdmin(http.HandlerFunc(s.handleConfigExportSummary)))
	mux.Handle("GET /api/v1/config/export/{kind}", s.requireAdmin(http.HandlerFunc(s.handleConfigExport)))
	mux.Handle("GET /api/v1/uploads/{id}", s.requireAuth(http.HandlerFunc(s.handleUploadGet)))
	mux.Handle("GET /api/v1/jobs", s.requireAuth(http.HandlerFunc(s.handleJobsList)))
	mux.Handle("DELETE /api/v1/jobs/{id}", s.requireAuth(http.HandlerFunc(s.handleJobDelete)))
	mux.Handle("POST /api/v1/jobs/{id}/retry", s.requireAuth(http.HandlerFunc(s.handleJobRetry)))

	// 网盘：绑定账号、体检、转存（转存是任务化的，查进度走 /transfers/{id}）
	mux.Handle("POST /api/v1/drives", s.requireAuth(http.HandlerFunc(s.handleDriveBind)))
	mux.Handle("GET /api/v1/drives", s.requireAuth(http.HandlerFunc(s.handleDriveList)))
	mux.Handle("POST /api/v1/drives/{id}/check", s.requireAuth(http.HandlerFunc(s.handleDriveCheck)))
	mux.Handle("GET /api/v1/drives/{id}/dirs", s.requireAuth(http.HandlerFunc(s.handleDriveDirs)))
	mux.Handle("DELETE /api/v1/drives/{id}", s.requireAuth(http.HandlerFunc(s.handleDriveDelete)))
	mux.Handle("POST /api/v1/transfers", s.requireAuth(http.HandlerFunc(s.handleTransferCreate)))
	mux.Handle("POST /api/v1/transfers/preview", s.requireAuth(http.HandlerFunc(s.handleTransferPreview)))
	mux.Handle("GET /api/v1/transfers/{id}", s.requireAuth(http.HandlerFunc(s.handleTransferGet)))

	// 网盘分享库：搜索时和书源并联，给结果补 shareUrl。写操作只给管理员。
	mux.Handle("POST /api/v1/shares/import", s.requireAdmin(s.handleShareImport))
	mux.Handle("GET /api/v1/shares", s.requireAdmin(s.handleShareList))
	mux.Handle("DELETE /api/v1/shares/{id}", s.requireAdmin(s.handleShareDelete))
	mux.Handle("PATCH /api/v1/shares/{id}", s.requireAdmin(s.handleShareUpdate))

	// 用户管理：邀请码和账号都在「设置」页里，两件事同一种权限，不再拆两个页面。
	mux.Handle("GET /api/v1/users", s.requireAdmin(s.handleUserList))
	mux.Handle("PATCH /api/v1/users/{id}", s.requireAdmin(s.handleUserUpdate))
	mux.Handle("POST /api/v1/users/{id}/password", s.requireAdmin(s.handleUserResetPassword))
	mux.Handle("DELETE /api/v1/users/{id}", s.requireAdmin(s.handleUserDelete))

	// Telegram 频道抓取：给分享库自动进料。同步是同步执行的（最多翻 5 页），
	// 失败要立刻告诉用户是网络不通还是频道不对。
	mux.Handle("GET /api/v1/tg/channels", s.requireAdmin(s.handleTGChannelList))
	mux.Handle("POST /api/v1/tg/channels", s.requireAdmin(s.handleTGChannelAdd))
	mux.Handle("DELETE /api/v1/tg/channels/{id}", s.requireAdmin(s.handleTGChannelDelete))
	mux.Handle("PATCH /api/v1/tg/channels/{id}", s.requireAdmin(s.handleTGChannelUpdate))
	mux.Handle("PUT /api/v1/tg/channels/{id}", s.requireAdmin(s.handleTGChannelUpdate))
	mux.Handle("POST /api/v1/tg/channels/{id}/sync", s.requireAdmin(s.handleTGSync))
	mux.Handle("GET /api/v1/tg/diagnose", s.requireAdmin(s.handleTGDiagnose))
	mux.Handle("POST /api/v1/tg/sync", s.requireAdmin(s.handleTGSyncAll))
	// 频道内关键词搜索：找书页会自动走这条路，这个接口用来手动排查
	mux.Handle("GET /api/v1/tg/search", s.requireAdmin(s.handleTGSearch))

	// 书源管理：仅管理员。导入会主动访问外部地址，不能开放给普通用户。
	mux.Handle("POST /api/v1/sources/import", s.requireAdmin(s.handleSourceImport))
	mux.Handle("GET /api/v1/sources", s.requireAdmin(s.handleSourceList))
	mux.Handle("GET /api/v1/sources/stats", s.requireAdmin(s.handleSourceStats))
	mux.Handle("POST /api/v1/sources/probe", s.requireAdmin(s.handleSourceProbe))
	mux.Handle("POST /api/v1/sources/check", s.requireAdmin(s.handleSourceCheck))
	mux.Handle("GET /api/v1/sources/{id}/debug", s.requireAdmin(s.handleSourceDebug))
	mux.Handle("PATCH /api/v1/sources/{id}", s.requireAdmin(s.handleSourceUpdate))
	mux.Handle("DELETE /api/v1/sources/{id}", s.requireAdmin(s.handleSourceDelete))

	mux.Handle("/", s.spaHandler())
	// 顺序有讲究：安全头最外层（错误响应也要带），gzip 贴在最里面
	// （它要看到 handler 设好的 Content-Type 才能决定压不压）。
	return withRecover(withRequestID(withSecurityHeaders(withLogging(withGzip(mux)))))
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "time": time.Now().Unix()})
}

type credentials struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

type authResult struct {
	Token        string `json:"token"`
	RefreshToken string `json:"refreshToken"`
	ExpiresAt    int64  `json:"expiresAt"`
	// ImgKey 是给 <img src> 用的看图凭证（7 天），不是 access token。
	// 前端只把它拼在封面 URL 上，泄漏了也只能取图。
	ImgKey    string `json:"imgKey,omitempty"`
	ImgKeyExp int64  `json:"imgKeyExpiresAt,omitempty"`
	User      struct {
		ID       int64  `json:"id"`
		Username string `json:"username"`
		Role     string `json:"role"`
	} `json:"user"`
}

// handleSetup 仅在系统还没有任何用户时可用，用于首次初始化管理员。
func (s *Server) handleSetup(w http.ResponseWriter, r *http.Request) {
	n, err := s.st.CountUsers(r.Context())
	if err != nil {
		writeErr(w, r, http.StatusInternalServerError, "DB_ERROR", "读取用户失败")
		return
	}
	if n > 0 {
		writeErr(w, r, http.StatusConflict, "ALREADY_INITIALIZED", "系统已完成初始化")
		return
	}
	var in credentials
	if err := decodeJSON(r, &in); err != nil {
		writeErr(w, r, http.StatusBadRequest, "BAD_REQUEST", "请求体格式错误")
		return
	}
	in.Username = strings.TrimSpace(in.Username)
	if len(in.Username) < 3 || len(in.Password) < 8 {
		writeErr(w, r, http.StatusBadRequest, "WEAK_INPUT", "用户名至少 3 位，密码至少 8 位")
		return
	}
	hash, err := auth.HashPassword(in.Password)
	if err != nil {
		writeErr(w, r, http.StatusInternalServerError, "HASH_FAILED", "密码处理失败")
		return
	}
	u, err := s.st.CreateUser(r.Context(), in.Username, hash, "admin")
	if err != nil {
		writeErr(w, r, http.StatusInternalServerError, "DB_ERROR", "创建管理员失败")
		return
	}
	s.issue(w, r, u.ID, u.Username, u.Role, u.TokenVer)
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var in credentials
	if err := decodeJSON(r, &in); err != nil {
		writeErr(w, r, http.StatusBadRequest, "BAD_REQUEST", "请求体格式错误")
		return
	}
	// 每次登录都要跑一遍 Argon2id，先按 IP 和账号各限一次频，别让人用登录接口当 CPU 炸弹
	ip := s.clientIP(r.RemoteAddr, r.Header.Get("X-Forwarded-For"))
	userKey := strings.ToLower(strings.TrimSpace(in.Username))
	now := time.Now()
	if !s.loginIP.allow("ip:"+ip, now) || !s.loginUser.allow("user:"+userKey, now) {
		writeErr(w, r, http.StatusTooManyRequests, "TOO_MANY_ATTEMPTS", "登录尝试太频繁，等一分钟再试")
		return
	}
	u, err := s.st.UserByUsername(r.Context(), strings.TrimSpace(in.Username))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeErr(w, r, http.StatusUnauthorized, "BAD_CREDENTIALS", "用户名或密码错误")
			return
		}
		writeErr(w, r, http.StatusInternalServerError, "DB_ERROR", "读取用户失败")
		return
	}
	if u.Status != "active" || !auth.VerifyPassword(in.Password, u.PasswordHash) {
		writeErr(w, r, http.StatusUnauthorized, "BAD_CREDENTIALS", "用户名或密码错误")
		return
	}
	s.st.TouchLogin(r.Context(), u.ID)
	s.issue(w, r, u.ID, u.Username, u.Role, u.TokenVer)
}

func (s *Server) issue(w http.ResponseWriter, r *http.Request, uid int64, username, role string, ver int64) {
	token, exp, err := auth.IssueAccessToken(s.cfg.Secret, uid, username, role, ver)
	if err != nil {
		writeErr(w, r, http.StatusInternalServerError, "TOKEN_FAILED", "签发令牌失败")
		return
	}
	refresh, _, err := auth.IssueRefreshToken(s.cfg.Secret, uid, username, role, ver)
	if err != nil {
		writeErr(w, r, http.StatusInternalServerError, "TOKEN_FAILED", "签发令牌失败")
		return
	}
	var out authResult
	out.Token = token
	out.RefreshToken = refresh
	out.ExpiresAt = exp.Unix()
	imgKey, imgExp := auth.SignImgKey(s.cfg.Secret, uid)
	out.ImgKey = imgKey
	out.ImgKeyExp = imgExp.Unix()
	out.User.ID = uid
	out.User.Username = username
	out.User.Role = role
	writeJSON(w, http.StatusOK, out)
}

// handleRefresh 用 refresh 换新的 access：前端 401 时静默续期，用户读着书不会被弹回登录页。
func (s *Server) handleRefresh(w http.ResponseWriter, r *http.Request) {
	var in struct {
		RefreshToken string `json:"refreshToken"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeErr(w, r, http.StatusBadRequest, "BAD_REQUEST", "请求体格式错误")
		return
	}
	claims, err := auth.ParseRefreshToken(s.cfg.Secret, strings.TrimSpace(in.RefreshToken))
	if err != nil {
		writeErr(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "登录已过期，请重新登录")
		return
	}
	// 用户可能已被停用或删号，续期时必须复查，不能只信令牌
	u, err := s.st.UserByID(r.Context(), claims.UserID)
	if err != nil || u.Status != "active" {
		writeErr(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "账号不可用，请重新登录")
		return
	}
	// 改密 / 停用 / 登出都会把版本号 +1：手上这张旧 refresh 不能再换出新 access
	if claims.Ver != u.TokenVer {
		writeErr(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "登录已失效（密码或账号状态有变更），请重新登录")
		return
	}
	s.issue(w, r, u.ID, u.Username, u.Role, u.TokenVer)
}

// handleLogout 除了让前端清本地令牌，还要在服务端把版本号 +1：
// 不然"登出"只是本地删了 token，手里那张 refresh 还能续出新的 access。
func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	claims := ClaimsFrom(r.Context())
	if claims != nil {
		if err := s.st.RevokeTokens(r.Context(), claims.UserID); err != nil {
			slog.Warn("撤销 refresh token 失败", "user", claims.UserID, "err", err)
		}
		slog.Info("用户已登出", "user", claims.UserID)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	claims := ClaimsFrom(r.Context())
	if claims == nil {
		writeErr(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "未登录")
		return
	}
	u, err := s.st.UserByID(r.Context(), claims.UserID)
	if err != nil {
		writeErr(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "用户不存在")
		return
	}
	imgKey, imgExp := auth.SignImgKey(s.cfg.Secret, u.ID)
	writeJSON(w, http.StatusOK, map[string]any{
		"id":              u.ID,
		"username":        u.Username,
		"role":            u.Role,
		"createdAt":       u.CreatedAt.Unix(),
		"imgKey":          imgKey,
		"imgKeyExpiresAt": imgExp.Unix(),
	})
}

func writeEvent(w http.ResponseWriter, event string, payload any) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	_, _ = w.Write([]byte("event: " + event + "\n"))
	_, _ = w.Write([]byte("data: " + string(raw) + "\n\n"))
}

type ctxClaims string

const claimsKey ctxClaims = "claims"

func ClaimsFrom(ctx context.Context) *auth.Claims {
	if v, ok := ctx.Value(claimsKey).(*auth.Claims); ok {
		return v
	}
	return nil
}

func (s *Server) requireAdmin(next http.HandlerFunc) http.Handler {
	return s.requireAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		claims := ClaimsFrom(r.Context())
		if claims == nil || claims.Role != "admin" {
			writeErr(w, r, http.StatusForbidden, "FORBIDDEN", "需要管理员权限")
			return
		}
		next(w, r)
	}))
}

// requireAuth 只验签名不回查数据库：停用/降级一个账号后，他手上还没过期的
// access token 在剩余寿命内（最长 15 分钟）仍然可用——包括 admin 权限。
// 这是刻意的性能取舍（每个请求都查库太贵），真正的吊销闸门在 refresh 一侧
// （token_ver 校验），15 分钟后 access 过期就再也续不上。改这里前先想清楚。
func (s *Server) requireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw := r.Header.Get("Authorization")
		if !strings.HasPrefix(raw, "Bearer ") {
			writeErr(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "缺少令牌")
			return
		}
		claims, err := auth.ParseAccessToken(s.cfg.Secret, strings.TrimSpace(strings.TrimPrefix(raw, "Bearer ")))
		if err != nil {
			writeErr(w, r, http.StatusUnauthorized, "TOKEN_INVALID", "令牌无效或已过期")
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), claimsKey, claims)))
	})
}

func (s *Server) spaHandler() http.Handler {
	fileServer := http.FileServer(http.FS(s.webFS))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(r.URL.Path, "/")
		if p == "" {
			p = "index.html"
		}
		if _, err := fs.Stat(s.webFS, p); err != nil {
			// API 前缀永远不交给前端：否则前端 request() 拿到一整页 html（200），
			// JSON.parse 失败，报出来的错误跟真实原因完全不搭。
			if strings.HasPrefix(r.URL.Path, "/api/") {
				writeErr(w, r, http.StatusNotFound, "NOT_FOUND", "接口不存在")
				return
			}
			// 带扩展名的静态资源（图片/脚本/字体）找不到就真 404。
			// 回退成 index.html 会让浏览器拿到 text/html 200，加载失败的现场更难查。
			if name := p[strings.LastIndex(p, "/")+1:]; strings.Contains(name, ".") {
				http.NotFound(w, r)
				return
			}
			r.URL.Path = "/"
			// 前端路由回退给 index.html，同样不能被缓存
			w.Header().Set("Cache-Control", "no-cache")
		} else {
			switch {
			case strings.HasSuffix(p, ".webmanifest"):
				// Go 内置 mime 表里没有 webmanifest，不显式给会变成 octet-stream，
				// 浏览器就不认这个 PWA 了
				w.Header().Set("Content-Type", "application/manifest+json")
			case p == "sw.js":
				// Service Worker 自己不能被长缓存，否则更新永远发不出去
				w.Header().Set("Cache-Control", "no-cache")
			case strings.HasPrefix(p, "assets/"):
				// Vite 产物带内容哈希：内容变了文件名就变了，可以放心长缓存。
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			case p == "index.html":
				// 入口文件绝对不能缓存：它引用的是一批新的哈希文件名，
				// 老 index 会让用户一直跑旧代码（Service Worker 也兜不住这一层）。
				w.Header().Set("Cache-Control", "no-cache")
			default:
				// 图标、manifest 这类固定文件名：缓存一天，改版当天能生效
				w.Header().Set("Cache-Control", "public, max-age=86400")
			}
		}
		fileServer.ServeHTTP(w, r)
	})
}
