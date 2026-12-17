// 本机缓存按账号分家。
//
// 一台电脑上可能登过家里人和自己的账号：阅读进度、搜索历史、最近搜到的书
// 如果共用一个 key，换个人进来会看到别人的记录，甚至把进度写到别人那本书上。
// 所以凡是「本机的、跟人有关的」key 都套一层 .u<id>。
import { getUser } from '../api/client'

export function userKey(base: string): string {
  const id = getUser()?.id
  return `${base}.u${id ?? 'anon'}`
}

/** 老版本没带用户后缀的 key：只读一次，读到就搬到新 key，避免升级后记录全丢 */
export function migrateLegacy(base: string): void {
  const next = userKey(base)
  try {
    if (localStorage.getItem(next) !== null) return
    const old = localStorage.getItem(base)
    if (old === null) return
    localStorage.setItem(next, old)
  } catch {
    /* 隐私模式忽略 */
  }
}
