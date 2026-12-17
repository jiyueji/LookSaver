// 同一本书常在多个书源里都有。阅读器遇到「这一章空白 / 抓不到」时，
// 顺着这份候选表换个源继续读——比让用户退回搜索页重新搜一遍好得多。
//
// 存 localStorage 而不是后端：候选源只是搜索结果的一个侧影，
// 过期了也无所谓，多抓一次 TOC 就能验证；放后端反而要加表、加清理。
//
// 键跟着账号走：两个账号都在追《三体》时，候选源不该互相顶掉。
import { userKey } from './userKey'

export interface AltSource {
  sourceId: number
  sourceName: string
  bookUrl?: string
  latestChapter?: string
}

const PREFIX = 'bs.alts.'
const MAX_ALTS = 8

function keyFor(title: string): string {
  return userKey(PREFIX + norm(title))
}

function norm(s: string): string {
  return s.trim().replace(/\s+/g, '').toLowerCase()
}

export function saveAlts(title: string, list: AltSource[]): void {
  if (!title || !list.length) return
  const usable = list.filter((s) => s.sourceId > 0 && s.bookUrl)
  if (!usable.length) return
  try {
    localStorage.setItem(keyFor(title), JSON.stringify(usable.slice(0, MAX_ALTS)))
  } catch {
    /* 存不进去（隐私模式/配额满）不影响主流程 */
  }
}

export function loadAlts(title: string): AltSource[] {
  if (!title) return []
  try {
    const raw = localStorage.getItem(keyFor(title))
    if (!raw) return []
    const arr = JSON.parse(raw)
    if (!Array.isArray(arr)) return []
    return arr.filter((x: AltSource) => x && x.sourceId > 0 && x.bookUrl)
  } catch {
    return []
  }
}

// 章节标题比对：有的源写「第12章 风起」，有的写「第十二章 风起」，
// 精确匹配失败时退一步按「章节序号」对，序号也没有就放弃。
export function chapterNo(title: string): number {
  const m = title.match(/第\s*(\d+)\s*[章节回话集卷]/)
  return m ? Number(m[1]) : 0
}

export function sameChapter(a: string, b: string): boolean {
  const na = a.replace(/\s+/g, '')
  const nb = b.replace(/\s+/g, '')
  if (na && na === nb) return true
  const x = chapterNo(a)
  return x > 0 && x === chapterNo(b)
}
