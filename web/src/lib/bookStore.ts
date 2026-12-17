// 详情页要的数据在搜索那次响应里全都有（来源、网盘链接、简介、封面），
// 但搜索结果本身是 SSE 流出来的，没有落库、也没有接口按 key 回查。
// 所以搜完顺手把书塞进 localStorage，详情页按 key 取——刷新、从别的页面点进来都还在。
import type { SearchBook } from '../api/client'
import { migrateLegacy, userKey } from './userKey'

const KEY = 'bs.books'
const MAX_BOOKS = 300

type BookMap = Record<string, SearchBook & { savedAt?: number }>

/** 换账号后不应该还能点开别人搜过的书 */
function storeKey() {
  migrateLegacy(KEY)
  return userKey(KEY)
}

function readMap(): BookMap {
  try {
    const raw = localStorage.getItem(storeKey())
    if (!raw) return {}
    const m = JSON.parse(raw)
    return m && typeof m === 'object' ? (m as BookMap) : {}
  } catch {
    return {}
  }
}

function writeMap(m: BookMap) {
  try {
    localStorage.setItem(storeKey(), JSON.stringify(m))
  } catch {
    /* 配额满了就算了，详情页会提示重搜 */
  }
}

export function cacheBooks(list: SearchBook[]): void {
  if (!list.length) return
  const m = readMap()
  for (const b of list) {
    if (!b?.key) continue
    const prev = m[b.key]
    const next: SearchBook & { savedAt?: number } = { ...b, savedAt: Date.now() }
    if (prev) {
      // 同一本书会分几批到：来源列表和网盘链接要并起来，不能后一批盖掉前一批
      const srcSeen = new Set((prev.sources ?? []).map((s) => `${s.sourceName}|${s.latestChapter ?? ''}`))
      const sources = [...(prev.sources ?? [])]
      for (const s of b.sources ?? []) {
        const k = `${s.sourceName}|${s.latestChapter ?? ''}`
        if (!srcSeen.has(k)) {
          sources.push(s)
          srcSeen.add(k)
        }
      }
      next.sources = sources
      const offers = [...(prev.offers ?? [])]
      for (const o of b.offers ?? []) {
        if (o?.driveType && o.url && !offers.some((x) => x.driveType === o.driveType)) offers.push(o)
      }
      if (offers.length) next.offers = offers
      if (!next.shareUrl && prev.shareUrl) {
        next.shareUrl = prev.shareUrl
        next.passcode = prev.passcode
        next.shareOrigin = prev.shareOrigin
      }
      if (!next.cover && prev.cover) next.cover = prev.cover
      if (!next.intro && prev.intro) next.intro = prev.intro
    }
    m[b.key] = next
  }
  // 别让 localStorage 无限长：按时间砍到最近 MAX_BOOKS 本
  const keys = Object.keys(m)
  if (keys.length > MAX_BOOKS) {
    keys
      .sort((a, b) => (m[a].savedAt || 0) - (m[b].savedAt || 0))
      .slice(0, keys.length - MAX_BOOKS)
      .forEach((k) => delete m[k])
  }
  writeMap(m)
}

export function getCachedBook(key: string): SearchBook | null {
  if (!key) return null
  return readMap()[key] || null
}
