import { toastError } from '../lib/toast'

export interface User {
  id: number
  username: string
  role: 'admin' | 'user'
  createdAt: number
}
export interface LoginResp {
  token: string
  refreshToken?: string
  /** 封面地址专用的短期凭证：<img> 带不了 Bearer 头，用它代替 access token */
  imgKey?: string
  imgKeyExpiresAt?: number
  user: User
}

const TOKEN_KEY = 'looksaver.token'
const REFRESH_KEY = 'looksaver.refresh'
const USER_KEY = 'looksaver.user'
const IMG_KEY = 'looksaver.imgkey'

// 多标签同步：A 标签登出（或被 401 踢出）后，B 标签不会立刻知道，会继续拿
// 旧 token 打接口、吃一串 401 红字才被踢回登录页。storage 事件是跨标签的
// 标准通知渠道（本标签自己写的不会触发，只广播给别的标签）。
if (typeof window !== 'undefined') {
  window.addEventListener('storage', (e) => {
    if (e.key === TOKEN_KEY && e.newValue === null) {
      window.dispatchEvent(new CustomEvent('looksaver:unauthorized'))
    }
  })
}

// 看图凭证：只够取封面，泄漏了也调不了任何业务接口。
// 7 天有效，登录/续期/进页面时都会顺带刷新。
export function getImgKey(): string {
  return localStorage.getItem(IMG_KEY) ?? ''
}

export function setImgKey(k?: string) {
  if (k) localStorage.setItem(IMG_KEY, k)
  else localStorage.removeItem(IMG_KEY)
}

/**
 * 老用户升级上来时本地只有 access token、没有看图凭证，
 * 结果所有封面会 401 变成灰块。这里补一次：拿 /me 换一张新的凭证。
 * 失败就算了，下次登录会重发。
 */
export async function syncImgKey(): Promise<void> {
  if (!getToken() || getImgKey()) return
  try {
    const r = await request<User & { imgKey?: string }>('/api/v1/me')
    if (r.imgKey) setImgKey(r.imgKey)
  } catch {
    /* 静默：封面挂不出来不影响主流程 */
  }
}

export function getToken(): string {
  return localStorage.getItem(TOKEN_KEY) ?? ''
}

export function setToken(t: string) {
  if (t) localStorage.setItem(TOKEN_KEY, t)
  else localStorage.removeItem(TOKEN_KEY)
}

export function getRefreshToken(): string {
  return localStorage.getItem(REFRESH_KEY) ?? ''
}

export function setRefreshToken(t: string) {
  if (t) localStorage.setItem(REFRESH_KEY, t)
  else localStorage.removeItem(REFRESH_KEY)
}

export function clearAuth() {
  setToken('')
  setRefreshToken('')
  setImgKey('')
  setUser(null)
}

// 401 时静默续期。并发请求同时 401 会一起打 refresh，
// 用同一个 Promise 收口，避免把一次过期放大成 N 次刷新。
let refreshing: Promise<boolean> | null = null

async function tryRefresh(): Promise<boolean> {
  const rt = getRefreshToken()
  if (!rt) return false
  if (refreshing) return refreshing
  refreshing = (async () => {
    try {
      const res = await fetch('/api/v1/auth/refresh', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ refreshToken: rt })
      })
      if (!res.ok) return false
      const data = (await res.json()) as LoginResp
      if (!data?.token) return false
      setToken(data.token)
      if (data.refreshToken) setRefreshToken(data.refreshToken)
      if (data.imgKey) setImgKey(data.imgKey)
      return true
    } catch {
      return false
    } finally {
      // 让下一轮过期还能再试一次
      setTimeout(() => (refreshing = null), 0)
    }
  })()
  return refreshing
}

/**
 * 不走 request() 的那几条路：SSE 搜索、FormData 导入书源、下载 blob 文件。
 * 它们以前各自裸 fetch，挂了 15 分钟以上的 token 一过期就是硬 401；
 * 这里统一走一遍「401 → 刷新一次 → 重试」，跟 request() 保持同一套行为。
 */
async function authedFetch(path: string, init: RequestInit = {}, retried = false): Promise<Response> {
  const headers = new Headers(init.headers)
  const token = getToken()
  if (token && !headers.has('Authorization')) headers.set('Authorization', `Bearer ${token}`)
  const res = await fetch(path, { ...init, headers })
  if (res.status === 401 && !retried && (await tryRefresh())) return authedFetch(path, init, true)
  // 续期也失败（被停用 / refresh 过期）：跟 request() 同一套收尾。以前这里只把
  // 401 原样丢回去，搜索页就只会反复弹「搜索失败（401）」，要等别的普通请求
  // 触发登出分支才被踢回登录页。
  if (res.status === 401) {
    clearAuth()
    toastError('登录已过期，请重新登录')
    window.dispatchEvent(new CustomEvent('looksaver:unauthorized'))
  }
  return res
}

export function getUser(): User | null {
  const raw = localStorage.getItem(USER_KEY)
  if (!raw) return null
  try {
    return JSON.parse(raw) as User
  } catch {
    return null
  }
}

export function setUser(u: User | null) {
  if (u) localStorage.setItem(USER_KEY, JSON.stringify(u))
  else localStorage.removeItem(USER_KEY)
}

async function request<T>(path: string, init: RequestInit = {}, retried = false, silent = false): Promise<T> {
  const headers = new Headers(init.headers)
  headers.set('Content-Type', 'application/json')
  const token = getToken()
  if (token) headers.set('Authorization', `Bearer ${token}`)

  let res: Response
  try {
    res = await fetch(path, { ...init, headers })
  } catch (err: any) {
    // 浏览器层面就失败了（服务没起来、断网、被代理拦）：原话是 Failed to fetch，翻成人话
    if (err?.name === 'AbortError') throw err
    const msg = '连不上服务：确认服务已启动、网络正常'
    if (!silent) toastError(msg)
    throw new ApiError(msg, 0, 'NETWORK')
  }

  const text = await res.text()
  // 服务端异常时可能不是 JSON（代理页、502 之类），不能让它变成 JSON.parse 的报错
  let body: any = null
  if (text) {
    try {
      body = JSON.parse(text)
    } catch {
      body = null
    }
  }
  if (!res.ok) {
    const msg =
      body?.error?.message || body?.message || `请求失败（${res.status}）`
    const code = body?.error?.code || body?.code
    const isAuth = path.startsWith('/api/v1/auth/') || path.startsWith('/api/v1/setup')

    // 令牌过期：先拿 refresh 静默续一次，续上了就重放这次请求；
    // 续不上（或被停用）才清状态、踢回登录页。
    if (res.status === 401 && !isAuth) {
      if (!retried && (await tryRefresh())) {
        return request<T>(path, init, true, silent)
      }
      clearAuth()
      toastError('登录已过期，请重新登录')
      window.dispatchEvent(new CustomEvent('looksaver:unauthorized'))
      throw new ApiError('登录已过期，请重新登录', 401, code)
    }

    // 所有接口错误都弹出来。页面里想再写一遍内联提示也没关系，这里是兜底。
    if (!silent) toastError(msg)
    throw new ApiError(msg, res.status, code)
  }
  return body as T
}

export class ApiError extends Error {
  constructor(
    message: string,
    readonly status: number,
    readonly code?: string
  ) {
    super(message)
  }
}

export function login(username: string, password: string) {
  return request<LoginResp>('/api/v1/auth/login', {
    method: 'POST',
    body: JSON.stringify({ username, password })
  })
}

export function me() {
  return request<User>('/api/v1/me')
}

// 登出：服务端只记一条日志（没有会话表），真正的清理在本地
export async function logout(): Promise<void> {
  try {
    await request<void>('/api/v1/auth/logout', { method: 'POST' })
  } catch {
    /* 令牌已经过期也算登出成功，本地照样清 */
  } finally {
    clearAuth()
  }
}

export function setup(username: string, password: string) {
  return request<LoginResp>('/api/v1/setup', {
    method: 'POST',
    body: JSON.stringify({ username, password })
  })
}

export interface RegisterMode {
  allowRegister: boolean
  needInvite: boolean
}

// 登录页要先知道「敞开注册」还是「必须有邀请码」，才知道画不画那个输入框。
export function registerMode() {
  return request<RegisterMode>('/api/v1/auth/register/mode')
}

export function register(username: string, password: string, invite: string) {
  return request<LoginResp>('/api/v1/auth/register', {
    method: 'POST',
    body: JSON.stringify({ username, password, invite })
  })
}

export interface InviteItem {
  id: number
  code: string
  createdAt: number
  expiresAt?: number
  usedBy?: number
}

export function listInvites() {
  return request<{ items: InviteItem[]; unused: number }>('/api/v1/invites')
}

export function createInvites(count: number, expiresHours: number) {
  return request<{ items: InviteItem[] }>('/api/v1/invites', {
    method: 'POST',
    body: JSON.stringify({ count, expiresHours })
  })
}

export function deleteInvite(id: number) {
  return request<{ ok: boolean }>(`/api/v1/invites/${id}`, { method: 'DELETE' })
}

export interface UserItem {
  id: number
  username: string
  role: 'admin' | 'user'
  status: 'active' | 'disabled'
  createdAt: number
  // 今日用量（导出/转存条数），配额打开时管理员靠它看谁用满了
  usage?: { exports: number; transfers: number }
}

export function listUsers() {
  return request<{ items: UserItem[]; limits?: { dailyExport: number; dailyTransfer: number } }>(
    '/api/v1/users'
  )
}

export function updateUser(id: number, patch: { role?: string; status?: string }) {
  return request<{ ok: boolean }>(`/api/v1/users/${id}`, {
    method: 'PATCH',
    body: JSON.stringify(patch)
  })
}

export function resetUserPassword(id: number, password: string) {
  return request<{ ok: boolean }>(`/api/v1/users/${id}/password`, {
    method: 'POST',
    body: JSON.stringify({ password })
  })
}

export function deleteUser(id: number) {
  return request<{ ok: boolean }>(`/api/v1/users/${id}`, { method: 'DELETE' })
}

export interface SearchBook {
  key: string
  title: string
  author?: string
  cover?: string
  intro?: string
  sources: { sourceId: number; sourceName: string; latestChapter?: string; bookUrl?: string }[]
  /** 来自网盘分享类结果时才有：卡片上的「转存网盘」靠它决定是否可点 */
  shareUrl?: string
  passcode?: string
  /** 这条分享从哪来：tg（电报频道抓来）/ manual（手工贴的）。找书页二级 tab 靠它分流 */
  shareOrigin?: string
  /** 分享自己的类型：book / tv / music…（来自频道分类）；书源结果没有这个字段 */
  shareKind?: string
  /** 抓这条分享的频道名（不带 @），卡片上写「来自 @xxx」 */
  shareSource?: string
  /** 这条结果涉及的网盘（quark / 115 / aliyun…），有几个写几个 */
  shareDrives?: string[]
  /** 同一本书在其它网盘的分享（每个平台一条）：转存弹窗里换账号时按平台换链接 */
  offers?: { driveType: string; url: string; passcode?: string; source?: string }[]
}

/** 详情页深链回查：服务端缓存了最近搜过的书，换设备/清 localStorage 也能打开。 */
export function fetchSearchBook(key: string) {
  return request<SearchBook>(`/api/v1/book?key=${encodeURIComponent(key)}`)
}

export interface SearchEvent {
  query: string
  stage?: string
  books?: SearchBook[]
  total?: number
  elapsedMs?: number
  message?: string
  sources?: number
  /** 库里可用的源总数：配合 sources 显示「这轮查了 16 / 共 2265 条」 */
  sourcesTotal?: number
  /** 这轮是否开了深度搜索 */
  deep?: boolean
  answered?: number
  failed?: number
  /** stage=slow 时还在查的源数量：用来解释「为什么还在转」 */
  remaining?: number
  /** 这次启用了几个影音源（0 表示没配，搜索时压根不会去问） */
  mediaSources?: number
  /** 影音那条腿是否在预算内回了包：false 说明只是没等到，不是 0 条 */
  mediaSent?: boolean
  /** 这轮启用了盘搜 */
  panTried?: boolean
  /** 盘搜没在预算内回来：这一腿整个缺席，要单独提示 */
  panTimedOut?: boolean
  /** 这轮启用了几个电报频道（0 表示没登记频道，搜索时不会去问） */
  tgTotal?: number
  /** stage=tg 时逐频道的结果：查过没有、命中几条、为什么失败 */
  tgChannels?: TGChannelHit[]
}

/** 一次频道搜索的结果，用来在搜索页把「频道」也算成一个源 */
export interface TGChannelHit {
  channel: string
  kind?: string
  ok: boolean
  found: number
  error?: string
  cached?: boolean
}

/**
 * 搜索走 SSE，但用 fetch + ReadableStream 而非 EventSource：
 * EventSource 不能带 Authorization 头。
 */
export async function searchStream(
  q: string,
  onEvent: (event: string, data: SearchEvent) => void,
  signal?: AbortSignal,
  /** strict：只留书名里真有这个词的结果，默认关 */
  opts: { strict?: boolean; deep?: boolean } = {}
): Promise<void> {
  const headers: Record<string, string> = { Accept: 'text/event-stream' }
  const token = getToken()
  if (token) headers.Authorization = `Bearer ${token}`

  const qs = `q=${encodeURIComponent(q)}${opts.strict ? '&strict=1' : ''}${opts.deep ? '&deep=1' : ''}`
  const res = await authedFetch(`/api/v1/search?${qs}`, { headers, signal })
  if (!res.ok) throw new ApiError(`搜索失败（${res.status}）`, res.status)
  if (!res.body) throw new ApiError('浏览器不支持流式响应', 0)

  const reader = res.body.getReader()
  const decoder = new TextDecoder()
  let buf = ''

  for (;;) {
    const { done, value } = await reader.read()
    if (done) break
    buf += decoder.decode(value, { stream: true })

    let idx = buf.indexOf('\n\n')
    while (idx >= 0) {
      const frame = buf.slice(0, idx)
      buf = buf.slice(idx + 2)
      let name = 'message'
      let data = ''
      for (const line of frame.split('\n')) {
        if (line.startsWith('event:')) name = line.slice(6).trim()
        else if (line.startsWith('data:')) data += line.slice(5).trim()
      }
      if (data) {
        try {
          onEvent(name, JSON.parse(data) as SearchEvent)
        } catch {
          /* 忽略半包 */
        }
      }
      idx = buf.indexOf('\n\n')
    }
  }
}

// ---------- 书源管理 ----------

export interface SourceRow {
  id: number
  name: string
  url: string
  group: string
  tier: 'l1' | 'l2_js' | 'needs_js' | 'incomplete'
  enabled: boolean
  probeStatus: string
  probeLatencyMs?: number
  probeAt?: string
  /** 近 7 天探测成功次数 / 总次数，0/0 表示这周没测过 */
  probe7dOk: number
  probe7dTotal: number
  /** '' | ok | empty | fail —— 规则体检结果 */
  ruleStatus: string
  ruleHits: number
  ruleError: string
  ruleKeyword: string
  ruleTestedAt?: string
  createdAt: string
}

export interface SourceStats {
  total: number
  enabled: number
  byTier: Record<string, number>
  byStatus: Record<string, number>
  byRule: Record<string, number>
  probed: number
  reachable: number
  /** 规则体检通过、能真正搜出书的源数 */
  usable: number
  /** 做过规则体检的源数 */
  ruleTested: number
}

export interface ImportResult {
  received: number
  inserted: number
  updated: number
  skipped: number
  invalid: { index: number; name?: string; reason: string }[]
  truncated: boolean
  elapsedMs: number
  stats: SourceStats
}

export function sourceStats() {
  return request<SourceStats>('/api/v1/sources/stats')
}

export function sourceList(params: { q?: string; tier?: string; page?: number; size?: number }) {
  const search = new URLSearchParams()
  if (params.q) search.set('q', params.q)
  if (params.tier && params.tier !== 'all') search.set('tier', params.tier)
  search.set('page', String(params.page ?? 1))
  search.set('size', String(params.size ?? 50))
  return request<{ items: SourceRow[]; total: number; page: number; size: number }>(
    `/api/v1/sources?${search.toString()}`
  )
}

/** 导入：传 File 走 multipart，传字符串走 JSON（url 或 data） */
export async function sourceImport(input: File | { url?: string; data?: string }) {
  const headers: Record<string, string> = {}
  const token = getToken()
  if (token) headers.Authorization = `Bearer ${token}`

  let body: BodyInit
  if (input instanceof File) {
    const form = new FormData()
    form.append('file', input)
    body = form
  } else {
    headers['Content-Type'] = 'application/json'
    body = JSON.stringify(input)
  }

  const res = await authedFetch('/api/v1/sources/import', { method: 'POST', headers, body })
  const text = await res.text()
  const parsed = text ? JSON.parse(text) : null
  if (!res.ok) {
    throw new ApiError(parsed?.message || `导入失败（${res.status}）`, res.status, parsed?.code)
  }
  return parsed as ImportResult
}

export function sourceProbe(limit = 200, ids?: number[]) {
  return request<{ probed: number; remaining: number; elapsedMs: number; stats: SourceStats }>(
    '/api/v1/sources/probe',
    { method: 'POST', body: JSON.stringify({ limit, ids }) }
  )
}

export interface RuleCheckItem {
  id: number
  name: string
  state: 'ok' | 'empty' | 'fail'
  hits: number
  error?: string
  ms: number
  stage?: string
}

/** 规则体检：用真实关键词跑一批源，结果写库 */
export function sourceCheck(params: { keyword?: string; ids?: number[]; limit?: number } = {}) {
  return request<{
    keyword: string
    checked: number
    ok: number
    remaining: number
    elapsedMs: number
    items: RuleCheckItem[]
    stats: SourceStats
  }>('/api/v1/sources/check', { method: 'POST', body: JSON.stringify(params) })
}

export interface DebugTrace {
  name: string
  siteUrl: string
  requestUrl: string
  method: string
  status: number
  bodyBytes: number
  bodyPreview: string
  isJson: boolean
  itemCount: number
  books: { name: string; author?: string; bookUrl?: string; coverUrl?: string }[]
  stage: 'ok' | 'empty' | 'parse_miss' | 'http_error' | 'request_error' | 'parse_error'
  error?: string
  elapsedMs: number
  keyword: string
}

/** 单源调试：看请求、原文预览、解析结果 */
export function sourceDebug(id: number, q: string) {
  return request<DebugTrace>(`/api/v1/sources/${id}/debug?q=${encodeURIComponent(q)}`)
}

export interface SourceHit {
  sourceId: number
  sourceName: string
  latestChapter?: string
  bookUrl?: string
}

export interface TocChapter {
  idx: number
  title: string
  volume?: string
}

export interface TocResponse {
  bookSourceId: number
  bookId: number
  title: string
  author?: string
  cover?: string
  intro?: string
  latestChapter?: string
  chapters: TocChapter[]
  cached: boolean
  /** 目录不是刚抓的，而是「原地址失效后用历史记录兜底」 */
  stale?: boolean
  elapsedMs: number
}

export interface ChapterResponse {
  bookSourceId: number
  idx: number
  /** 请求的章节抓不到、服务端自动后跳时，这里是原始请求的序号 */
  requestedIdx?: number
  title: string
  content: string
  prev: number
  next: number
  total: number
  cached: boolean
  elapsedMs: number
  /** 被跳过的章节，以及各自失败的原因 */
  skipped?: { idx: number; title: string; reason: string }[]
  /** 服务端拼好的提示文案，直接展示 */
  notice?: string
}

/** 取目录（服务器会按需缓存到本地库，第二回就是秒开）。url 与 bsid 给一个即可 */
export function fetchToc(sourceId: number, opts: { url?: string; bsid?: number; refresh?: boolean; title?: string }) {
  const q = new URLSearchParams()
  if (opts.url) q.set('url', opts.url)
  if (opts.bsid) q.set('bsid', String(opts.bsid))
  if (opts.refresh) q.set('refresh', '1')
  // 书名兜底：源站详情页规则失配时后端会存下「未命名」，这里把搜索结果里的书名带过去
  if (opts.title) q.set('title', opts.title)
  return request<TocResponse>(`/api/v1/sources/${sourceId}/toc?${q.toString()}`)
}

export function fetchChapter(sourceId: number, bookSourceId: number, idx: number, refresh = false) {
  const q = new URLSearchParams({ bsid: String(bookSourceId) })
  if (refresh) q.set('refresh', '1')
  return request<ChapterResponse>(`/api/v1/sources/${sourceId}/chapters/${idx}?${q.toString()}`)
}

export function addToShelf(bookSourceId: number) {
  return request<{ bookId: number; title: string }>('/api/v1/shelf', {
    method: 'POST',
    body: JSON.stringify({ bookSourceId })
  })
}

export interface ShelfItem {
  bookSourceId: number
  bookId: number
  sourceId: number
  bookUrl?: string
  title: string
  author?: string
  cover?: string
  intro?: string
  latestChapter?: string
  chapterCount: number
  chapterIdx: number
  scrollPct: number
  sourceName: string
  addedAt: string
  lastReadAt?: string
}

export function fetchShelf() {
  return request<{ items: ShelfItem[]; total: number }>('/api/v1/shelf')
}

export function removeFromShelf(bookId: number) {
  return request<void>(`/api/v1/shelf/${bookId}`, { method: 'DELETE' })
}

export function getProgress(bookId: number) {
  return request<{ bookSourceId: number; chapterIdx: number; scrollPct: number }>(
    `/api/v1/progress/${bookId}`
  )
}

export function saveProgress(bookId: number, body: { bookSourceId: number; chapterIdx: number; scrollPct: number }) {
  return request<{ ok: boolean }>(`/api/v1/progress/${bookId}`, {
    method: 'PUT',
    body: JSON.stringify(body)
  })
}

/** 导出任务：进度、缺章、缝合来源都在这一份里 */
export interface ExportJob {
  jobId: number
  status: 'queued' | 'running' | 'done' | 'failed'
  progress: number
  format: 'txt' | 'epub'
  title?: string
  chapters?: number
  written?: number
  failed?: number
  stitched?: number
  remaining?: number
  mixSources?: string[]
  failedTitles?: string[]
  fileName?: string
  fileSize?: number
  serverPath?: string
  error?: string
  elapsedMs?: number
  downloadUrl?: string
}

/** 任务中心一行 */
export interface JobRow {
  jobId: number
  type: string
  status: 'queued' | 'running' | 'done' | 'failed'
  progress: number
  format: 'txt' | 'epub' | ''
  bookSourceId: number
  title: string
  chapters: number
  written: number
  failed: number
  stitched: number
  remaining: number
  failedTitles?: string[]
  files?: number
  names?: string[]
  toDir?: string
  driveType?: string
  shareTitle?: string
  quick?: boolean
  fileName?: string
  fileSize?: number
  /** 文件在服务器上的位置（如 data/exports/诡秘之主.epub）——「下载」只是浏览器拉一份副本 */
  serverPath?: string
  downloadUrl?: string
  error?: string
  createdAt: number
  finishedAt?: number
  elapsedMs?: number
}

/** 发起导出（TXT / EPUB），立刻返回任务号，抓章在服务端后台跑 */
export function createExport(bookSourceId: number, format: 'txt' | 'epub') {
  return request<ExportJob>('/api/v1/exports', {
    method: 'POST',
    body: JSON.stringify({ bookSourceId, format })
  })
}

export function fetchExport(jobId: number) {
  return request<ExportJob>(`/api/v1/exports/${jobId}`)
}

/** 搜索卡片直接下单：只给来源 + 书籍地址，目录由服务端自己抓 */
export function createExportFromSource(body: {
  sourceId: number
  bookUrl: string
  title?: string
  author?: string
  format: 'txt' | 'epub'
}) {
  return request<ExportJob>('/api/v1/exports/from-source', {
    method: 'POST',
    body: JSON.stringify(body)
  })
}

/** 下载要走鉴权头，所以先用 fetch 拿 blob 再手动触发保存 */
export async function downloadExport(jobId: number, fileName: string) {
  const res = await authedFetch(`/api/v1/exports/${jobId}/file`)
  if (!res.ok) throw new Error('下载失败，文件可能已被清理')
  const blob = await res.blob()
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = fileName
  document.body.appendChild(a)
  a.click()
  a.remove()
  setTimeout(() => URL.revokeObjectURL(url), 4000)
}

/** 任务中心：列出当前账号的导出任务（管理员的还能看到别人的） */
export function fetchJobs(limit = 20) {
  return request<{ items: JobRow[]; total: number }>(`/api/v1/jobs?limit=${limit}`)
}

export function deleteJob(jobId: number) {
  return request<{ ok: boolean }>(`/api/v1/jobs/${jobId}`, { method: 'DELETE' })
}

/** 按原任务 payload 重建一条同类任务（导出/转存可重试），返回新任务号 */
export function retryJob(jobId: number) {
  return request<{ jobId: number; status: string }>(`/api/v1/jobs/${jobId}/retry`, { method: 'POST' })
}

/** 把导出产物推到自己的网盘（不经过浏览器下载再上传）；dir 留空 = 网盘主目录 */
export function uploadExport(exportJobId: number, driveId: number, dir = '') {
  return request<{ jobId: number; status: string; fileName: string; fileSize: number; dir: string }>(
    `/api/v1/exports/${exportJobId}/upload`,
    { method: 'POST', body: JSON.stringify({ driveId, dir }) }
  )
}

export interface UploadJob {
  jobId: number
  status: 'queued' | 'running' | 'done' | 'failed'
  progress: number
  errorCode?: string
  error?: string
  result?: {
    files?: number
    names?: string[]
    toDir?: string
    driveType?: string
    fileSize?: number
    title?: string
    quick?: boolean
    fid?: string
  }
}

export function fetchUpload(jobId: number) {
  return request<UploadJob>(`/api/v1/uploads/${jobId}`)
}

/** 网盘账号（cookie 永不返回，只有体检结果） */
export interface DriveAccount {
  id: number
  type: string
  nickname: string
  quotaUsed: number
  quotaTotal: number
  status: 'ok' | 'expired' | 'unknown'
  createdAt?: number
  checkedAt?: number
}

export function listDrives() {
  return request<{ items: DriveAccount[]; mock: boolean }>('/api/v1/drives')
}

export function bindDrive(type: string, cookie: string) {
  return request<{ id: number; nickname: string; quotaUsed: number; quotaTotal: number; member: string }>(
    '/api/v1/drives',
    { method: 'POST', body: JSON.stringify({ type, cookie }) }
  )
}

export function checkDrive(id: number) {
  return request<DriveAccount>(`/api/v1/drives/${id}/check`, { method: 'POST' })
}

export function deleteDrive(id: number) {
  return request<{ ok: boolean }>(`/api/v1/drives/${id}`, { method: 'DELETE' })
}

export interface DriveDir {
  name: string
  fid: string
}

/** 列网盘目录：path 为空就是根目录；exists=false 表示这个目录还没建（转存会自动建） */
export function listDriveDirs(id: number, path = '') {
  const qs = new URLSearchParams()
  if (path) qs.set('path', path)
  return request<{ path: string; parent: string; dirs: DriveDir[]; exists: boolean }>(
    `/api/v1/drives/${id}/dirs` + (qs.toString() ? '?' + qs.toString() : '')
  )
}

export interface TransferJob {
  jobId: number
  status: 'queued' | 'running' | 'done' | 'failed'
  progress: number
  errorCode?: string
  error?: string
  result?: { files?: number; names?: string[]; toDir?: string; shareTitle?: string }
}

export interface ShareRow {
  id: number
  title: string
  author: string
  url: string
  passcode: string
  driveType: string
  size: string
  note: string
  createdAt: number
}

export interface ShareImportResult {
  imported: number
  skipped: number
  errors: { line: number; reason: string; raw: string }[]
  total: number
}

/** 导入网盘分享：贴 JSON 或「标题 | 链接 | 码」的行都行 */
export function importShares(text: string, kind = '') {
  return request<ShareImportResult>('/api/v1/shares/import', {
    method: 'POST',
    body: JSON.stringify({ text, kind })
  })
}

export function listShares(q = '', limit = 50, offset = 0) {
  const qs = new URLSearchParams()
  if (q) qs.set('q', q)
  qs.set('limit', String(limit))
  if (offset > 0) qs.set('offset', String(offset))
  return request<{ items: ShareRow[]; total: number; offset: number }>('/api/v1/shares?' + qs.toString())
}

/** 只改传进来的字段，其余保持原值（后端按现值兜底） */
export function updateShare(id: number, patch: { title?: string; author?: string; passcode?: string; note?: string }) {
  return request<{ ok: boolean; id: number }>(`/api/v1/shares/${id}`, {
    method: 'PATCH',
    body: JSON.stringify(patch)
  })
}

export function deleteShare(id: number) {
  return request<{ ok: boolean }>(`/api/v1/shares/${id}`, { method: 'DELETE' })
}

export interface ShareItem {
  fid: string
  name: string
  dir: boolean
  size: number
}

/** 先把分享解开看内容，避免整包转一堆无关文件 */
export function previewTransfer(body: { driveId: number; shareUrl: string; passcode: string }) {
  return request<{ title: string; total: number; items: ShareItem[] }>('/api/v1/transfers/preview', {
    method: 'POST',
    body: JSON.stringify(body)
  })
}

export function createTransfer(body: {
  driveId: number
  shareUrl: string
  passcode: string
  toDir: string
  fids?: string[]
}) {
  return request<{ jobId: number; status: string }>('/api/v1/transfers', {
    method: 'POST',
    body: JSON.stringify(body)
  })
}

export function fetchTransfer(jobId: number) {
  return request<TransferJob>(`/api/v1/transfers/${jobId}`)
}

/** 源站封面基本都有防盗链，走服务端代理取图 */
export function imgUrl(url?: string) {
  if (!url) return ''
  if (url.startsWith('data:') || url.startsWith('/api/')) return url
  // <img> 带不了 Authorization 头。这里用「看图凭证」而不是 access token：
  // 后者能调所有接口，拼进 URL 一旦进了日志/截图就等于交账号；
  // 而且 access token 每 15 分钟换一次，图片 URL 跟着变，缓存永远命不中。
  const k = getImgKey()
  return `/api/v1/img?u=${encodeURIComponent(url)}${k ? `&k=${encodeURIComponent(k)}` : ''}`
}

export function sourceToggle(id: number, enabled: boolean) {
  return request<{ id: number; enabled: boolean }>(`/api/v1/sources/${id}`, {
    method: 'PATCH',
    body: JSON.stringify({ enabled })
  })
}

export function sourceDelete(id: number) {
  return request<void>(`/api/v1/sources/${id}`, { method: 'DELETE' })
}

/** ---------- Telegram 频道抓取 ---------- */

export interface TGChannel {
  id: number
  channel: string
  note: string
  /** 频道主发什么：book 书籍 / video 影视 / music 音乐 / mixed 综合（按标题自动判断） */
  kind: 'book' | 'video' | 'music' | 'mixed'
  enabled: boolean
  lastPostId: number
  lastSyncAt?: number
  lastStatus: string
  lastFound: number
}

export interface TGSyncReport {
  channel: string
  title: string
  pages: number
  posts: number
  found: number
  imported: number
  maxPostId: number
  errors?: string[]
}

export function listTGChannels() {
  return request<{ items: TGChannel[]; base: string; proxyConfigured: boolean }>('/api/v1/tg/channels')
}

/** 网络自检：拿当前代理去打一次 t.me，回答「到底通不通」 */
export interface TGDiagnose {
  ok: boolean
  base: string
  proxy: string
  viaProxy: boolean
  status?: number
  latencyMs?: number
  error?: string
  hint?: string
}

export function diagnoseTG() {
  return request<TGDiagnose>('/api/v1/tg/diagnose')
}

export function addTGChannel(body: { channel: string; note?: string; kind?: string }) {
  return request<TGChannel>('/api/v1/tg/channels', { method: 'POST', body: JSON.stringify(body) })
}

/** 编辑已登记的频道：频道名 / 备注 / 分类。改分类会把该频道抓过的老分享一起改类型 */
export function updateTGChannel(
  id: number,
  body: { channel?: string; note?: string; kind?: string }
) {
  return request<TGChannel & { retyped?: number }>(`/api/v1/tg/channels/${id}`, {
    method: 'PATCH',
    body: JSON.stringify(body)
  })
}

export function deleteTGChannel(id: number) {
  return request<void>(`/api/v1/tg/channels/${id}`, { method: 'DELETE' })
}

/** 同步一个频道。最多翻 5 页，超时由服务端 60s 兜底；full=true 忽略游标从头抓 */
export function syncTGChannel(id: number, pages = 2, full = false) {
  const q = `pages=${pages}${full ? '&full=1' : ''}`
  return request<TGSyncReport>(`/api/v1/tg/channels/${id}/sync?${q}`, { method: 'POST' })
}

export function syncAllTGChannels(pages = 1) {
  return request<{ items: TGSyncReport[]; imported: number }>(`/api/v1/tg/sync?pages=${pages}`, {
    method: 'POST'
  })
}
/** ---------- 二期：影 / 音 ---------- */

export type MediaKind = 'movie' | 'tv' | 'variety' | 'anime' | 'music'

export interface MediaEpisode {
  idx: number
  title: string
  duration?: number
}

export interface MediaEdition {
  id: string
  provider: string
  carrier: 'live' | 'netdisk' | 'download'
  quality: string
  note?: string
  size?: number
  episodes?: MediaEpisode[]
  shareUrl?: string
  shareCode?: string
  driveType?: string
}

export interface MediaItem {
  id: string
  kind: MediaKind
  title: string
  sub?: string
  year?: number
  rating?: number
  poster?: string
  overview?: string
  editions: MediaEdition[]
  counts?: { live: number; netdisk: number; download: number }
}

export interface MediaSourceStatus {
  name: string
  /** cms / jellyfin / emby / subsonic / music / pansou / shares */
  type?: string
  /** 源站域名：同一站的多条线路在前端归并成一行 */
  base?: string
  enabled?: boolean
  ok: boolean
  count: number
  error?: string
  /** 这次没打过去，处于冷却期 */
  cooling?: boolean
  /** 连续失败次数 */
  fails?: number
}

export interface MediaSearchResult {
  query: string
  elapsedMs: number
  items: MediaItem[]
  sources: MediaSourceStatus[]
}

export function mediaSearch(q: string) {
  return request<MediaSearchResult>(`/api/v1/media/search?q=${encodeURIComponent(q)}`)
}

/** silent：详情页会自己重搜兜底，别在恢复成功时先弹一条红字 */
export function mediaDetail(id: string, silent = false) {
  return request<MediaItem>(`/api/v1/media/${encodeURIComponent(id)}`, {}, false, silent)
}

export interface PlayInfo {
  mode: 'hls' | 'file' | 'audio'
  url: string
  title: string
  poster?: string
  quality?: string
  provider?: string
  episodes: number
  index: number
}

export function playInfo(item: string, e: number, ep: number) {
  return request<PlayInfo>(
    `/api/v1/play/info?item=${encodeURIComponent(item)}&e=${e}&ep=${ep}`
  )
}

export interface PlayLyric {
  lrc: string
  tlyric?: string
}

/** 音乐歌词（LRC 原文），前端自己解析时间轴 */
export function playLyric(item: string, e: number, ep: number) {
  return request<PlayLyric>(
    `/api/v1/play/lyric?item=${encodeURIComponent(item)}&e=${e}&ep=${ep}`
  )
}

export interface MediaLineSpeed {
  edition: number
  provider: string
  quality: string
  carrier: string
  ok: boolean
  latencyMs: number
  error?: string
}

/** 线路测速：ep 传 0 就用每条线路自己的第一集 */
export function mediaSpeedTest(item: string, ep = 0) {
  return request<{ lines: MediaLineSpeed[]; fastest: number }>(
    `/api/v1/media/speed?item=${encodeURIComponent(item)}&ep=${ep}`
  )
}

export interface MediaSourceConfig {
  name: string
  /** jellyfin/emby 需要 token，subsonic 需要 user+password，shares 不需要 base */
  type: 'cms' | 'jellyfin' | 'emby' | 'subsonic' | 'music' | 'shares' | 'pansou'
  base: string
  referer?: string
  level?: string
  token?: string
  user?: string
  password?: string
  /** 音乐源的登录态（网易云），只在本机配置文件里 */
  cookie?: string
  enabled: boolean
}

/** 冷却中的源：搜索会跳过它们，来源页要显示「还有多久」 */
export interface MediaSourceCooldown {
  name: string
  type: string
  cooling: boolean
  until?: string
  remainSeconds?: number
  fails: number
  lastError?: string
}

export function listMediaSources() {
  return request<{ sources: MediaSourceConfig[]; path: string; health?: MediaSourceCooldown[] }>(
    '/api/v1/media/sources'
  )
}

/** 手动解除一条源的冷却（来源页「立即重试」）。 */
export function resetMediaCooldown(name: string, type: string) {
  return request<{ ok: boolean }>('/api/v1/media/sources/cooldown', {
    method: 'POST',
    body: JSON.stringify({ name, type })
  })
}

/** 批量启停源：搜索页源状态弹窗里点「停用」直接生效。 */
export function toggleMediaSources(names: string[], enabled: boolean) {
  return request<{ ok: boolean; changed: number }>('/api/v1/media/sources/toggle', {
    method: 'POST',
    body: JSON.stringify({ names, enabled })
  })
}

/** 推荐源清单的一条 / 一组。清单来自本机 data/recommend_sources.json，仓库不带任何地址。 */
export interface RecommendSourceItem {
  name: string
  base: string
  /** 空 = 影视采集站；"music" = 音乐接口 */
  type?: 'cms' | 'music'
  note?: string
}

export interface RecommendSourceGroup {
  name: string
  items: RecommendSourceItem[]
}

export interface RecommendCatalog {
  groups: RecommendSourceGroup[]
  path: string
  hint?: string
}

export function mediaSourcesRecommend() {
  return request<RecommendCatalog>('/api/v1/media/sources/recommend')
}

/** 音乐源登录态：网易云扫码。image 是 data URL，直接喂给 <img>。 */
export interface MediaQRLogin {
  key: string
  url: string
  image: string
  expire: number
}

export interface MediaQRState {
  state: 'waiting' | 'scanned' | 'confirmed' | 'expired' | 'failed'
  msg: string
  cookie?: string
}

export function mediaSourceQRNew() {
  return request<MediaQRLogin>('/api/v1/media/sources/qr')
}

export function mediaSourceQRCheck(key: string) {
  return request<MediaQRState>(`/api/v1/media/sources/qr/check?key=${encodeURIComponent(key)}`)
}

/** 保存 / 清除某个音乐源的 Cookie（传空字符串即退出登录） */
export function saveMediaSourceCookie(body: { name?: string; base?: string; cookie: string }) {
  return request<{ ok: boolean; name: string; hasCookie: boolean }>(
    '/api/v1/media/sources/cookie',
    { method: 'PUT', body: JSON.stringify(body) }
  )
}

export function saveMediaSources(sources: MediaSourceConfig[]) {
  return request<{ ok: boolean; count: number }>('/api/v1/media/sources', {
    method: 'PUT',
    body: JSON.stringify({ sources })
  })
}

/** 单条源的体检结果：列表里挂绿点 / 红点用 */
export interface MediaSourceHealth {
  name: string
  type: string
  enabled: boolean
  ok: boolean
  count: number
  error?: string
  elapsedMs: number
}

/** 体检会真的去源站搜一次，慢的话七八秒，前端要显示「检测中」。
 *  传 name 只测这一条（来源页行内的小按钮），不传就是全量。 */
export function mediaSourcesHealth(name?: string) {
  const qs = name ? `?name=${encodeURIComponent(name)}` : ''
  return request<{ sources: MediaSourceHealth[] }>(`/api/v1/media/sources/health${qs}`)
}

/** 识别结果：粘一个地址，返回它是哪种源。ok=false 时 detail 说明卡在哪。 */
export interface MediaSourceDetect {
  ok: boolean
  type?: string
  base?: string
  name?: string
  user?: string
  password?: string
  detail: string
  /** 粘的是 TVBox / 影视仓 配置：里面有几个可用站点 */
  tvboxSites?: number
  tvboxWarehouses?: number
  /** 识别时一并读出来的站点清单，省得前面再请求一次 */
  sites?: TVBoxSite[]
}

/** TVBox 配置里挑出来的一条站点 */
export interface TVBoxSite {
  name: string
  base: string
  from?: string
}

export interface TVBoxImport {
  sites: TVBoxSite[]
  configs: number
  skipped: number
  warehouses: number
  notes?: string[]
}

/**
 * 只在用户点「识别」时调用：它会真的去访问那个地址。
 * kind 传当前 tab（tv / music），后端据此决定先试哪种协议、失败时怎么说。
 */
export function detectMediaSource(url: string, kind?: 'tv' | 'music') {
  return request<MediaSourceDetect>('/api/v1/media/sources/detect', {
    method: 'POST',
    body: JSON.stringify({ url, kind: kind ?? '' })
  })
}

/**
 * 读一份 TVBox / 影视仓 配置（网址或直接贴的 JSON），返回里面能用的站点。
 * 只读不写：要不要加进配置由前端弹出来让用户确认。
 */
export function importTVBoxSource(src: { url?: string; text?: string }) {
  return request<TVBoxImport>('/api/v1/media/sources/tvbox', {
    method: 'POST',
    body: JSON.stringify({ url: src.url ?? '', text: src.text ?? '' })
  })
}

/** ---------- 源订阅：远程清单定时同步 ---------- */

export interface MediaSubscription {
  id: string
  name: string
  url: string
  kind: string
  intervalDays: number
  enabled: boolean
  paused: boolean
  fails: number
  count: number
  lastRun: number
  lastOK: number
  lastError?: string
}

export function listSubscriptions() {
  return request<{ items: MediaSubscription[]; path: string; intervals: number[] }>(
    '/api/v1/media/subscriptions'
  )
}

export function createSubscription(body: {
  name?: string
  url: string
  kind?: string
  intervalDays?: number
}) {
  return request<{ ok: boolean; item: MediaSubscription; warning?: string }>(
    '/api/v1/media/subscriptions',
    { method: 'POST', body: JSON.stringify(body) }
  )
}

export function patchSubscription(
  id: string,
  body: { name?: string; intervalDays?: number; enabled?: boolean; resume?: boolean }
) {
  return request<{ ok: boolean }>(`/api/v1/media/subscriptions/${encodeURIComponent(id)}`, {
    method: 'PATCH',
    body: JSON.stringify(body)
  })
}

export function deleteSubscription(id: string) {
  return request<{ ok: boolean }>(`/api/v1/media/subscriptions/${encodeURIComponent(id)}`, {
    method: 'DELETE'
  })
}

export function refreshSubscription(id: string) {
  return request<{ ok: boolean; item: MediaSubscription; error?: string }>(
    `/api/v1/media/subscriptions/${encodeURIComponent(id)}/refresh`,
    { method: 'POST' }
  )
}

/** ---------- 直播（IPTV） ---------- */

export interface LiveProgram {
  title: string
  start: number
  stop: number
}

export interface LiveChannel {
  id: string
  name: string
  group: string
  logo: string
  url: string
  epg?: { now?: LiveProgram; next?: LiveProgram; upcoming?: LiveProgram[]; progress?: number }
}

export function liveChannels() {
  return request<{
    items: LiveChannel[]
    enabled: boolean
    epg?: boolean
    hint?: string
    error?: string
  }>('/api/v1/live/channels')
}

/** 把频道地址换成带签名的本服务地址，浏览器才能直接播 */
export function livePlay(channelUrl: string) {
  return request<{ url: string; mode: 'hls' | 'file' | 'audio' }>(
    `/api/v1/live/play?c=${encodeURIComponent(b64url(channelUrl))}`
  )
}

export function liveConfig() {
  return request<{ enabled: boolean; playlist: string; epg: string; path: string }>(
    '/api/v1/live/config'
  )
}

export function saveLiveConfig(body: { enabled: boolean; playlist: string; epg: string }) {
  return request<{ ok: boolean }>('/api/v1/live/config', {
    method: 'PUT',
    body: JSON.stringify(body)
  })
}

export function refreshLive() {
  return request<{ ok: boolean; channels: number }>('/api/v1/live/refresh', { method: 'POST' })
}

/** 内置的公开直播源清单（来自 TVBox 多仓 + iptv-org，点一条才启用） */
export interface LiveSourceItem {
  name: string
  url: string
  epg?: string
  format: 'm3u' | 'txt'
  channels?: number
  from?: string
  note?: string
}

export function liveRecommend() {
  return request<{
    items: LiveSourceItem[]
    current: string
    path?: string
    note?: string
  }>('/api/v1/live/recommend')
}

/** 频道地址里可能有中文和 & ，先按 UTF-8 编成 base64url 再塞进查询串 */
function b64url(s: string) {
  const bytes = new TextEncoder().encode(s)
  let bin = ''
  for (const b of bytes) bin += String.fromCharCode(b)
  return btoa(bin).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '')
}

/** 影音下载任务。文件在服务器上，downloadUrl 是签名地址，6 小时内有效。 */
export interface MediaDownloadJob {
  jobId: number
  status: 'queued' | 'running' | 'done' | 'failed'
  progress: number
  title?: string
  fileName?: string
  fileSize?: number
  serverPath?: string
  downloadUrl?: string
  /** 这次下几集；>1 就是打包任务 */
  total?: number
  pack?: boolean
  /** 打包时没下下来的集（其余都在包里） */
  missing?: string[]
  error?: string
}

/** episodes 传两集以上就是「整季打包」，后台逐个下完再压成一个 zip */
export function createMediaDownload(
  item: string,
  edition: number,
  episode: number,
  episodes?: number[]
) {
  return request<MediaDownloadJob>('/api/v1/media/download', {
    method: 'POST',
    body: JSON.stringify(
      episodes && episodes.length > 1
        ? { item, edition, episode, episodes, pack: true }
        : { item, edition, episode }
    )
  })
}

export function fetchMediaDownload(jobId: number) {
  return request<MediaDownloadJob>(`/api/v1/media/download/${jobId}`)
}
// ---------------------------------------------------------------------------
// 三期：库（书架 / 影库 / 音仓）与歌单
// ---------------------------------------------------------------------------

/** 库里的作品类型。video 类的四种都进影库。 */
export type LibKind = 'book' | 'movie' | 'tv' | 'variety' | 'anime' | 'music'

export interface LibraryItem {
  id: number
  userId: number
  kind: LibKind
  kindLabel: string
  /** 幂等键：book:<id> / media:<作品ID> */
  sourceKey: string
  refId: number
  title: string
  subtitle: string
  year: number
  poster: string
  overview: string
  rating: number
  status: 'want' | 'doing' | 'done'
  /** 0~1 */
  progress: number
  totalUnits: number
  scrapeState: 'none' | 'pending' | 'ok' | 'failed'
  scrapeSource: string
  sourceChannelId: number
  entries: number
  /** 库里这条对应哪个作品（media:<ID> 拆出来的，书籍为空） */
  mediaId?: string
  /** 上次看到第几集 / 第几秒，写在服务端，换设备也能接着看 */
  lastEdition?: number
  lastEpisode?: number
  lastSeconds?: number
  lastWatchedAt?: number
  /** 转存用的网盘分享（老书为空，影视从频道来的时候才有） */
  shareUrl?: string
  shareCode?: string
  driveType?: string
  createdAt: string
  updatedAt: string
}

export interface LibraryEntry {
  idx: number
  title: string
  provider: string
  quality: string
  duration?: number
  available: boolean
}

export interface LibraryPlay {
  mode: 'hls' | 'file' | 'audio'
  url: string
  title: string
  poster?: string
  quality?: string
  provider?: string
  episodes: number
  index: number
  itemId: number
}

export interface LibraryCounts {
  book?: number
  movie?: number
  tv?: number
  variety?: number
  anime?: number
  music?: number
}

export function libraryList(params: {
  kind?: string
  status?: string
  q?: string
  sort?: 'recent' | 'title' | 'rating' | 'year'
  limit?: number
  offset?: number
} = {}) {
  const qs = new URLSearchParams()
  if (params.kind) qs.set('kind', params.kind)
  if (params.status) qs.set('status', params.status)
  if (params.q) qs.set('q', params.q)
  if (params.sort) qs.set('sort', params.sort)
  if (params.limit) qs.set('limit', String(params.limit))
  if (params.offset) qs.set('offset', String(params.offset))
  const s = qs.toString()
  return request<{ items: LibraryItem[]; counts: LibraryCounts }>(
    `/api/v1/library${s ? `?${s}` : ''}`
  )
}

export function libraryIngest(mediaId: string, channelId = 0) {
  return request<{ item: LibraryItem; created: boolean; entries: number }>('/api/v1/library', {
    method: 'POST',
    body: JSON.stringify({ mediaId, channelId })
  })
}

export function libraryDetail(id: number) {
  return request<{ item: LibraryItem; entries: LibraryEntry[] }>(`/api/v1/library/${id}`)
}

export function libraryPatch(
  id: number,
  patch: Partial<{
    title: string
    subtitle: string
    poster: string
    overview: string
    status: string
    progress: number
    year: number
    rating: number
    scrapeState: string
    scrapeSource: string
  }>
) {
  return request<{ item: LibraryItem }>(`/api/v1/library/${id}`, {
    method: 'PATCH',
    body: JSON.stringify(patch)
  })
}

export function libraryDelete(id: number) {
  return request<{ ok: boolean }>(`/api/v1/library/${id}`, { method: 'DELETE' })
}

/** 取某一集的播放地址；地址里带签名，2 小时有效 */
export function libraryPlay(id: number, idx: number) {
  return request<LibraryPlay>(`/api/v1/library/${id}/play?idx=${idx}`)
}

/** 库内音乐条目的歌词（LRC 原文） */
export function libraryLyric(id: number, idx: number) {
  return request<PlayLyric>(`/api/v1/library/${id}/lyric?idx=${idx}`)
}

/** 库内下载：单集给一个 idx，整季给数组（后台打包成 zip） */
export function libraryDownload(id: number, episodes: number[]) {
  return request<MediaDownloadJob>('/api/v1/media/download', {
    method: 'POST',
    body: JSON.stringify({
      libraryId: id,
      episode: episodes[0] ?? 1,
      episodes,
      pack: episodes.length > 1
    })
  })
}

export interface PlaylistRow {
  ID?: number
  id: number
  name: string
  kind: 'local' | 'channel' | 'imported'
  externalRef: string
  tracks: number
}

export function listPlaylists() {
  return request<{ items: PlaylistRow[] }>('/api/v1/playlists')
}

export function createPlaylist(name: string, kind = 'local', externalRef = '') {
  return request<{ id: number }>('/api/v1/playlists', {
    method: 'POST',
    body: JSON.stringify({ name, kind, externalRef })
  })
}

export function deletePlaylist(id: number) {
  return request<{ ok: boolean }>(`/api/v1/playlists/${id}`, { method: 'DELETE' })
}

export function playlistTracks(id: number) {
  return request<{ items: LibraryItem[] }>(`/api/v1/playlists/${id}/tracks`)
}

/** 改名：撞了同名会回 400，前端照原样提示 */
export function renamePlaylist(id: number, name: string) {
  return request<{ ok: boolean; name: string }>(`/api/v1/playlists/${id}`, {
    method: 'PATCH',
    body: JSON.stringify({ name })
  })
}

/** 拖完把整张单子的顺序提交上来；服务端只认它有的曲目，别处新加的歌不会丢 */
export function reorderPlaylist(id: number, itemIds: number[]) {
  return request<{ ok: boolean }>(`/api/v1/playlists/${id}/order`, {
    method: 'PUT',
    body: JSON.stringify({ itemIds })
  })
}

/** 续播：播放器上报，每 10 秒一次；stored=false 说明这部片不在库里 */
export function saveResume(body: {
  mediaId: string
  edition?: number
  episode?: number
  seconds?: number
  duration?: number
}) {
  return request<{ ok: boolean; stored: boolean }>('/api/v1/library/resume', {
    method: 'POST',
    body: JSON.stringify(body)
  })
}

/** 打开播放页时问一句「上次看到哪儿」 */
export function fetchResume(mediaId: string) {
  return request<{
    libraryId: number
    edition: number
    episode: number
    seconds: number
    watched: boolean
  }>(`/api/v1/library/resume?mediaId=${encodeURIComponent(mediaId)}`)
}

/** 发现页条目：字段和 TMDB 候选一致，点进去就是拿标题去搜 */
export interface DiscoverItem {
  id: number
  mediaType: 'movie' | 'tv'
  title: string
  year: number
  overview: string
  poster: string
  backdrop: string
  rating: number
}

/** ready=false 表示源这会儿没返回（豆瓣限流 / TMDB 没配 key），items 为空、hint 里有说明 */
export function discover(kind: 'all' | 'movie' | 'tv' = 'all', page = 1) {
  return request<{
    items: DiscoverItem[]
    ready: boolean
    source?: 'douban' | 'tmdb' | 'off'
    hint?: string
    cached?: boolean
  }>(`/api/v1/discover?kind=${kind}&page=${page}`)
}

/** 片头 / 片尾跳过：0 表示不跳，单位秒 */
export interface SkipMarks {
  intro: number
  outro: number
}

export function fetchSkip(mediaId: string) {
  return request<SkipMarks>(`/api/v1/library/skip?mediaId=${encodeURIComponent(mediaId)}`)
}

/** stored=false 表示这部片子还没入库，设置不会被记住 */
export function saveSkip(mediaId: string, intro: number, outro: number) {
  return request<{ ok: boolean; stored: boolean }>('/api/v1/library/skip', {
    method: 'POST',
    body: JSON.stringify({ mediaId, intro, outro })
  })
}

/** 导入外部歌单：只解析清单，不碰任何平台登录态 */
export interface PlaylistImportResult {
  playlistId: number
  name: string
  source: string
  imported: number
  reused: number
  merged?: boolean
  skipped: number
  errors?: { line: number; reason: string; raw?: string }[]
}

export function importPlaylist(body: { name?: string; text?: string; items?: unknown[] }) {
  return request<PlaylistImportResult>('/api/v1/playlists/import', {
    method: 'POST',
    body: JSON.stringify(body)
  })
}

/* ---------- 刮削（TMDB） ---------- */

export interface ScrapeConfig {
  enabled: boolean
  hasKey: boolean
  /** key 的末四位，只用来让用户确认「填的是不是那串」 */
  keyTail?: string
  lang: string
  base: string
  /** 发现页的数据源：douban（默认，不用 key）/ tmdb / off */
  discoverSource?: 'douban' | 'tmdb' | 'off'
  path: string
  ready: boolean
}

export interface ScrapeCandidate {
  id: number
  mediaType: 'movie' | 'tv'
  title: string
  originalTitle?: string
  year: number
  overview: string
  poster: string
  backdrop?: string
  rating: number
  popularity?: number
}

export function scrapeConfig() {
  return request<ScrapeConfig>('/api/v1/scrape/config')
}

export function saveScrapeConfig(body: {
  enabled: boolean
  key?: string
  lang?: string
  base?: string
  discoverSource?: 'douban' | 'tmdb' | 'off'
  clearKey?: boolean
}) {
  return request<{ ok: boolean; ready: boolean; keyTail?: string }>('/api/v1/scrape/config', {
    method: 'PUT',
    body: JSON.stringify(body)
  })
}

/** 手动匹配：拿候选列表（q 留空用条目自己的标题） */
export function scrapeCandidates(id: number, q = '', year = 0) {
  const qs = new URLSearchParams()
  if (q) qs.set('q', q)
  if (year) qs.set('year', String(year))
  const s = qs.toString()
  return request<{ query: string; items: ScrapeCandidate[]; auto: boolean; total: number }>(
    `/api/v1/library/${id}/scrape/candidates${s ? '?' + s : ''}`
  )
}

/** 自动匹配：不传 tmdbId 让服务端自己判断；传了就是「用我挑的这条」 */
export function scrapeApply(
  id: number,
  body: { tmdbId?: number; mediaType?: string; query?: string; year?: number; force?: boolean } = {}
) {
  return request<{
    applied: boolean
    reason?: string
    candidates?: ScrapeCandidate[]
    item?: LibraryItem
  }>(`/api/v1/library/${id}/scrape`, { method: 'POST', body: JSON.stringify(body) })
}

export function scrapeBatch(body: { limit?: number; redo?: boolean } = {}) {
  return request<{
    total: number
    done: number
    pending: number
    results: { title: string; ok: boolean; note?: string }[]
  }>('/api/v1/library/scrape/batch', { method: 'POST', body: JSON.stringify(body) })
}

export function addPlaylistTrack(id: number, itemId: number) {
  return request<{ ok: boolean }>(`/api/v1/playlists/${id}/tracks`, {
    method: 'POST',
    body: JSON.stringify({ itemId })
  })
}

export function removePlaylistTrack(id: number, itemId: number) {
  return request<{ ok: boolean }>(`/api/v1/playlists/${id}/tracks/${itemId}`, {
    method: 'DELETE'
  })
}

/* ---------- 配置导出（设置页） ---------- */

export interface ConfigExportItem {
  key: string
  label: string
  count: number
  unit: string
  fileName: string
  note?: string
}

export function configExportSummary() {
  return request<{ items: ConfigExportItem[]; path: string }>('/api/v1/config/export')
}

/**
 * 下载一份配置。不能用 <a href> 直接点：接口要 Authorization 头，
 * 而浏览器直接跳转会把它丢掉，所以先 fetch 成 blob 再触发下载。
 */
export async function downloadConfigExport(key: string, fileName: string) {
  const headers: Record<string, string> = {}
  const token = getToken()
  if (token) headers.Authorization = `Bearer ${token}`
  const res = await authedFetch(`/api/v1/config/export/${key}`, { headers })
  if (!res.ok) throw new ApiError(`导出失败（${res.status}）`, res.status)
  const blob = await res.blob()
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = fileName
  document.body.appendChild(a)
  a.click()
  a.remove()
  setTimeout(() => URL.revokeObjectURL(url), 4000)
}
