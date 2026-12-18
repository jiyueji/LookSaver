<script setup lang="ts">
import { computed, ref, onMounted, onUnmounted, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import AppButton from '../components/AppButton.vue'
import AppDialog from '../components/AppDialog.vue'
import SearchingBlock from '../components/SearchingBlock.vue'
import DownloadDialog from '../components/DownloadDialog.vue'
import TransferDialog from '../components/TransferDialog.vue'
import { toastError, toastSuccess } from '../lib/toast'
import { saveAlts } from '../lib/bookAlts'
import { cacheBooks } from '../lib/bookStore'
import { migrateLegacy, userKey } from '../lib/userKey'
import { canTransfer, driveLabel, platformOf, shareCopyText, TRANSFERABLE } from '../utils/shareLink'
import {
  imgUrl,
  searchStream,
  createExportFromSource,
  downloadExport,
  fetchExport,
  fetchShelf,
  addToShelf,
  fetchToc,
  toggleMediaSources,
  type SearchBook,
  type SearchEvent,
  type TGChannelHit,
  type MediaItem,
  type MediaSourceStatus,
  type MediaSearchResult,
  ApiError
} from '../api/client'

const route = useRoute()
const router = useRouter()

const q = ref('')
/** 最近一次真正提交的关键词：从详情页返回时用它判断「要不要重搜」 */
const lastQueried = ref('')
const status = ref<'idle' | 'loading' | 'done' | 'error'>('idle')
const error = ref('')
const notice = ref('')

/* 书籍那一腿 */
const books = ref<SearchBook[]>([])
const answered = ref(0)
/** 还在查的源数量：后端 3 秒时推一次，用来解释「为什么还在转」 */
const slowLeft = ref(0)
const failed = ref(0)
/** 本轮实际跑了几条书源 */
const totalSources = ref(0)
/** 库里一共多少条可用书源：用来告诉用户「24 / 2265」，而不是让人以为全网都没有 */
const poolSources = ref(0)
/** 深度搜索：多跑两三倍的源，慢一些但更容易挖到冷门书 */
const deepMode = ref(false)
/** 从发现页带过来的年份，用来给同名作品排序（不硬过滤，很多源没有年份字段） */
const yearHint = ref(0)
/** 结果分批渲染：几百条一次性铺出来会明显掉帧 */
const renderLimit = ref(60)

/* 影音那一腿：跟书源同一条流（事件 media），不再单独打一个接口 */
const mediaItems = ref<MediaItem[]>([])
const mediaSources = ref<MediaSourceStatus[]>([])
const mediaElapsed = ref(0)
const mediaErr = ref('')
const mediaReady = ref(false)
/** 15 秒预算用完还没等到影音源：这不是「0 条」，要分开说 */
const mediaTimedOut = ref(false)
/** 盘搜没赶上这一轮：前端单独提示一句，并提供重试 */
const panTimedOut = ref(false)
/** 窄屏下把筛选收进一个按钮，别让七个胶囊把工具栏撑成两行 */
const filtersOpen = ref(false)

/* ---------------- 筛选 ---------------- */

type KindKey = 'all' | 'video' | 'book' | 'music'
type AvailKey = 'live' | 'netdisk' | 'download'

// 网盘不再单独占一格：只挂链接的分享也要落进影视 / 书籍 / 音乐，
// 否则「全部」里多一个来源类型，用户还得先想「我要找的东西算不算网盘」。
const kinds = [
  { key: 'all', label: '全部' },
  { key: 'video', label: '影视' },
  { key: 'book', label: '书籍' },
  { key: 'music', label: '音乐' }
] as const

// 筛选组里的「全部」= 三种载体都不限，也就是不筛。
// 空态要一个能点的「全部」按钮，而不是「都不选」这种隐性状态——
// 用户点掉唯一选中的那颗胶囊后，看不出自己现在到底筛没筛。
const avails = [
  { key: 'all', label: '不限' },
  { key: 'live', label: '在线看・听' },
  { key: 'netdisk', label: '可转存' },
  { key: 'download', label: '可下载' }
] as const

const kind = ref<KindKey>('all')
const avail = ref<'all' | AvailKey>('all')

/**
 * 严格模式：只留书名里真有这个词的结果。
 * 小站喜欢把关键词塞进简介凑数，搜「三体」能翻出一堆《重生之我在三体当炮灰》，
 * 这个开关就是用来把那批挡掉的。默认关——宁可多给，再让用户自己收紧。
 */
const STRICT_KEY = 'looksaver.strictTitle'
// 默认就只留标题命中的结果：以前默认关着，搜「三体」先看到一屏「重生之我在三体当炮灰」，
// 用户得先被污染一次才知道有这个开关。想放宽的人点一下就行，选择会记住。
const strict = ref(localStorage.getItem(STRICT_KEY) !== '0')
function toggleStrict() {
  strict.value = !strict.value
  try {
    localStorage.setItem(STRICT_KEY, strict.value ? '1' : '0')
  } catch {
    /* 隐私模式：这一轮照样生效，只是记不住 */
  }
  // 收紧只影响本地展示，不必再等一轮源；放宽要拿回被服务端挡掉的书，才重搜
  if (!strict.value && status.value !== 'idle' && q.value) run()
}

/** 深度搜索：默认 24 条源，开启后一次跑 72 条，代价是慢一些 */
function toggleDeep() {
  deepMode.value = !deepMode.value
  if (status.value !== 'idle' && q.value) run()
}

/** 悬停/点击看每个源到底怎么回事 */
const srcOpen = ref(false)

/* ---------------- 统一的列表 ---------------- */

/**
 * 一张卡 = 一部作品 / 一本书的全部来源。
 * 同一个名字在频道、盘搜、采集站各来一条时，以前会铺出三四张卡；
 * 现在先在 books / items 里聚起来，卡片上只留一条，链接都收进详情。
 */
type Row = {
  key: string
  type: 'book' | 'media'
  book?: SearchBook
  item?: MediaItem
  books: SearchBook[]
  items: MediaItem[]
  score: number
}

/** 一条网盘链接：盘、链接、提取码、从哪来（频道 / 盘搜 / 采集站）。 */
type LinkRef = {
  driveType: string
  url: string
  passcode?: string
  sources: string[]
  transferable: boolean
}

function titleScore(title: string, keyword: string) {
  const t = (title ?? '').replace(/[《》\s]/g, '')
  const k = keyword.replace(/[《》\s]/g, '')
  if (!k) return 0
  if (t === k) return 100
  if (t.startsWith(k)) return 60
  if (t.includes(k)) return 30
  return 0
}

function bookScore(b: SearchBook, keyword: string) {
  let s = titleScore(b.title, keyword)
  if (b.cover) s += 6
  if (b.author) s += 3
  s += Math.min(b.sources?.length ?? 0, 3)
  return s
}

function mediaScore(m: MediaItem, keyword: string) {
  let s = titleScore(m.title, keyword)
  if (m.poster) s += 6
  if (m.rating) s += 3
  // 从发现页点进来时带了年份：同名片优先，差两年以内都算同一年代的作品
  if (yearHint.value && m.year && Math.abs(m.year - yearHint.value) <= 1) s += 12
  s += Math.min(m.editions?.length ?? 0, 3)
  return s
}

/* ---------------- 同名归并 ---------------- */

/**
 * 标题归一：把《》、季集、年份、画质、全本番外这些后缀都去掉。
 * 频道的标题常写成「电视剧 胜意昭华（2026）4K 全40集」，
 * 采集站写「胜意昭华」，盘搜写「胜意昭华 2026」——不归一就是四张卡。
 */
function normTitle(raw?: string) {
  return (raw || '')
    .replace(/[《》「」【】\[\]（）()]/g, ' ')
    .replace(/\b(4k|8k|1080p|720p|hdr|bluray|web-?dl|remux|hevc)\b/gi, ' ')
    .replace(/(全\s*\d+\s*集|全\s*\d+\s*季|全集|全本|完结|番外|更新至.*?集|第[一二三四五六七八九十\d]+季|season\s*\d+)/gi, ' ')
    .replace(/^\s*(电视剧|电影|短剧|动漫|动画|纪录片|综艺|专辑|歌曲|有声书)\s*/g, ' ')
    .replace(/\b(19|20)\d{2}\b/g, ' ')
    .replace(/[\s\-—_·.,，。:：;；!！?？'"、/|+]+/g, '')
    .toLowerCase()
}

const rowTitle = (r: Row) => (r.type === 'media' ? r.item?.title ?? '' : r.book?.title ?? '')

function bestItem(list: MediaItem[]) {
  return [...list].sort((a, b) => {
    const live = (m: MediaItem) => ((m.editions ?? []).some((e) => e.carrier === 'live') ? 1 : 0)
    const nd = (m: MediaItem) => ((m.editions ?? []).filter((e) => e.carrier === 'netdisk').length ?? 0)
    return live(b) - live(a) || nd(b) - nd(a) || (b.rating || 0) - (a.rating || 0)
  })[0]
}

function bestBook(list: SearchBook[]) {
  return [...list].sort((a, b) => {
    const score = (x: SearchBook) => (readableOf(x) ? 4 : 0) + (x.cover ? 2 : 0) + (x.author ? 1 : 0)
    return score(b) - score(a)
  })[0]
}

/**
 * 主卡选谁：影视 / 音乐有海报和在线线路，优先用它；纯书 / 纯网盘才用书卡。
 * 选完之后另一边的数据仍然留在 books / items 里，链接和来源不会丢。
 */
function pickPrimary(r: Row) {
  const it = bestItem(r.items)
  if (it) {
    // 影音卡有海报、评分、在线线路，能给的按钮比书卡多，优先当主卡
    r.type = 'media'
    r.item = it
    r.book = undefined
    return
  }
  const bk = bestBook(r.books)
  if (bk) {
    r.type = 'book'
    r.book = bk
    r.item = undefined
  }
}

/** 同年同名才算同一部：翻拍片同名不同年，硬并会把 1994 和 2019 混成一张。 */
function canMerge(a: Row, b: Row) {
  const ta = normTitle(rowTitle(a))
  const tb = normTitle(rowTitle(b))
  if (!ta || ta !== tb) return false
  const ya = a.items[0]?.year || 0
  const yb = b.items[0]?.year || 0
  if (ya && yb && Math.abs(ya - yb) > 1) return false

  // 类型不同就不合并：同名小说和它的剧集/电影是两件东西，
  // 并在一起会把「加入书架 / 在线阅读」藏掉，只剩影视按钮。
  if (rowType(a) !== rowType(b)) return false
  if (rowType(a) === 'book' && rowType(b) === 'book') {
    const au = new Set(a.books.map((x) => (x.author || '').trim().toLowerCase()).filter(Boolean))
    const bu = new Set(b.books.map((x) => (x.author || '').trim().toLowerCase()).filter(Boolean))
    if (au.size && bu.size && ![...au].some((x) => bu.has(x))) return false
  }
  return true
}

function absorb(dst: Row, src: Row) {
  for (const b of src.books) {
    if (!dst.books.some((x) => x.key === b.key)) dst.books.push(b)
  }
  for (const m of src.items) {
    if (!dst.items.some((x) => x.id === m.id)) dst.items.push(m)
  }
  dst.score = Math.max(dst.score, src.score)
  pickPrimary(dst)
  // key 保持第一张卡的 id 不变：结果流式到达时卡片会不断并进来，
  // 一旦 key 从 md:xxx 变成 cl:xxx，Vue 会把整张卡销毁重建，封面闪一下、滚动位置也会跳。
}

/** 聚类：标题归一后同类型合并；同名的不同作者 / 不同年份各留一张。 */
function buildClusters(list: Row[]): Row[] {
  const out: Row[] = []
  const index = new Map<string, Row[]>()
  for (const r of list) {
    const n = normTitle(rowTitle(r))
    if (n.length < 2) {
      out.push(r)
      continue
    }
    const bucketKey = n
    const cands = index.get(bucketKey) ?? []
    const hit = cands.find((c) => canMerge(c, r))
    if (hit) {
      absorb(hit, r)
      continue
    }
    index.set(bucketKey, [...cands, r])
    out.push(r)
  }
  return out
}

/* 书的各种「能不能」——按钮可不可点、筛选怎么算，都用这几个判断 */

function readableOf(b: SearchBook) {
  return (b.sources ?? []).find((s) => s.sourceId > 0 && !!s.bookUrl)
}

const canRead = (b: SearchBook) => !!readableOf(b)

const hasShare = (b: SearchBook) => !!b.shareUrl

const canTransferBook = (b: SearchBook) => canTransfer(b.shareUrl || '')

/* 影音的三个载体：播放 / 网盘 / 下载 */

const mediaLive = (m: MediaItem) => (m.editions ?? []).some((e) => e.carrier === 'live')
/** 能否下载：有可播的分集就下得下来（m3u8 也走这条），单独标了 download 的更不用说 */
const mediaDownload = (m: MediaItem) =>
  (m.editions ?? []).some((e) => e.carrier === 'download' || (e.episodes?.length ?? 0) > 0)

/** 影音要转存，必须有带链接的网盘线路，光有「网盘」这个标签没用 */
function mediaOffers(m: MediaItem) {
  return (m.editions ?? [])
    .filter((e) => e.carrier === 'netdisk' && e.shareUrl)
    .map((e) => ({
      driveType: e.driveType || platformOf(e.shareUrl || '') || 'other',
      url: e.shareUrl || '',
      passcode: e.shareCode
    }))
}
const mediaTransferable = (m: MediaItem) => mediaOffers(m).some((o) => canTransfer(o.url))

const isMusicKind = (m: MediaItem) => m.kind === 'music'

/** 影音的类型标签：动漫和剧集都算「影视」，但卡片上说得更具体一点 */
function kindLabel(m: MediaItem) {
  switch (m.kind) {
    case 'movie':
      return '电影'
    case 'tv':
      return '剧集'
    case 'variety':
      return '综艺'
    case 'anime':
      return '动漫'
    case 'music':
      return '音乐'
  }
  return '影视'
}

/** 同一部片子常有多条线路来自同一个源，标签上只说一次 */
function providerTags(m: MediaItem) {
  const seen = new Set<string>()
  const out: string[] = []
  for (const e of m.editions ?? []) {
    const n = e.provider || ''
    if (!n || seen.has(n)) continue
    seen.add(n)
    out.push(n)
    if (out.length === 2) break
  }
  return out
}

/**
 * 网盘标签：有几个盘写几个（夸克 / 115 / 阿里 / 百度…）。
 * 以前只说一句「网盘可转存」，等于没说——用户要的正是「哪个盘」。
 * transferable=false 的那个盘没接转存驱动，标签上加个「存」字提示要自己复制。
 */
function driveTagsOf(list: { driveType?: string; url?: string }[]) {
  const seen = new Set<string>()
  const out: { key: string; label: string; transferable: boolean }[] = []
  for (const x of list) {
    const d = x.driveType || platformOf(x.url || '') || 'other'
    if (seen.has(d)) continue
    seen.add(d)
    out.push({ key: d, label: driveLabel(d), transferable: canTransfer(x.url || '') })
  }
  return out
}

function bookDrives(b: SearchBook) {
  const list = (b.offers ?? []).filter((o) => !!o.url)
  if (list.length) return driveTagsOf(list)
  return b.shareUrl ? driveTagsOf([{ url: b.shareUrl }]) : []
}

const mediaDrives = (m: MediaItem) => driveTagsOf(mediaOffers(m))

/**
 * 纯网盘分享：只有链接，没有可读章节、也没有作者。
 * 这种卡片不该按「书」处理——不能加入书架，也没有正文可读。
 */
function isShareOnly(b: SearchBook) {
  return !!b.shareUrl && !(b.sources ?? []).some((s) => s.sourceName && s.sourceName !== '网盘分享')
}

/** 纯网盘卡：没有书源、没有可播线路，只有链接（音乐 / 影视分享仍按原类型归类） */
function isDriveOnly(r: Row) {
  if (r.items.length) return false
  if (!r.books.length || rowType(r) !== 'book') return false
  return r.books.every((b) => isShareOnly(b))
}

/** 卡片分类：书 / 影视 / 音乐。纯网盘分享按它自己的频道分类（shareKind）归进去。 */
function catOf(r: Row): KindKey {
  return rowType(r)
}

/** 卡片标题旁的类型徽标：书 / 电影 / 剧集 / 音乐 / 网盘资源 */
function badgeOf(r: Row) {
  if (isDriveOnly(r)) return { cls: 'b-drive', text: '网盘资源' }
  const t = rowType(r)
  if (t === 'music') return { cls: 'b-music', text: '音乐' }
  if (t === 'video') return { cls: 'b-video', text: r.type === 'media' ? kindLabel(r.item!) : '影视' }
  return { cls: 'b-book', text: '书' }
}

/**
 * 一条结果的真实类型。
 * 书源结果就是「书」；网盘分享没有书源，类型只能看频道分类（shareKind）——
 * 音乐频道抓来的专辑链接必须算音乐，不能再当书混进书架。
 */
function bookTypeOf(b: SearchBook): 'book' | 'video' | 'music' {
  switch (b.shareKind) {
    case 'music':
      return 'music'
    case 'movie':
    case 'tv':
    case 'variety':
    case 'anime':
      return 'video'
  }
  return 'book'
}

function rowType(r: Row): 'book' | 'video' | 'music' {
  if (r.type === 'media' && r.item) return isMusicKind(r.item) ? 'music' : 'video'
  return r.book ? bookTypeOf(r.book) : 'video'
}

/** 结果是「书」还是「网盘上的影音」：后者不该给「加入书架 / 在线阅读」 */
const isBookRow = (r: Row) => catOf(r) === 'book'

/* ---------------- 一张卡的链接清单 ---------------- */

/** 频道的 source 前面补 @，采集站 / 盘搜保持原名 */
function srcLabel(name: string, origin?: string) {
  const n = (name || '').trim()
  if (!n) return ''
  // 盘搜是个聚合服务，不是频道：别给它加 @，也不该让它冒充「来自某个频道」
  if (/^(pansou|盘搜)$/i.test(n)) return '盘搜'
  if (origin === 'tg' || (!origin && /^[A-Za-z0-9_]{3,64}$/.test(n))) return '@' + n
  return n
}

const linkCache = new WeakMap<Row, LinkRef[]>()

/**
 * 把这张卡涉及的所有网盘链接收成一份：书源分享、频道的多条、盘搜、采集站挂的网盘。
 * 同一条链接被多个频道发过时按 URL 合并，来源记成一串。
 */
function linksOf(r: Row): LinkRef[] {
  const cached = linkCache.get(r)
  if (cached) return cached
  const map = new Map<string, LinkRef>()
  const add = (url?: string, drive?: string, code?: string, source?: string) => {
    const u = (url || '').trim()
    if (!u) return
    const d = drive || platformOf(u) || 'other'
    const cur = map.get(u)
    if (cur) {
      if (source && !cur.sources.includes(source)) cur.sources.push(source)
      if (!cur.passcode && code) cur.passcode = code
      return
    }
    map.set(u, {
      driveType: d,
      url: u,
      passcode: code,
      sources: source ? [source] : [],
      transferable: canTransfer(u)
    })
  }
  for (const b of r.books) {
    for (const o of b.offers ?? []) add(o.url, o.driveType, o.passcode, srcLabel(o.source || b.shareSource || '', b.shareOrigin))
    if (b.shareUrl) add(b.shareUrl, platformOf(b.shareUrl), b.passcode, srcLabel(b.shareSource || '', b.shareOrigin))
  }
  for (const m of r.items) {
    for (const e of m.editions ?? []) {
      if (e.carrier !== 'netdisk' || !e.shareUrl) continue
      const prov = /pansou|盘搜/i.test(e.provider || '') ? '盘搜' : e.provider || '网盘'
      add(e.shareUrl, e.driveType || platformOf(e.shareUrl), e.shareCode, prov)
    }
  }
  const out = [...map.values()]
  linkCache.set(r, out)
  return out
}

const linkCount = (r: Row) => linksOf(r).length
const anyTransferable = (r: Row) => linksOf(r).some((l) => l.transferable)

/** 卡片上的网盘小标签：夸克 3 / 百度 2，盘名后面跟条数 */
function driveSummary(r: Row) {
  const m = new Map<string, { key: string; label: string; n: number; transferable: boolean }>()
  for (const l of linksOf(r)) {
    const cur = m.get(l.driveType)
    if (cur) {
      cur.n++
      cur.transferable = cur.transferable || l.transferable
      continue
    }
    m.set(l.driveType, { key: l.driveType, label: driveLabel(l.driveType), n: 1, transferable: l.transferable })
  }
  return [...m.values()]
}

/** 这张卡来自哪些电报频道（盘搜 / 采集站不算频道） */
function channelNames(r: Row) {
  const out: string[] = []
  for (const b of r.books) {
    const n = (b.shareSource || '').trim()
    if (n && b.shareOrigin === 'tg' && !out.includes('@' + n)) out.push('@' + n)
  }
  return out
}

function bookSourcesOf(r: Row) {
  const seen = new Set<string>()
  const out: string[] = []
  for (const b of r.books) {
    for (const s of b.sources ?? []) {
      if (!s.sourceName || s.sourceName === '网盘分享' || seen.has(s.sourceName)) continue
      seen.add(s.sourceName)
      out.push(s.sourceName)
    }
  }
  return out
}

/**
 * 除了「来自 @频道」之外，这张卡还能说清的来源：采集站 / 盘搜 / 手动导入。
 * 以前只有频道标签，采集站和盘搜来的片子卡片上一个「哪来的」都没有，
 * 用户只能点进详情才知道。这里跟频道标签互补，同一家不重复写。
 */
function otherSources(r: Row) {
  const skip = new Set<string>([...channelNames(r), ...bookSourcesOf(r)])
  const out: string[] = []
  const push = (s: string) => {
    const v = s.trim()
    if (!v || skip.has(v) || out.includes(v)) return
    out.push(v)
  }
  for (const m of r.items) {
    for (const e of m.editions ?? []) {
      const p = (e.provider || '').trim()
      if (!p) continue
      push(/pansou|盘搜/i.test(p) ? '盘搜' : p)
    }
  }
  for (const l of linksOf(r)) {
    for (const s of l.sources) if (!s.startsWith('@') && s !== '网盘') push(s)
  }
  return out
}

/** 卡片上的「来源」：频道优先，其次采集站 / 盘搜，最后书源；合在一个标签里，不刷屏 */
function originOf(r: Row) {
  const list = [...channelNames(r), ...otherSources(r), ...bookSourcesOf(r)]
  return {
    head: list.slice(0, 2).join(' · '),
    more: Math.max(0, list.length - 2),
    title: list.join('、')
  }
}

function passKind(r: Row) {
  return kind.value === 'all' || catOf(r) === kind.value
}

function passAvail(key: 'all' | AvailKey, r: Row) {
  if (key === 'all') return true
  const links = linksOf(r)
  if (catOf(r) === 'book') {
    // 书的「下载」= 能导出 EPUB / TXT，跟能不能读是同一件事
    if (key === 'live' || key === 'download') return r.books.some((b) => canRead(b))
    return links.some((l) => l.transferable) || r.books.some(canTransferBook)
  }
  if (key === 'netdisk') {
    return links.some((l) => l.transferable) || r.items.some(mediaTransferable)
  }
  if (key === 'live') return r.items.some(mediaLive)
  return r.items.some(mediaDownload) || r.items.some((m) => mediaLive(m))
}

/** 原始行：书和影音各铺一遍，然后按标题聚成一张卡 */
const allRows = computed<Row[]>(() => {
  // 用「这一屏结果对应的关键词」算分，而不是输入框里的字：
  // 点 ✕ 只清输入框时，结果要留在原地，不能因为关键词变空就整屏消失。
  const kw = lastQueried.value
  const out: Row[] = []
  for (const b of books.value) {
    out.push({ key: 'bk:' + b.key, type: 'book', book: b, books: [b], items: [], score: bookScore(b, kw) })
  }
  for (const m of mediaItems.value) {
    out.push({ key: 'md:' + m.id, type: 'media', item: m, books: [], items: [m], score: mediaScore(m, kw) })
  }
  return buildClusters(out)
})

/** 分类先过一遍，后面的计数都以它为准 */
const kindBase = computed<Row[]>(() => allRows.value.filter(passKind))

/**
 * 真正会展示的那一批：严格模式下只留标题真含关键词的行。
 * 弱匹配不折叠、也不提示，数字和列表必须对得上——以前「全部 60」下面只有 49 条，
 * 就是因为折叠的 11 条也被算进了 tab。
 */
const shownRows = computed<Row[]>(() =>
  strict.value ? allRows.value.filter((r) => r.score >= 30) : allRows.value
)

const rows = computed<Row[]>(() =>
  shownRows.value.filter(passKind).filter((r) => passAvail(avail.value, r)).sort((a, b) => b.score - a.score)
)

const displayRows = computed(() => rows.value)

/** 真正铺到 DOM 里的那一段：先 60 条，点「再看」再加，避免几百条一次渲染 */
const visibleRows = computed(() => displayRows.value.slice(0, renderLimit.value))
const hasMoreRows = computed(() => displayRows.value.length > renderLimit.value)
function showMoreRows() {
  renderLimit.value += 60
}

/** tab 数字 = 点下去真能看到几条：分类只受另一组筛选影响，不把自己那一层算进去 */
function kindCount(k: KindKey) {
  const list = shownRows.value.filter((r) => passAvail(avail.value, r))
  return k === 'all' ? list.length : list.filter((r) => catOf(r) === k).length
}

function availCount(a: 'all' | AvailKey) {
  const list = shownRows.value.filter(passKind)
  return a === 'all' ? list.length : list.filter((r) => passAvail(a, r)).length
}

/** 空态文案用：不受筛选影响的分类总数 */
function totalOf(k: KindKey) {
  return k === 'all' ? shownRows.value.length : shownRows.value.filter((r) => catOf(r) === k).length
}

const hasBooksInScope = computed(() => kind.value === 'all' || kind.value === 'book')
const filtered = computed(() => kind.value !== 'all' || avail.value !== 'all')

const kindsBlock = computed(() => status.value === 'loading' && !rows.value.length)

/** 搜索中那块右侧的小字：书源问到几个、影音回了没 */
const searchNote = computed(() => {
  const parts: string[] = []
  if (totalSources.value && hasBooksInScope.value) {
    // 只搜影音时书源压根不参与，就别报「0/24」吓人
    const pool =
      poolSources.value > totalSources.value ? ` · 库里 ${poolSources.value} 个` : ''
    parts.push(`书源回了 ${answered.value}/${totalSources.value}${pool}`)
  }
  parts.push(mediaReady.value ? '影音已回' : '影音查询中')
  // 3 秒还在一半路上就说明白，别让人对着转圈猜
  if (status.value === 'loading' && slowLeft.value > 0) {
    parts.push(`还有 ${slowLeft.value} 个源在查`)
  }
  return parts.join(' · ')
})

/** 手动停用的源：本次会话里不再显示，下一次搜索服务端也不会再查 */
const hiddenSrc = ref<Set<string>>(new Set())
const visibleSources = computed(() =>
  mediaSources.value.filter((s) => s.enabled !== false && !hiddenSrc.value.has(s.name))
)

/**
 * 同一采集站常被导入成「量子资源」「量子资源2」两条，域名一样。
 * 按域名归并成一行，状态取最好的那条：面板里三行同名站只会让人以为源全挂了。
 */
const srcGroups = computed(() => {
  const m = new Map<
    string,
    {
      key: string
      label: string
      names: string[]
      type?: string
      ok: boolean
      count: number
      cooling: boolean
      error?: string
      fails: number
    }
  >()
  for (const s of visibleSources.value) {
    const key = (s.base || s.name).toLowerCase()
    const cur = m.get(key)
    if (!cur) {
      m.set(key, {
        key,
        label: s.name,
        names: [s.name],
        type: s.type,
        ok: s.ok,
        count: s.count,
        cooling: !!s.cooling,
        error: s.error,
        fails: s.fails || 0
      })
      continue
    }
    cur.names.push(s.name)
    cur.count += s.count
    cur.fails = Math.max(cur.fails, s.fails || 0)
    if (s.ok) {
      cur.ok = true
      cur.cooling = false
      cur.error = undefined
    } else if (!cur.ok && !cur.error) {
      cur.error = s.error
    }
  }
  return [...m.values()]
})

/** 源健康度：按域名归并后几个正常 / 一共几个 */
const srcHealth = computed(() => {
  const total = srcGroups.value.length
  const ok = srcGroups.value.filter((s) => s.ok).length
  return { total, ok }
})
const failedMediaSources = computed(() => srcGroups.value.filter((s) => !s.ok))

/** 停用一行（同域名的几条一起停）：死站不值得每轮搜索都等它超时 */
async function disableSourceGroup(g: { names: string[]; label: string }) {
  try {
    await toggleMediaSources(g.names, false)
    hiddenSrc.value = new Set([...hiddenSrc.value, ...g.names])
    toastSuccess(`已停用「${g.label}」，下一轮搜索不再查它`)
  } catch (e: any) {
    toastError(e?.message || '停用失败')
  }
}

/** 频道也算源：5 个频道里几个连上了、几个命中了 */
const tgTotal = ref(0)
const tgHits = ref<TGChannelHit[]>([])
const tgHealth = computed(() => ({
  total: tgTotal.value,
  ok: tgHits.value.filter((h) => h.ok).length
}))
const tgRows = computed(() => tgHits.value)

/** 源状态弹窗按类型分 tab：影视采集 / 音乐接口 / 盘搜 / 书源 / 频道 */
const srcTab = ref<'video' | 'music' | 'pansou' | 'book' | 'tg'>('video')

const srcBuckets = computed(() => {
  const video: typeof srcGroups.value = []
  const music: typeof srcGroups.value = []
  const pansou: typeof srcGroups.value = []
  for (const g of srcGroups.value) {
    const t = g.type || ''
    if (t === 'pansou') pansou.push(g)
    else if (t === 'music' || t === 'subsonic') music.push(g)
    else video.push(g)
  }
  return { video, music, pansou }
})

const srcTabs = computed(() => [
  { key: 'video' as const, label: '影视采集', n: srcBuckets.value.video.length },
  { key: 'music' as const, label: '音乐接口', n: srcBuckets.value.music.length },
  { key: 'pansou' as const, label: '盘搜', n: srcBuckets.value.pansou.length },
  { key: 'book' as const, label: '书源', n: totalSources.value },
  { key: 'tg' as const, label: '频道', n: tgTotal.value }
])

const srcTabRows = computed(() => {
  if (srcTab.value === 'music') return srcBuckets.value.music
  if (srcTab.value === 'pansou') return srcBuckets.value.pansou
  return srcBuckets.value.video
})

/** 一条「源状态」出入口：媒体源 + 频道合成一个数字，点开再分 tab 看 */
const srcAllHealth = computed(() => ({
  ok: srcHealth.value.ok + tgHealth.value.ok,
  total: srcHealth.value.total + tgHealth.value.total
}))

function openSrcStatus() {
  const hit = srcTabs.value.find((t) => t.n > 0)
  srcTab.value = hit ? hit.key : 'book'
  srcOpen.value = true
}

/** 弹窗底部「去改」跟着当前 tab 走：从书源 tab 点进去还落在影视源上，等于白点 */
const srcFoot = computed(() => {
  switch (srcTab.value) {
    case 'tg':
      return { to: '/shares', label: '去频道源改' }
    case 'book':
      return { to: '/sources?tab=book', label: '去书源页改' }
    case 'music':
      return { to: '/sources?tab=music', label: '去音乐接口改' }
    case 'pansou':
      return { to: '/sources?tab=pansou', label: '去盘搜设置' }
    default:
      return { to: '/sources?tab=tv', label: '去影视源改' }
  }
})

/** 源的类型说人话：面板里一眼看出这是影视采集站还是音乐接口 */
function srcTypeLabel(t?: string) {
  const map: Record<string, string> = {
    cms: '影视采集',
    jellyfin: 'Jellyfin',
    emby: 'Emby',
    subsonic: 'Subsonic',
    music: '音乐接口',
    pansou: '盘搜',
    shares: '频道源'
  }
  return map[t || ''] || '影音源'
}

/** 后端报错太长，压成一句人话 */
function shortErr(e?: string) {
  const s = (e || '').trim()
  if (!s) return '无响应'
  if (/actively refused|connection refused/i.test(s)) return '连接被拒绝'
  if (/no such host|dns/i.test(s)) return '域名解析失败'
  if (/timeout|deadline exceeded/i.test(s)) return '超时没回应'
  if (/401|403/.test(s)) return '鉴权失败'
  if (/unexpected token|invalid character|not http|script/i.test(s)) return '这条不是接口地址'
  return s.length > 30 ? s.slice(0, 30) + '…' : s
}

/** 很多书源给的简介就是“...”，别占一行位置 */
function tidyIntro(s?: string) {
  const t = (s || '').replace(/^[\s.。·、…—–-]+/, '').trim()
  if (t.length < 6) return ''
  return t.length > 90 ? t.slice(0, 90) + '…' : t
}

/* ---------------- 封面挂了不留白 ---------------- */
const broken = ref<Set<string>>(new Set())
function markBroken(k: string) {
  broken.value.add(k)
}

/* ---------------- 打开 / 下载 / 转存 ---------------- */

function readHint(b: SearchBook) {
  if (canRead(b)) return ''
  if (hasShare(b)) return '这条只有网盘分享，没有能在线阅读的书源'
  return '这条来源没有详情页地址，换个来源'
}

function openBook(b: SearchBook) {
  const hit = readableOf(b)
  if (!hit) return
  router.push({
    name: 'reader',
    query: { source: String(hit.sourceId), url: hit.bookUrl, title: b.title }
  })
}

function openDetail(b: SearchBook) {
  router.push({ name: 'book', params: { key: b.key } })
}

/* ---------------- 加入书架 ---------------- */

// 书架存的是「书档案 id」，搜索结果里拿到的是「书源 id」，两者对不上；
// 所以判断「是否已在书架」用书名比对（书架列表一次能拿到全部书名），
// 本次会话里刚加的再用 key 记住，避免同名书不同版本误判成已加。
const shelfTitles = ref<Set<string>>(new Set())
const shelfAdded = ref<Set<string>>(new Set())
const shelfBusy = ref('')

async function loadShelfIds() {
  try {
    const r = await fetchShelf()
    shelfTitles.value = new Set((r.items ?? []).map((i) => i.title))
  } catch {
    // 拉不到就当都不在书架：按钮还是能点，点了会走接口再判断
  }
}

function shelfSourceId(b: SearchBook) {
  return b.sources?.[0]?.sourceId ?? 0
}

function inShelf(b: SearchBook) {
  return shelfAdded.value.has(b.key) || shelfTitles.value.has(b.title)
}

async function addShelf(b: SearchBook) {
  const src = b.sources?.[0]
  if (!src?.sourceId) {
    toastError('这条结果没有书源 id，加不进书架（可能来自网盘分享）')
    return
  }
  if (shelfBusy.value) return
  shelfBusy.value = b.key
  try {
    // 书架只存「书 → 书架」这条关系，书本身要有目录档案。
    // 以前这里直接调 addToShelf 会报「请先取目录」，所以先拉一次目录（服务端有缓存，第二回是秒开）。
    let bookSourceId = src.sourceId
    if (src.bookUrl) {
      const toc = await fetchToc(src.sourceId, { url: src.bookUrl, title: b.title })
      bookSourceId = toc.bookSourceId
    }
    await addToShelf(bookSourceId)
    shelfAdded.value = new Set([...shelfAdded.value, b.key])
    shelfTitles.value = new Set([...shelfTitles.value, b.title])
    toastSuccess(`《${b.title}》已加入书架`)
  } catch (e: any) {
    toastError(e instanceof ApiError ? e.message : '加入书架失败')
  } finally {
    shelfBusy.value = ''
  }
}

/** 影音统一进详情页：选集、线路、下载面板都在那儿，卡片上不重复造一套 */
function openMedia(m: MediaItem) {
  router.push({ name: 'media', params: { id: m.id } })
}

/** 「在线听」：进详情页就开播，别让人落地后再点一次播放 */
function listenMedia(m: MediaItem) {
  router.push({
    name: 'media',
    params: { id: m.id },
    query: isMusicKind(m) ? { listen: '1' } : {}
  })
}

/** 「在线看」：有能播的线路就直接进播放器第一集，
 * 和「在线听」落地说唱保持一致；没有线路才退回详情页选集。 */
function watchMedia(m: MediaItem) {
  const editions = m.editions ?? []
  const ei = editions.findIndex((e) => e.carrier === 'live' && (e.episodes?.length ?? 0) > 0)
  const ed = ei >= 0 ? editions[ei] : null
  if (ed?.episodes?.length) {
    router.push({
      name: 'play',
      params: { id: m.id },
      query: { e: String(ei), ep: String(ed.episodes[0].idx || 1) }
    })
    return
  }
  openMedia(m)
}

/** 「下载」对影音来说必须选第几集，所以带去详情页并直接把下载面板打开 */
function openMediaDownload(m: MediaItem) {
  router.push({ name: 'media', params: { id: m.id }, query: { open: 'download' } })
}

type TransferBox = {
  title: string
  shareUrl: string
  passcode?: string
  offers: { driveType: string; url: string; passcode?: string; source?: string }[]
}
const transferBox = ref<TransferBox | null>(null)

/** 一张卡的全部链接：转存弹窗里按网盘列出来，每条都带来源频道 */
function transferCluster(r: Row) {
  const links = linksOf(r)
  if (!links.length) return
  const best = links.find((l) => l.transferable) || links[0]
  // 从「全部链接」弹窗点进来时先关掉那一层：两个弹窗叠着，Esc 会一次关俩，
  // 而且旧弹窗的遮罩会把转存面板压住（之前就是这样，点了像没反应）。
  resOpen.value = null
  transferBox.value = {
    title: rowTitle(r),
    shareUrl: best.url,
    passcode: best.passcode,
    offers: links.map((l) => ({
      driveType: l.driveType,
      url: l.url,
      passcode: l.passcode,
      source: l.sources.join(' / ')
    }))
  }
}

/** 网盘弹窗里针对某一条链接单独转存 */
function transferLink(l: LinkRef) {
  const title = resOpen.value ? rowTitle(resOpen.value) : ''
  resOpen.value = null
  transferBox.value = {
    title,
    shareUrl: l.url,
    passcode: l.passcode,
    offers: [{ driveType: l.driveType, url: l.url, passcode: l.passcode, source: l.sources.join(' / ') }]
  }
}

/* 链接详情弹窗：卡片上只留一条主链接，其余的都收在这里 */
const resOpen = ref<Row | null>(null)
/** 链接弹窗按网盘分 tab：三种盘混在一起平铺，找一条链接得从头翻到尾 */
const resTab = ref('all')
const resLinks = computed(() => (resOpen.value ? linksOf(resOpen.value) : []))
const resGroups = computed(() => {
  const m = new Map<string, { key: string; label: string; links: LinkRef[] }>()
  for (const l of resLinks.value) {
    const cur = m.get(l.driveType)
    if (cur) cur.links.push(l)
    else m.set(l.driveType, { key: l.driveType, label: driveLabel(l.driveType), links: [l] })
  }
  return [...m.values()]
})

function openResources(r: Row) {
  resTab.value = 'all'
  resOpen.value = r
}

const resTabGroups = computed(() =>
  resTab.value === 'all' ? resGroups.value : resGroups.value.filter((g) => g.key === resTab.value)
)

/** 详情：影音进详情页，可读的书进书详情，纯网盘就打开链接清单 */
function openRowDetail(r: Row) {
  if (r.item) {
    openMedia(r.item)
    return
  }
  if (r.book && !isShareOnly(r.book)) {
    openDetail(r.book)
    return
  }
  openResources(r)
}

/** 复制这张卡里最值得保存的那条链接（优先能转存的盘） */
function copyClusterLink(r: Row) {
  const links = linksOf(r)
  const best = links.find((l) => l.transferable) || links[0]
  if (best) void copyShare(best.url, best.passcode)
}

/** 主书（可在线阅读的那本）：书卡上的按钮都基于它 */
function mainBook(r: Row): SearchBook | undefined {
  return r.books.find((b) => !!readableOf(b)) || r.books[0]
}

/** 能加书架的那本：必须有书源 id（纯分享没有） */
function shelfBook(r: Row): SearchBook | undefined {
  return r.books.find((b) => (b.sources ?? []).some((s) => s.sourceId > 0))
}

function readBook(r: Row): SearchBook | undefined {
  return r.books.find((b) => canRead(b))
}

function addShelfRow(r: Row) {
  const b = shelfBook(r)
  if (b) void addShelf(b)
}

const shelfCan = (r: Row) => {
  const b = shelfBook(r)
  // 同一时间只能加一本：否则别的卡片按钮还是亮的，点了会被 addShelf 直接吞掉，像没反应
  return !!b && !inShelf(b) && !shelfBusy.value
}

const shelfText = (r: Row) => {
  const b = shelfBook(r)
  if (!b) return '加入书架'
  if (inShelf(b)) return '已加入'
  if (shelfBusy.value === b.key) return '加入中…'
  return '加入书架'
}

function openReadRow(r: Row) {
  const b = readBook(r)
  if (b) openBook(b)
}

function downloadRow(r: Row) {
  const b = readBook(r)
  if (b) downloadFor.value = b
}

function listenRow(r: Row) {
  if (!r.item) return
  if (isMusicKind(r.item)) listenMedia(r.item)
  else watchMedia(r.item)
}

function downloadMediaRow(r: Row) {
  if (r.item) openMediaDownload(r.item)
}

function transferBook(b: SearchBook) {
  if (!canTransferBook(b)) return
  transferBox.value = {
    title: b.title,
    shareUrl: b.shareUrl || '',
    passcode: b.passcode,
    offers: (b.offers ?? []).map((o) => ({ ...o, source: o.source ? srcLabel(o.source, b.shareOrigin) : '' }))
  }
}

function transferMedia(m: MediaItem) {
  const offers = mediaOffers(m)
  const best = offers.find((o) => canTransfer(o.url)) || offers[0]
  if (!best) return
  transferBox.value = {
    title: m.title,
    shareUrl: best.url,
    passcode: best.passcode,
    offers
  }
}

/** 没接驱动的网盘：把链接和提取码一起复制走，用户自己保存 */
async function copyShare(url?: string, code?: string) {
  const text = shareCopyText(url || '', code)
  if (!text) return
  try {
    await navigator.clipboard.writeText(text)
    toastSuccess(code ? `已复制链接和提取码（${driveLabel(platformOf(url || ''))}）` : '链接已复制')
  } catch {
    toastError('复制失败，手动选一下吧：' + text)
  }
}

function copyBookShare(b: SearchBook) {
  const best = (b.offers ?? []).find((o) => o.url) || { url: b.shareUrl || '', passcode: b.passcode }
  void copyShare(best.url, best.passcode || b.passcode)
}

function copyMediaShare(m: MediaItem) {
  const best = mediaOffers(m)[0]
  if (best) void copyShare(best.url, best.passcode)
}

/** 有网盘链接就算；转存不了也给「复制链接」，不能因为没接驱动就当成没有 */
const bookHasLink = (b: SearchBook) => !!(b.shareUrl || (b.offers ?? []).some((o) => o.url))

/* ---------------- 书：导出下载 ---------------- */

const downloadFor = ref<SearchBook | null>(null)
const dlBusy = ref('')
const dlMsg = ref('')
const dlJobId = ref(0)
let dlTimer: number | undefined

function stopDownloadPoll() {
  if (dlTimer) window.clearInterval(dlTimer)
  dlTimer = undefined
}

function pollDownload(jobId: number, title: string, format: 'txt' | 'epub') {
  stopDownloadPoll()
  const startedAt = Date.now()
  const fmt = format.toUpperCase()
  dlTimer = window.setInterval(async () => {
    try {
      const j = await fetchExport(jobId)
      if (j.status === 'done') {
        stopDownloadPoll()
        dlMsg.value = `《${title}》${fmt} 导出完成，正在下载到本地…`
        try {
          await downloadExport(jobId, j.fileName || `${title}.${format}`)
          dlMsg.value = `《${title}》${fmt} 已下载（${j.fileName || title + '.' + format}）。`
        } catch {
          dlMsg.value = `《${title}》导出完成，去「任务」里点「下载到本机」。`
        }
        return
      }
      if (j.status === 'failed') {
        stopDownloadPoll()
        dlMsg.value = `《${title}》导出失败：${j.error || '未知原因'}`
        return
      }
      dlMsg.value = `《${title}》${fmt} 导出中 ${j.progress || 0}%（${j.written || 0}/${j.chapters || 0} 章），完成后自动下载，别关这个页面…`
      if (Date.now() - startedAt > 20 * 60 * 1000) {
        stopDownloadPoll()
        dlMsg.value = `《${title}》还在后台导出，可以去「任务」里看进度并手动下载。`
      }
    } catch {
      /* 网络抖动：下一轮继续问 */
    }
  }, 2000)
}

async function download(b: SearchBook, format: 'txt' | 'epub') {
  const hit = readableOf(b)
  if (!hit) return
  dlBusy.value = b.key
  dlMsg.value = ''
  dlJobId.value = 0
  try {
    const job = await createExportFromSource({
      sourceId: hit.sourceId,
      bookUrl: hit.bookUrl || '',
      title: b.title,
      author: b.author,
      format
    })
    dlJobId.value = job.jobId
    dlMsg.value = `《${b.title}》${format.toUpperCase()} 已开始导出（任务 #${job.jobId}），完成后自动下载到本地…`
    pollDownload(job.jobId, b.title, format)
  } catch (e: any) {
    dlMsg.value = `《${b.title}》导出失败：${e?.message || '未知错误'}`
    toastError(dlMsg.value)
  } finally {
    dlBusy.value = ''
  }
}

function pickFormat(format: 'txt' | 'epub') {
  const b = downloadFor.value
  downloadFor.value = null
  if (b) void download(b, format)
}

/* ---------------- 搜索历史 ---------------- */

const HISTORY_BASE = 'looksaver.searchHistory'
const HISTORY_MAX = 10
const historyWords = ref<string[]>([])

/** 历史按账号分开：换个人登录不该看见别人搜过什么 */
function historyKey() {
  migrateLegacy(HISTORY_BASE)
  return userKey(HISTORY_BASE)
}

function loadHistory() {
  try {
    const arr = JSON.parse(localStorage.getItem(historyKey()) || '[]')
    historyWords.value = Array.isArray(arr)
      ? arr.filter((x) => typeof x === 'string' && x.trim()).slice(0, HISTORY_MAX)
      : []
  } catch {
    historyWords.value = []
  }
}

function saveHistory(list: string[]) {
  historyWords.value = list.slice(0, HISTORY_MAX)
  try {
    localStorage.setItem(historyKey(), JSON.stringify(historyWords.value))
  } catch {
    /* 隐私模式：记不住也不影响搜索 */
  }
}

function rememberWord(kw: string) {
  const k = kw.trim()
  if (!k) return
  saveHistory([k, ...historyWords.value.filter((x) => x !== k)])
}

const forgetWord = (k: string) => saveHistory(historyWords.value.filter((x) => x !== k))
const clearHistory = () => saveHistory([])

/* ---------------- 发请求 ---------------- */

const abort = ref<AbortController | null>(null)

function resetFilters() {
  kind.value = 'all'
  avail.value = 'all'
}

/**
 * @param keyword 关键词
 * @param fromRoute 这次搜索是 URL 触发的（刷新 / 前进后退 / 发现页跳进来）。
 *   手动搜新词要把上一部片的年份偏好和分类筛选清掉，从路由进来则保留。
 */
async function run(keyword?: string, opts: { fromRoute?: boolean } = {}) {
  const kw = (keyword ?? q.value).trim()
  if (!kw) return
  const isNew = kw !== lastQueried.value
  q.value = kw
  lastQueried.value = kw
  rememberWord(kw)
  if (isNew) {
    // 换了关键词：上一轮的「音乐 / 可下载」不该继续影响这一轮
    resetFilters()
    filtersOpen.value = false
  }
  if (isNew && !opts.fromRoute) {
    // 发现页带来的年份只服务于那一部片，手动搜新词要丢掉
    yearHint.value = 0
  }
  // 搜索词写进 URL：刷新、收藏、把结果页发给别人都不丢
  if (route.query.q !== kw) {
    const next: Record<string, any> = { ...route.query, q: kw }
    if (!opts.fromRoute) {
      if (!yearHint.value) delete next.y
      delete next.kind
    }
    void router.replace({ path: route.path, query: next })
  }

  abort.value?.abort()
  const ac = new AbortController()
  abort.value = ac

  status.value = 'loading'
  books.value = []
  answered.value = 0
  slowLeft.value = 0
  tgTotal.value = 0
  tgHits.value = []
  failed.value = 0
  totalSources.value = 0
  poolSources.value = 0
  renderLimit.value = 60
  notice.value = ''
  error.value = ''

  mediaItems.value = []
  mediaSources.value = []
  mediaElapsed.value = 0
  mediaErr.value = ''
  mediaReady.value = false
  mediaTimedOut.value = false
  panTimedOut.value = false
  dlMsg.value = ''

  try {
    await searchStream(
      kw,
      (name, data) => {
        if (name === 'partial') {
          if (data.stage === 'no_adapter') {
            notice.value = data.message || '还没有启用任何来源，先去「来源」里配几条。'
            return
          }
          if (data.stage === 'searching') {
            totalSources.value = data.sources ?? 0
            poolSources.value = data.sourcesTotal ?? 0
            tgTotal.value = data.tgTotal ?? 0
            return
          }
          if (data.stage === 'error') {
            error.value = data.message ?? '搜索失败'
            status.value = 'error'
            return
          }
          if (data.books?.length) {
            books.value = mergeBooks(books.value, data.books, kw)
            cacheBooks(books.value)
            for (const b of data.books) {
              if (b.sources?.length) saveAlts(b.title, b.sources)
            }
          }
        }
        if (name === 'source') {
          answered.value = data.answered ?? answered.value
          if (data.stage === 'slow') slowLeft.value = data.remaining ?? 0
          if (data.stage === 'tg' && data.tgChannels) tgHits.value = data.tgChannels
        }
        // 影音和书籍同一条流：谁先回来谁先渲染，列表里自然按分数排在一起
        if (name === 'media') {
          const m = data as unknown as MediaSearchResult & { error?: string }
          mediaReady.value = true
          mediaItems.value = m.items ?? []
          mediaSources.value = m.sources ?? []
          mediaElapsed.value = m.elapsedMs ?? 0
          mediaErr.value = m.error ?? ''
          // lastq 按账号分家：B 账号不该拿 A 账号的关键词去自动重搜
          if (m.items?.length) sessionStorage.setItem(userKey('looksaver.lastq'), kw)
        }
        if (name === 'done') {
          slowLeft.value = 0
          if (data.tgChannels?.length) tgHits.value = data.tgChannels
          failed.value = data.failed ?? 0
          totalSources.value = data.sources ?? totalSources.value
          poolSources.value = data.sourcesTotal ?? poolSources.value
          mediaTimedOut.value = data.mediaSent === false && (data.mediaSources ?? 0) > 0
          panTimedOut.value = data.panTimedOut === true
          status.value = 'done'
        }
      },
      ac.signal,
      { strict: strict.value, deep: deepMode.value }
    )
    if (status.value === 'loading') status.value = 'done'
  } catch (e) {
    if ((e as Error).name === 'AbortError') return
    status.value = 'error'
    error.value = e instanceof ApiError ? e.message : '搜索失败，请检查服务状态'
    toastError(error.value)
  }
}

/** 只清输入框：搜索页被 KeepAlive 缓存着，结果要留在原地，
 * 用户点 ✕ 往往只是想换个词重搜，不该把已经抓回来的几十条一起扔掉。
 * URL 也不动，刷新或从详情页返回还能还原这一屏。 */
function clearInput() {
  q.value = ''
}

/** 停止这一轮搜索：已回来的结果留着，一条都没回来就回到首页 */
function cancelSearch() {
  abort.value?.abort()
  abort.value = null
  slowLeft.value = 0
  if (status.value !== 'loading') return
  status.value = rows.value.length ? 'done' : 'idle'
}

/** 同一本书在多个源的命中收拢成一条；后到的批次只补空字段，不覆盖已有内容 */
function mergeBooks(prev: SearchBook[], incoming: SearchBook[], keyword: string) {
  const map = new Map(prev.map((b) => [b.key, b]))
  for (const b of incoming) {
    const old = map.get(b.key)
    if (!old) {
      map.set(b.key, { ...b, sources: [...(b.sources ?? [])] })
      continue
    }
    const seen = new Set(old.sources.map((s) => `${s.sourceName}|${s.latestChapter ?? ''}`))
    for (const s of b.sources ?? []) {
      const k = `${s.sourceName}|${s.latestChapter ?? ''}`
      if (!seen.has(k)) {
        old.sources.push(s)
        seen.add(k)
      }
    }
    if (!old.cover && b.cover) old.cover = b.cover
    if (!old.author && b.author) old.author = b.author
    if (!old.intro && b.intro) old.intro = b.intro
    if (b.offers?.length) {
      const have = old.offers ?? (old.offers = [])
      for (const o of b.offers) {
        if (o?.driveType && o.url && !have.some((x) => x.driveType === o.driveType)) have.push(o)
      }
    }
    if (b.shareUrl && shareRank(b.shareUrl) > shareRank(old.shareUrl || '')) {
      old.shareUrl = b.shareUrl
      old.passcode = b.passcode
      old.shareOrigin = b.shareOrigin
    }
  }
  void keyword
  return [...map.values()]
}

function shareRank(url: string) {
  const p = platformOf(url)
  const i = TRANSFERABLE.indexOf(p)
  return i < 0 ? -1 : TRANSFERABLE.length - i
}

/* ---------------- 生命周期 ---------------- */

onMounted(() => {
  loadHistory()
  void loadShelfIds()
  const pk = route.query.kind
  if (pk === 'video' || pk === 'book' || pk === 'music') kind.value = pk
  // 从发现页点海报会带年份过来：同名片优先，不硬过滤
  const y = Number(route.query.y ?? 0)
  if (Number.isFinite(y) && y > 1900) yearHint.value = y
  const preset = route.query.q
  if (typeof preset === 'string' && preset.trim()) {
    lastQueried.value = ''
    run(preset, { fromRoute: true })
    // run() 会重置筛选，路由里点名要看的分类要在这之后再落回去
    if (pk === 'video' || pk === 'book' || pk === 'music') kind.value = pk
  }
})

watch(
  () => route.query.q,
  (v) => {
    // 离开搜索页去详情时 route.query.q 会变空：这时候千万别清结果，
    // 否则从详情按返回看到的是一张空页。回来时同一个关键词也不再重搜。
    if (route.name !== 'search') return
    if (typeof v === 'string' && v.trim()) {
      if (v === lastQueried.value) return
      const y = Number(route.query.y ?? 0)
      yearHint.value = Number.isFinite(y) && y > 1900 ? y : 0
      run(v, { fromRoute: true })
      const k = route.query.kind
      if (k === 'video' || k === 'book' || k === 'music') kind.value = k
    }
  }
)

// 注意：SearchPage 被 App.vue 的 KeepAlive 缓存，切走页面只会走
// onDeactivated、不会走这里的 onUnmounted——所以这段清理只在整站卸载时生效，
// 是有意为之：搜索结果与导出的自动下载轮询在用户离开页面后继续跑完，
// 回来时状态原样。别把「切走就停」的语义加进来，那会丢掉进行中的下载。
onUnmounted(() => {
  abort.value?.abort()
  stopDownloadPoll()
})
</script>

<template>
  <section class="hero" :class="{ compact: status !== 'idle' }">
    <p class="eyebrow"><span class="dot" />多源聚合 · 在线阅读 · 在线看听 · 一键转存</p>
    <h1>一个搜索框，找书、看片、听歌。</h1>

    <form class="searchbar" @submit.prevent="run()">
      <svg class="mag" viewBox="0 0 20 20" aria-hidden="true">
        <circle cx="8.5" cy="8.5" r="5.5" />
        <path d="M12.8 12.8 17 17" />
      </svg>
      <input
        v-model="q"
        type="text"
        placeholder="书名、片名、歌手"
        enterkeyhint="search"
        autocomplete="off"
      />
      <button v-if="q" class="clr" type="button" title="清空输入" @click="clearInput">✕</button>
      <AppButton
        v-if="status === 'loading'"
        variant="secondary"
        title="停止这次搜索"
        @click="cancelSearch"
      >
        停止
      </AppButton>
      <AppButton v-else variant="primary" @click="run()">搜索</AppButton>
    </form>

    <div v-if="historyWords.length" class="chips recent">
      <span class="chips-label">最近</span>
      <span v-for="w in historyWords" :key="w" class="hist">
        <button class="hist-word" type="button" :title="`再搜一次「${w}」`" @click="run(w)">{{ w }}</button>
        <button class="hist-x" type="button" title="从历史里删掉" @click="forgetWord(w)">✕</button>
      </span>
      <button class="hist-clear" type="button" @click="clearHistory">清空</button>
    </div>
  </section>

  <!-- 一条工具栏：分类 / 筛选 / 书籍来源 / 源健康度，全塞进一行，不再叠四排 tab -->
  <div v-if="status !== 'idle'" class="toolbar">
    <div class="seg" role="tablist" aria-label="按内容类型筛选">
      <button
        v-for="k in kinds"
        :key="k.key"
        type="button"
        role="tab"
        class="segbtn"
        :class="{ active: kind === k.key }"
        :aria-selected="kind === k.key"
        @click="kind = k.key"
      >
        {{ k.label }}<span class="num">{{ kindCount(k.key) }}</span>
      </button>
    </div>

    <span class="vsep" />

    <button
      type="button"
      class="fbtn"
      :aria-expanded="filtersOpen"
      @click="filtersOpen = !filtersOpen"
    >
      筛选<template v-if="avail !== 'all'">：{{ avails.find((a) => a.key === avail)?.label }}</template>
      <span class="fcaret">{{ filtersOpen ? '▴' : '▾' }}</span>
    </button>

    <div
      class="filters"
      :class="{ open: filtersOpen }"
      role="tablist"
      aria-label="按能不能立刻用筛选"
    >
      <span class="flabel">筛选</span>
      <button
        v-for="a in avails"
        :key="a.key"
        type="button"
        role="tab"
        class="fchip"
        :class="{ active: avail === a.key, off: !availCount(a.key) }"
        :aria-selected="avail === a.key"
        :disabled="a.key !== 'all' && !availCount(a.key)"
        @click="avail = a.key"
      >
        {{ a.label }}<span class="num">{{ availCount(a.key) }}</span>
      </button>
    </div>

    <div class="tright">
      <button
        v-if="allRows.length"
        type="button"
        class="strictchip"
        :class="{ active: strict }"
        :aria-pressed="strict"
        :title="strict ? '只显示书名含关键词的结果' : '包含简介中提到关键词的书'"
        @click="toggleStrict"
      >
        <span class="tick">{{ strict ? '✓' : '' }}</span>标题含关键词
      </button>

      <button
        type="button"
        class="strictchip"
        :class="{ active: deepMode }"
        :aria-pressed="deepMode"
        :title="deepMode ? '已开启：多跑约三倍书源，耗时更长' : '常用源没找到时，再多跑一批冷门源'"
        @click="toggleDeep"
      >
        <span class="tick">{{ deepMode ? '✓' : '' }}</span>深度搜索
      </button>

      <button
        v-if="mediaSources.length || tgTotal > 0 || totalSources > 0"
        class="health"
        :class="{ bad: srcAllHealth.ok < srcAllHealth.total }"
        type="button"
        :title="`媒体源与频道 ${srcAllHealth.ok}/${srcAllHealth.total} 正常；书源本轮 ${totalSources} 条，按「回了几个」统计`"
        @click="openSrcStatus"
      >
        源状态<b class="num">{{ srcAllHealth.ok }}/{{ srcAllHealth.total }}</b>
      </button>
      <span v-else-if="status === 'loading'" class="working">
        <i /><i /><i />
      </span>
    </div>
  </div>

  <!-- 源 / 频道状态都进弹窗：这些是排查用的细节，摊在页面里会把结果列表挤下去 -->
  <AppDialog
    v-if="srcOpen"
    title="源状态"
    :subtitle="`媒体与频道正常 ${srcAllHealth.ok} / ${srcAllHealth.total} · 书源本轮 ${totalSources} 条（另计）`"
    :width="620"
    @close="srcOpen = false"
  >
    <div class="stabs" role="tablist" aria-label="按来源类型查看">
      <button
        v-for="t in srcTabs"
        :key="t.key"
        type="button"
        role="tab"
        class="stab"
        :class="{ active: srcTab === t.key }"
        :aria-selected="srcTab === t.key"
        @click="srcTab = t.key"
      >
        {{ t.label }}<span class="num">{{ t.n }}</span>
      </button>
    </div>

    <ul v-if="srcTab === 'tg'" class="srclist">
      <li v-for="c in tgRows" :key="c.channel">
        <span class="sdot" :class="{ off: !c.ok }" />
        <b class="sname">@{{ c.channel }}</b>
        <span class="stype">{{ c.kind === 'video' ? '影视' : c.kind === 'music' ? '音乐' : c.kind === 'book' ? '书籍' : '综合' }}</span>
        <span v-if="c.error" class="sbad" :title="c.error">{{ shortErr(c.error) }}</span>
        <span v-else-if="c.found" class="scount num">{{ c.found }} 条</span>
        <span v-else class="sbad">没命中</span>
        <span v-if="c.cached" class="stype">缓存</span>
      </li>
      <li v-if="!tgRows.length" class="sempty">这次没有查到频道。</li>
    </ul>

    <ul v-else-if="srcTab === 'book'" class="srclist">
      <li>
        <span class="sdot" :class="{ off: totalSources > 0 && answered === 0 }" />
        <b class="sname">书源</b>
        <span class="stype">
          这轮回了 {{ answered }} / 共 {{ totalSources }}
          <template v-if="poolSources > totalSources"> · 库里 {{ poolSources }}</template>
        </span>
        <RouterLink to="/sources" class="lnk sgo" @click="srcOpen = false">去管理</RouterLink>
      </li>
    </ul>

    <ul v-else class="srclist">
      <li v-for="g in srcTabRows" :key="g.key">
        <span class="sdot" :class="{ off: !g.ok }" />
        <b class="sname">{{ g.label }}</b>
        <span v-if="g.names.length > 1" class="stype">{{ g.names.length }} 条线路</span>
        <span class="stype">{{ srcTypeLabel(g.type) }}</span>
        <span v-if="g.ok" class="scount num">{{ g.count }} 条</span>
        <span v-else class="sbad" :title="g.error || '无响应'">{{ shortErr(g.error) }}</span>
        <span v-if="!g.ok && g.fails > 1" class="sfails num">连续失败 {{ g.fails }} 次</span>
        <button class="sdisable" type="button" :title="`停用后不再查这几条（可去来源页恢复）`" @click="disableSourceGroup(g)">
          停用
        </button>
      </li>
      <li v-if="!srcTabRows.length" class="sempty">这一类这次没有启用的源。</li>
    </ul>

    <template #footer>
      <RouterLink :to="srcFoot.to" class="lnk ftlink" @click="srcOpen = false">{{ srcFoot.label }}</RouterLink>
    </template>
  </AppDialog>

  <p v-if="mediaErr" class="warnline">影音源出问题了：{{ mediaErr }}（书籍结果不受影响）</p>
  <p v-if="mediaTimedOut" class="warnline">
    影音源超时，这次只有书源结果。
  </p>
  <!-- 盘搜超时会整腿缺席：不说一句，用户会以为盘搜就这点东西 -->
  <p v-if="panTimedOut" class="warnline">
    盘搜这次没赶上，网盘链接可能不全。
    <button type="button" class="warnretry" @click="run()">整轮重搜</button>
  </p>

  <div v-if="dlMsg" class="dlmsg">
    <span>{{ dlMsg }}</span>
    <RouterLink v-if="dlJobId" to="/tasks" class="dlmsg-link">去任务中心查看</RouterLink>
    <button class="dlmsg-x" type="button" @click="dlMsg = ''">✕</button>
  </div>

  <!-- 还没回来任何一条：给块会动的，别空着 -->
  <SearchingBlock v-if="kindsBlock" label="正在搜书、影、音" :note="searchNote" :rows="3" />

  <section v-else-if="status === 'error' && !rows.length" class="state error">
    <p>{{ error }}</p>
    <AppButton size="sm" @click="run()">重试</AppButton>
  </section>

  <section v-else-if="notice && !rows.length" class="state empty">
    <h2>引擎就绪，还差来源</h2>
    <p>{{ notice }}</p>
  </section>

  <!-- 结果已经出来一部分、但还在查：在列表顶上一直挂着，不用往下翻才知道没查完 -->
  <div v-if="status === 'loading' && rows.length" class="livebar">
    <span class="spin" aria-hidden="true" />
    <span>正在搜书、影、音…</span>
    <span class="livebar-n num">{{ searchNote }}</span>
  </div>

  <!-- 同名同资源聚成一张卡：频道、盘搜、采集站来的链接都收进「全部链接」 -->
  <div v-if="rows.length" class="list">
    <article v-for="r in visibleRows" :key="r.key" class="row" :class="catOf(r)">
      <div
        class="cover"
        role="button"
        tabindex="0"
        :aria-label="`打开 ${rowTitle(r)} 的详情`"
        @click="openRowDetail(r)"
        @keydown.enter="openRowDetail(r)"
      >
        <img
          v-if="(r.type === 'media' ? r.item?.poster : r.book?.cover) && !broken.has(r.key)"
          :src="imgUrl((r.type === 'media' ? r.item?.poster : r.book?.cover) || '')"
          :alt="rowTitle(r)"
          loading="lazy"
          @error="markBroken(r.key)"
        />
        <span v-else class="cover-ph">{{ rowTitle(r).slice(0, 4) }}</span>
      </div>

      <div
        class="meta"
        role="button"
        tabindex="0"
        @click="openRowDetail(r)"
        @keydown.enter="openRowDetail(r)"
      >
        <h3 class="t">
          {{ rowTitle(r) }}
          <span class="badge" :class="badgeOf(r).cls">{{ badgeOf(r).text }}</span>
          <span v-if="r.books.length + r.items.length > 1" class="count num">
            {{ r.books.length + r.items.length }} 个条目
          </span>
          <span v-if="r.item?.year" class="count num">{{ r.item.year }}</span>
          <span v-if="r.item?.rating" class="score num">★ {{ r.item.rating.toFixed(1) }}</span>
        </h3>

        <p class="sub">
          <template v-if="r.type === 'media'">
            {{ r.item?.sub || (rowType(r) === 'music' ? '歌曲 / 专辑' : '影视作品') }}
          </template>
          <template v-else>
            {{ r.book?.author || (isDriveOnly(r) ? '网盘资源' : '作者未知') }}
          </template>
        </p>
        <p v-if="tidyIntro(r.type === 'media' ? r.item?.overview : r.book?.intro)" class="intro">
          {{ tidyIntro(r.type === 'media' ? r.item?.overview : r.book?.intro) }}
        </p>

        <div class="tags">
          <span v-if="r.items.some(mediaLive)" class="tag live">
            ▶ 在线{{ rowType(r) === 'music' ? '听' : '看' }}
          </span>
          <!-- 有几个盘写几个，超过三个折叠：标签墙在手机上会把按钮挤下去 -->
          <span
            v-for="d in driveSummary(r).slice(0, 3)"
            :key="d.key"
            class="tag drive"
            :class="{ hold: !d.transferable }"
            :title="d.transferable ? `${d.label}可以直接转存` : `${d.label}没接转存，复制链接自己保存`"
          >
            {{ d.label }}<template v-if="d.n > 1"> {{ d.n }}</template>
          </span>
          <span
            v-if="driveSummary(r).length > 3"
            class="tag drive"
            :title="driveSummary(r).slice(3).map((d) => d.label).join('、')"
          >
            +{{ driveSummary(r).length - 3 }} 个盘
          </span>
          <span v-if="linkCount(r) > 3" class="tag">共 {{ linkCount(r) }} 条链接</span>
          <span v-if="originOf(r).head" class="tag src" :title="originOf(r).title">
            来源 {{ originOf(r).head }}<template v-if="originOf(r).more"> +{{ originOf(r).more }}</template>
          </span>
          <span v-if="r.items.some(mediaDownload)" class="tag down">可下载</span>
          <span v-if="!linkCount(r) && r.books.some((b) => !canRead(b))" class="tag off">只能保存</span>
        </div>
      </div>

      <div class="acts">
        <template v-if="isBookRow(r)">
          <AppButton
            v-if="shelfBook(r)"
            size="sm"
            :disabled="!shelfCan(r)"
            :title="shelfCan(r) ? '加入书架' : shelfBusy ? '正在加入另一本，稍等一下' : '已在书架'"
            @click="addShelfRow(r)"
          >
            {{ shelfText(r) }}
          </AppButton>
          <AppButton
            v-if="readBook(r)"
            variant="primary"
            size="sm"
            :disabled="dlBusy === readBook(r)?.key"
            @click="openReadRow(r)"
          >
            在线阅读
          </AppButton>
          <AppButton
            v-if="readBook(r)"
            size="sm"
            :disabled="dlBusy === readBook(r)?.key"
            title="导出 TXT / EPUB 后下载"
            @click="downloadRow(r)"
          >
            下载
          </AppButton>
        </template>

        <template v-else-if="r.item">
          <AppButton
            variant="primary"
            size="sm"
            class="go"
            :disabled="!mediaLive(r.item)"
            :title="mediaLive(r.item) ? '' : '这部还没有在线线路，先转存或下载'"
            @click="listenRow(r)"
          >
            {{ rowType(r) === 'music' ? '在线听' : '在线看' }}
          </AppButton>
          <AppButton
            size="sm"
            :disabled="!mediaDownload(r.item)"
            :title="mediaDownload(r.item) ? '去详情页选线路和集数下载' : '这部没有可下载的线路'"
            @click="downloadMediaRow(r)"
          >
            下载
          </AppButton>
        </template>

        <AppButton
          v-if="anyTransferable(r)"
          size="sm"
          title="转存这张卡里的网盘分享"
          @click="transferCluster(r)"
        >
          转存
        </AppButton>
        <AppButton
          v-else-if="linkCount(r)"
          size="sm"
          title="复制链接和提取码，自己保存"
          @click="copyClusterLink(r)"
        >
          复制链接
        </AppButton>
        <AppButton
          v-if="linkCount(r) > 1"
          size="sm"
          :title="`${linkCount(r)} 条链接，来自不同网盘与频道`"
          @click="openResources(r)"
        >
          全部链接
        </AppButton>
        <AppButton size="sm" @click="openRowDetail(r)">详情</AppButton>
      </div>
    </article>

    <div v-if="hasMoreRows" class="more-rows">
      <AppButton size="sm" @click="showMoreRows">
        再看 {{ Math.min(60, displayRows.length - renderLimit) }} 条（已显示 {{ visibleRows.length }} /
        {{ displayRows.length }}）
      </AppButton>
    </div>
  </div>

  <section v-else-if="status === 'done'" class="state empty">
    <template v-if="filtered">
      <h2>这个筛选下没有结果</h2>
      <p>
        这次一共搜到 {{ totalOf('book') }} 本书、{{ totalOf('video') }} 部影视、{{
          totalOf('music')
        }}
        首音乐，换个分类或筛选就有了。
      </p>
      <AppButton size="sm" @click="resetFilters">清除筛选</AppButton>
    </template>
    <template v-else>
      <h2>没有找到「{{ q }}」</h2>
      <p v-if="totalSources && answered === 0 && failed >= totalSources">
        这批书源都没响应，换个时间再试，或补几条新书源。
      </p>
      <p v-else>换个关键词，或者少写几个字再试。</p>
      <p v-if="failedMediaSources.length" class="muted">
        {{ failedMediaSources.length }} 个影音源没响应，点右上角「源状态」看原因。
      </p>
      <p class="muted"><RouterLink to="/sources" class="lnk">去「来源」补几条书源 / 影视源</RouterLink></p>
    </template>
  </section>

  <DownloadDialog
    v-if="downloadFor"
    :title="downloadFor.title"
    @close="downloadFor = null"
    @pick="pickFormat"
  />

  <TransferDialog
    v-if="transferBox"
    :title="transferBox.title"
    :share-url="transferBox.shareUrl"
    :passcode="transferBox.passcode"
    :offers="transferBox.offers"
    @close="transferBox = null"
  />

  <!-- 一张卡的全部链接：按网盘分组，每条标出来自哪个频道 / 盘搜，可单独复制或转存 -->
  <AppDialog
    v-if="resOpen"
    :title="rowTitle(resOpen)"
    :subtitle="`${resLinks.length} 条链接 · ${resGroups.length} 种网盘`"
    :width="660"
    @close="resOpen = null"
  >
    <div v-if="resGroups.length > 1" class="ltabs" role="tablist" aria-label="按网盘筛选">
      <button
        type="button"
        role="tab"
        class="ltab"
        :class="{ active: resTab === 'all' }"
        :aria-selected="resTab === 'all'"
        @click="resTab = 'all'"
      >
        全部<span class="num">{{ resLinks.length }}</span>
      </button>
      <button
        v-for="g in resGroups"
        :key="g.key"
        type="button"
        role="tab"
        class="ltab"
        :class="{ active: resTab === g.key }"
        :aria-selected="resTab === g.key"
        @click="resTab = g.key"
      >
        {{ g.label }}<span class="num">{{ g.links.length }}</span>
      </button>
    </div>
    <div class="lgroups">
      <section v-for="g in resTabGroups" :key="g.key" class="lgroup">
        <header class="lgroup-head">
          <b>{{ g.label }}</b>
          <span class="num">{{ g.links.length }} 条</span>
        </header>
        <ul class="llinks">
          <li v-for="l in g.links" :key="l.url">
            <div class="lmeta">
              <span class="lsrc">{{ l.sources.join('、') || '手动导入' }}</span>
              <span v-if="l.passcode" class="lcode">提取码 <b>{{ l.passcode }}</b></span>
              <span class="lstate" :class="{ hold: !l.transferable }">
                {{ l.transferable ? '可转存' : '需自己保存' }}
              </span>
            </div>
            <p class="lurl" :title="l.url">{{ l.url }}</p>
            <div class="lacts">
              <button type="button" class="lbtn" @click="copyShare(l.url, l.passcode)">复制链接</button>
              <a class="lbtn ghost" :href="l.url" target="_blank" rel="noreferrer">打开</a>
              <button v-if="l.transferable" type="button" class="lbtn" @click="transferLink(l)">转存这条</button>
            </div>
          </li>
        </ul>
      </section>
    </div>
    <template #footer>
      <button type="button" class="lnk ftlink" @click="resOpen && transferCluster(resOpen)">全部转存</button>
    </template>
  </AppDialog>
</template>

<style scoped>
/* ---------- 头部 ---------- */

.hero {
  padding-top: 16vh;
  max-width: 760px;
}

.hero.compact {
  padding-top: var(--sp-4);
}

.hero.compact h1 {
  /* 搜完就把大标题收起来：结果要顶到眼前，别让一句话占掉半屏 */
  display: none;
}

.hero.compact .eyebrow {
  margin-bottom: var(--sp-2);
}

.eyebrow {
  display: flex;
  align-items: center;
  gap: 8px;
  margin: 0 0 var(--sp-4);
  font-size: var(--fz-caption);
  letter-spacing: 0.16em;
  color: var(--ink-3);
}

.eyebrow .dot {
  width: 5px;
  height: 5px;
  border-radius: 50%;
  background: var(--accent);
  flex: none;
}

.hero h1 {
  margin: 0 0 var(--sp-3);
  font-family: var(--font-serif);
  font-size: var(--fz-display);
  font-weight: 600;
  letter-spacing: 0.02em;
  line-height: 1.25;
}

.lead {
  margin: 0 0 var(--sp-6);
  color: var(--ink-2);
  max-width: 600px;
  line-height: 1.75;
}

.searchbar {
  position: relative;
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  margin-bottom: var(--sp-4);
}

.searchbar input {
  flex: 1;
  height: 46px;
  padding: 0 34px 0 38px;
  font-size: var(--fz-body);
  color: var(--ink);
  background: var(--surface);
  border: 1px solid var(--line);
  border-radius: var(--r-6);
  transition: border-color 120ms ease;
}

.searchbar input:focus {
  border-color: var(--accent);
  outline: none;
}

.searchbar input::placeholder {
  color: var(--ink-3);
}

.mag {
  position: absolute;
  left: 13px;
  width: 16px;
  height: 16px;
  fill: none;
  stroke: var(--ink-3);
  stroke-width: 1.7;
  stroke-linecap: round;
  pointer-events: none;
}

.clr {
  position: absolute;
  right: 108px;
  width: 20px;
  height: 20px;
  border: 0;
  background: none;
  color: var(--ink-3);
  font-size: 12px;
  cursor: pointer;
}

.clr:hover {
  color: var(--ink);
}

/* ---------- 关键词 chips ---------- */

.chips {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
  margin-bottom: var(--sp-3);
}

.chips:last-of-type {
  margin-bottom: var(--sp-6);
}

.chips-label {
  font-size: var(--fz-caption);
  color: var(--ink-3);
  margin-right: 2px;
}

.chip {
  padding: 4px 11px;
  border: 1px solid var(--line);
  border-radius: 999px;
  background: var(--surface);
  color: var(--ink-2);
  font-family: inherit;
  font-size: var(--fz-caption);
  cursor: pointer;
}

.chip:hover {
  border-color: var(--ink-3);
  color: var(--ink);
}

.hist {
  display: inline-flex;
  align-items: center;
  border: 1px solid var(--line);
  border-radius: 999px;
  background: var(--surface);
  overflow: hidden;
}

.hist-word {
  border: 0;
  background: none;
  padding: 4px 2px 4px 11px;
  font-family: inherit;
  font-size: var(--fz-caption);
  color: var(--ink-2);
  cursor: pointer;
  max-width: 160px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.hist-x {
  border: 0;
  background: none;
  padding: 4px 8px 4px 4px;
  color: var(--ink-3);
  font-size: 10px;
  cursor: pointer;
}

.hist-x:hover {
  color: var(--warn);
}

.hist-clear {
  border: 0;
  background: none;
  color: var(--ink-3);
  font-family: inherit;
  font-size: var(--fz-caption);
  cursor: pointer;
  text-decoration: underline;
}

/* ---------- 空闲时的三步说明 ---------- */

.steps {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: var(--sp-4);
  margin: var(--sp-8) 0 0;
  padding: var(--sp-5) 0 0;
  border-top: 1px solid var(--line);
  list-style: none;
}

.step-no {
  font-size: var(--fz-caption);
  color: var(--accent);
  letter-spacing: 0.1em;
}

.step-t {
  margin: 6px 0 4px;
  font-family: var(--font-serif);
  font-size: var(--fz-body);
  font-weight: 600;
}

.step-d {
  margin: 0;
  font-size: var(--fz-caption);
  color: var(--ink-3);
  line-height: 1.7;
}

/* ---------- 工具栏（滚动时钉住） ---------- */

.toolbar {
  position: sticky;
  top: var(--nav-h);
  z-index: 6;
  display: flex;
  align-items: center;
  gap: var(--sp-3);
  flex-wrap: wrap;
  padding: 10px 0;
  margin-bottom: var(--sp-2);
  background: var(--bg);
  border-bottom: 1px solid var(--line);
}

.seg {
  display: inline-flex;
  padding: 3px;
  background: var(--surface-2);
  border: 1px solid var(--line);
  border-radius: 999px;
}

.segbtn {
  display: inline-flex;
  align-items: baseline;
  gap: 5px;
  padding: 5px 12px;
  border: 0;
  border-radius: 999px;
  background: none;
  color: var(--ink-2);
  font-family: inherit;
  font-size: var(--fz-body-s);
  cursor: pointer;
  transition:
    background 120ms ease,
    color 120ms ease;
}

.segbtn:hover {
  color: var(--ink);
}

.segbtn.active {
  background: var(--surface);
  color: var(--ink);
  font-weight: 600;
  box-shadow: 0 1px 2px rgba(0, 0, 0, 0.06);
}

.segbtn .num {
  font-size: 11px;
  color: var(--ink-3);
}

.segbtn.active .num {
  color: var(--accent);
}

.vsep {
  width: 1px;
  height: 20px;
  background: var(--line);
}

.filters {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
}

.flabel {
  font-size: var(--fz-caption);
  color: var(--ink-3);
}

/* 严格模式开关：跟筛选胶囊同一套尺寸，但用方框勾选表达「这是个开关」 */
.strictchip {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  padding: 3px 10px 3px 6px;
  border: 1px solid var(--line);
  border-radius: 999px;
  background: var(--surface);
  color: var(--ink-3);
  font-family: inherit;
  font-size: var(--fz-caption);
  cursor: pointer;
  white-space: nowrap;
}
.strictchip:hover {
  border-color: var(--ink-3);
  color: var(--ink-2);
}
.strictchip .tick {
  display: inline-grid;
  place-items: center;
  width: 14px;
  height: 14px;
  border: 1px solid var(--line);
  border-radius: 4px;
  font-size: 10px;
  line-height: 1;
  background: var(--surface);
}
.strictchip.active {
  border-color: var(--accent);
  background: var(--accent-soft);
  color: var(--accent);
}
.strictchip.active .tick {
  border-color: var(--accent);
  background: var(--accent);
  color: #fff;
}

/* 窄屏：工具栏本来就是 wrap 的，这里只把「右侧一组」也允许换行，
   否则「源 1/4 正常」会被挤成竖排两个字 */
@media (max-width: 640px) {
  .tright {
    flex-wrap: wrap;
    gap: 6px;
    margin-left: 0;
    width: 100%;
  }
  .toolbar {
    gap: 8px;
  }
}

.fchip {
  display: inline-flex;
  align-items: baseline;
  gap: 4px;
  padding: 3px 10px;
  border: 1px solid var(--line);
  border-radius: 999px;
  background: var(--surface);
  color: var(--ink-2);
  font-family: inherit;
  font-size: var(--fz-caption);
  cursor: pointer;
}

.fchip:hover {
  border-color: var(--ink-3);
}

.fchip.active {
  border-color: var(--accent);
  background: var(--accent-soft);
  color: var(--accent);
}

.fchip.off {
  opacity: 0.45;
  cursor: default;
}

.fchip .num {
  font-size: 11px;
  opacity: 0.75;
}

.tright {
  display: flex;
  align-items: center;
  gap: 10px;
  margin-left: auto;
}

.health {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  padding: 3px 9px;
  border: 1px solid var(--line);
  border-radius: 999px;
  background: var(--surface);
  color: var(--ink-2);
  font-family: inherit;
  font-size: var(--fz-caption);
  white-space: nowrap;
  cursor: pointer;
}

.health b {
  font-weight: 600;
  color: var(--ok, var(--accent));
}

.health.bad b {
  color: var(--warn);
}

.working {
  display: inline-flex;
  gap: 3px;
}

.working i {
  width: 4px;
  height: 4px;
  border-radius: 50%;
  background: var(--accent);
  animation: bob 1.1s infinite;
}

.working i:nth-child(2) {
  animation-delay: 0.16s;
}

.working i:nth-child(3) {
  animation-delay: 0.32s;
}

@keyframes bob {
  0%,
  100% {
    opacity: 0.25;
    transform: translateY(0);
  }
  50% {
    opacity: 1;
    transform: translateY(-3px);
  }
}

/* ---------- 源状态弹窗内的清单 ---------- */

/* 按来源类型分 tab：影视采集 / 音乐接口 / 盘搜 / 书源 / 频道 */
.stabs {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  margin-bottom: 12px;
}

.stab {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  padding: 5px 12px;
  border: 1px solid var(--line);
  border-radius: 999px;
  background: var(--surface-2);
  color: var(--ink-3);
  font-family: inherit;
  font-size: var(--fz-caption);
  cursor: pointer;
}

.stab:hover {
  color: var(--ink);
}

.stab.active {
  background: var(--accent);
  border-color: var(--accent);
  color: #fff;
}

.stab .num {
  font-size: 11px;
  opacity: 0.75;
}

.sempty {
  color: var(--ink-3);
  justify-content: flex-start;
}

.sgo {
  margin-left: auto;
  font-size: var(--fz-caption);
}

.kchip {
  padding: 1px 7px;
  border-radius: 99px;
  background: var(--surface-2, #f3f1ec);
  color: var(--ink-2);
  font-size: 11px;
  line-height: 1.6;
}

.kinds {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  margin: 0 0 10px;
}

/* 弹窗底部只有一条链接：推到右边，别贴在左上角 */
.ftlink {
  margin-left: auto;
}

.srclist {
  list-style: none;
  margin: 0;
  padding: 0;
  display: grid;
  gap: 5px;
}

.srclist li {
  display: flex;
  align-items: center;
  gap: 7px;
  font-size: var(--fz-caption);
  color: var(--ink-2);
}

.sdot {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: var(--ok, var(--accent));
  flex: none;
}

.sdot.off {
  background: var(--warn);
}

.sbad {
  color: var(--warn);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  min-width: 0;
}

.sname {
  flex: none;
  max-width: 40%;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--ink);
}

.stype {
  padding: 0 5px;
  border-radius: var(--r-6);
  background: var(--surface-2);
  color: var(--ink-3);
  font-size: 11px;
  line-height: 17px;
  flex: none;
  white-space: nowrap;
}

.scount {
  color: var(--ink-2);
  flex: none;
}

/* 结果边出边显示时，列表顶上这条一直在，提示还没查完 */
.livebar {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 7px 12px;
  margin-bottom: 10px;
  font-size: var(--fz-caption);
  color: var(--ink-2);
  background: var(--accent-soft);
  border-radius: var(--r-6);
}

.livebar-n {
  margin-left: auto;
  color: var(--ink-3);
}

.spin {
  width: 12px;
  height: 12px;
  flex: none;
  border: 2px solid var(--accent-soft);
  border-top-color: var(--accent);
  border-radius: 50%;
  animation: spin 0.9s linear infinite;
}

@keyframes spin {
  to {
    transform: rotate(360deg);
  }
}

@media (prefers-reduced-motion: reduce) {
  .spin {
    animation: none;
  }
}

.warnline {
  margin: 0 0 var(--sp-3);
  padding: 9px 12px;
  font-size: var(--fz-caption);
  color: var(--warn);
  /* 跟着 --warn-soft 走，暗色模式下不再是亮色底 */
  background: var(--warn-soft);
  border-radius: var(--r-6);
}

/* ---------- 下载回执 ---------- */

.dlmsg {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  flex-wrap: wrap;
  padding: 9px 12px;
  margin-bottom: var(--sp-3);
  font-size: var(--fz-caption);
  color: var(--ink-2);
  background: var(--accent-soft);
  border-radius: var(--r-6);
}

.dlmsg-link {
  color: var(--accent);
}

.dlmsg-x {
  margin-left: auto;
  border: 0;
  background: none;
  color: var(--ink-3);
  cursor: pointer;
}

/* ---------- 结果行 ---------- */

.list {
  display: flex;
  flex-direction: column;
  gap: 10px;
  padding-bottom: var(--sp-10);
}

/* 分批渲染的「再看 N 条」：列表长了也不会一次铺满 DOM */
.more-rows {
  display: flex;
  justify-content: center;
  padding: var(--sp-4) 0 var(--sp-2);
}

.row {
  display: grid;
  grid-template-columns: auto minmax(0, 1fr) auto;
  gap: var(--sp-4);
  padding: 12px;
  background: var(--surface);
  border: 1px solid var(--line);
  border-left-width: 3px;
  border-radius: var(--r-8);
  transition: border-color 120ms ease;
}

/* 三种内容各一条左边色带 + 不同的封面形状：扫一眼就知道这条是书还是片子 */
.row.book {
  border-left-color: var(--accent);
}

.row.video {
  border-left-color: #3b6ea8;
}

.row.music {
  border-left-color: #b07b4c;
}

.row:hover {
  border-color: var(--ink-3);
}

.cover {
  height: 84px;
  border-radius: var(--r-6);
  overflow: hidden;
  background: var(--surface-2);
  border: 1px solid var(--line-2);
  cursor: pointer;
  flex: none;
}

/* 键盘可达（role=button）：焦点可见，但不占布局 */
.cover:focus-visible,
.meta:focus-visible {
  outline: 2px solid var(--accent);
  outline-offset: 2px;
  border-radius: var(--r-6);
}

/* 书是竖版（2:3），影视是横幅（16:9），音乐是正方 */
.row.book .cover {
  width: 62px;
  height: 84px;
}

.row.video .cover {
  width: 104px;
  height: 62px;
}

.row.music .cover {
  width: 66px;
  height: 66px;
}

.cover img {
  width: 100%;
  height: 100%;
  object-fit: cover;
  display: block;
}

.cover-ph {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 100%;
  height: 100%;
  padding: 4px;
  text-align: center;
  font-family: var(--font-serif);
  font-size: var(--fz-caption);
  color: #fff;
  letter-spacing: 0.06em;
  background: linear-gradient(150deg, #22303a, #5d7a74);
}

.row.music .cover-ph {
  background: linear-gradient(150deg, #5b3f36, #c69a86);
}

.meta {
  min-width: 0;
  cursor: pointer;
}

.t {
  display: flex;
  align-items: baseline;
  gap: 6px;
  flex-wrap: wrap;
  margin: 0 0 3px;
  font-family: var(--font-serif);
  font-size: var(--fz-h3);
  font-weight: 600;
  letter-spacing: 0.02em;
}

.badge,
.count {
  font-family: var(--font-sans);
  font-size: 11px;
  font-weight: 400;
  color: var(--ink-2);
  border: 1px solid var(--line);
  border-radius: var(--r-6);
  padding: 0 5px;
  line-height: 17px;
}

/* 类型标签带底色：书绿、影视蓝、音乐棕，比灰字好找 */
.badge.b-book {
  color: var(--accent);
  background: var(--accent-soft);
  border-color: transparent;
}

.badge.b-video {
  color: #3b6ea8;
  background: #eef4fb;
  border-color: transparent;
}

.badge.b-music {
  color: #8a5a3b;
  background: #fbf1e9;
  border-color: transparent;
}

/* 网盘资源：只有链接没有正文，用中性的灰，不冒充「书」 */
.badge.b-drive {
  color: var(--ink-2);
  background: var(--surface-2, #f3f1ec);
  border-color: transparent;
}

.score {
  font-family: var(--font-sans);
  font-size: 12px;
  color: #9a7b1f;
}

.sub {
  margin: 0 0 3px;
  font-size: var(--fz-body-s);
  color: var(--ink-2);
}

.intro {
  margin: 0 0 6px;
  font-size: var(--fz-body-s);
  color: var(--ink-3);
  line-height: 1.6;
  display: -webkit-box;
  -webkit-line-clamp: 2;
  -webkit-box-orient: vertical;
  overflow: hidden;
}

.tags {
  display: flex;
  gap: 5px;
  flex-wrap: wrap;
  font-size: var(--fz-caption);
}

.tag {
  padding: 1px 7px;
  border: 1px solid var(--line);
  border-radius: var(--r-6);
  color: var(--ink-3);
  line-height: 1.7;
}

.tag.live {
  border-color: transparent;
  color: var(--accent);
  background: var(--accent-soft);
}

.tag.drive {
  border-color: transparent;
  color: #3b5b7e;
  background: #f2f6fb;
}

.tag.down {
  border-color: transparent;
  color: var(--warn);
  background: #fbf3ee;
}

.tag.off {
  border-style: dashed;
}

/* 这个盘没接转存：实心标签会让人以为点了就能存，改成虚线 + 灰字 */
.tag.drive.hold {
  color: var(--ink-3);
  background: var(--surface-2);
  border: 1px dashed var(--line);
}

/* 「来自 @频道」用与网盘不同的色，一眼分得清「哪来的」和「存在哪」 */
.tag.src {
  border-color: transparent;
  color: #5b4a86;
  background: #f4f1fb;
  /* 采集站名字偶尔很长（带广告词），标签里截断，完整名字放 title */
  max-width: 180px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  vertical-align: bottom;
}

.acts {
  display: flex;
  align-items: center;
  justify-content: flex-end;
  gap: 6px;
  flex-wrap: wrap;
  max-width: 390px;
}

/* ---------- 同名卡：网盘分类、弱命中、链接弹窗 ---------- */

/* 纯网盘卡：左边灰带，不冒充书也不冒充影视 */
.row.drive {
  border-left-color: #8c8c86;
}

.row.drive .cover {
  width: 62px;
  height: 84px;
}

.row.drive .cover-ph {
  background: linear-gradient(150deg, #3a3d42, #8b8f93);
}

/* 弱命中折叠条：默认不铺一屏不相关的书 */
.weakbar {
  margin-bottom: 2px;
}

.weakbar button {
  display: flex;
  align-items: baseline;
  gap: 10px;
  width: 100%;
  padding: 9px 12px;
  border: 1px dashed var(--line);
  border-radius: var(--r-6);
  background: var(--surface);
  color: var(--ink-2);
  font-family: inherit;
  font-size: var(--fz-caption);
  text-align: left;
  cursor: pointer;
}

.weakbar button:hover {
  border-color: var(--ink-3);
  color: var(--ink);
}

.weakbar b {
  flex: none;
  font-weight: 600;
}

.weakbar span {
  color: var(--ink-3);
}

/* 窄屏的筛选开关：桌面上不需要，直接藏起来 */
.fbtn {
  display: none;
  align-items: center;
  gap: 5px;
  padding: 4px 11px;
  border: 1px solid var(--line);
  border-radius: 999px;
  background: var(--surface);
  color: var(--ink-2);
  font-family: inherit;
  font-size: var(--fz-caption);
  cursor: pointer;
}

.fbtn .fcaret {
  color: var(--ink-3);
  font-size: 10px;
}

.sfails {
  color: var(--ink-3);
  flex: none;
  font-size: 11px;
}

.sdisable {
  margin-left: auto;
  padding: 1px 8px;
  border: 1px solid var(--line);
  border-radius: 99px;
  background: var(--surface);
  color: var(--ink-3);
  font-family: inherit;
  font-size: 11px;
  cursor: pointer;
  flex: none;
}

.sdisable:hover {
  border-color: var(--warn);
  color: var(--warn);
}

.warnretry {
  margin-left: 8px;
  padding: 0;
  border: 0;
  background: none;
  color: var(--warn);
  font-family: inherit;
  font-size: inherit;
  text-decoration: underline;
  cursor: pointer;
}

/* 链接弹窗：先按网盘切 tab，再列这一家的链接 */
.ltabs {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  margin-bottom: 14px;
}

.ltab {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  padding: 5px 12px;
  border: 1px solid var(--line);
  border-radius: 999px;
  background: var(--surface-2);
  color: var(--ink-3);
  font-family: inherit;
  font-size: var(--fz-caption);
  cursor: pointer;
}

.ltab:hover {
  color: var(--ink);
}

.ltab.active {
  background: var(--accent);
  border-color: var(--accent);
  color: #fff;
}

.ltab .num {
  font-size: 11px;
  opacity: 0.75;
}

.lgroups {
  display: flex;
  flex-direction: column;
  gap: 14px;
}

.lgroup-head {
  display: flex;
  align-items: baseline;
  gap: 8px;
  margin-bottom: 6px;
  font-size: var(--fz-body-s);
}

.lgroup-head b {
  font-family: var(--font-serif);
}

.lgroup-head .num {
  font-size: 11px;
  color: var(--ink-3);
}

.llinks {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.llinks li {
  padding: 9px 11px;
  border: 1px solid var(--line-2);
  border-radius: var(--r-6);
  background: var(--surface-2);
}

.lmeta {
  display: flex;
  align-items: center;
  gap: 10px;
  flex-wrap: wrap;
  font-size: var(--fz-caption);
  color: var(--ink-3);
}

.lsrc {
  color: var(--drive);
  background: var(--drive-soft);
  border-radius: var(--r-6);
  padding: 0 6px;
  line-height: 18px;
}

.lcode b {
  color: var(--ink);
  letter-spacing: 0.08em;
}

.lstate {
  margin-left: auto;
  color: var(--accent);
}

.lstate.hold {
  color: var(--ink-3);
}

.lurl {
  margin: 5px 0 7px;
  font-family: var(--font-mono, ui-monospace, monospace);
  font-size: 11.5px;
  color: var(--ink-2);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.lacts {
  display: flex;
  gap: 6px;
}

.lbtn {
  padding: 4px 10px;
  border: 1px solid var(--accent);
  border-radius: 6px;
  background: var(--accent);
  color: #fff;
  font-family: inherit;
  font-size: var(--fz-caption);
  cursor: pointer;
  text-decoration: none;
  line-height: 1.6;
}

.lbtn.ghost {
  border-color: var(--line);
  background: var(--surface);
  color: var(--ink-2);
}

button.ftlink {
  border: 0;
  background: none;
  font-family: inherit;
  font-size: var(--fz-body-s);
  cursor: pointer;
  padding: 0;
}

@media (max-width: 760px) {
  .fbtn {
    display: inline-flex;
  }

  .filters {
    display: none;
    width: 100%;
  }

  .filters.open {
    display: flex;
  }

  .row.drive .cover {
    width: 54px;
    height: 74px;
  }

  .weakbar button {
    flex-direction: column;
    gap: 2px;
  }
}


.state {
  padding: var(--sp-8) 0;
}

.state h2 {
  margin: 0 0 var(--sp-2);
  font-family: var(--font-serif);
  font-size: var(--fz-h2);
}

.state p {
  margin: 0 0 var(--sp-3);
  color: var(--ink-2);
}

.state.error {
  color: var(--warn);
}

.muted {
  color: var(--ink-3);
  font-size: var(--fz-caption);
}

.lnk {
  color: var(--accent);
  text-decoration: underline;
}

.still {
  margin: 0 0 var(--sp-6);
  font-size: var(--fz-caption);
  color: var(--ink-3);
}

/* ---------- 窄屏：按钮挪到海报右边一块，卡片变两行 ---------- */

@media (max-width: 760px) {
  .hero {
    max-width: none;
  }

  .steps {
    grid-template-columns: 1fr;
    gap: var(--sp-2);
  }

  .toolbar {
    position: static;
    gap: 8px;
  }

  .vsep {
    display: none;
  }

  .tright {
    width: 100%;
    margin-left: 0;
    justify-content: space-between;
  }

  .row {
    grid-template-columns: auto minmax(0, 1fr);
    row-gap: 10px;
  }

  .row.book .cover {
    width: 54px;
    height: 74px;
  }

  .row.video .cover {
    width: 92px;
    height: 55px;
  }

  .row.music .cover {
    width: 58px;
    height: 58px;
  }

  .acts {
    grid-column: 1 / -1;
    max-width: none;
    justify-content: flex-start;
  }

  .clr {
    right: 92px;
  }
}
</style>