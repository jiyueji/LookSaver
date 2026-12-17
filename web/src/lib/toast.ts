/**
 * 全局提示条。任何接口失败、任何未捕获的异常，最后都落到这里，
 * 保证「点了按钮 → 出错了」这件事用户一定看得见（而不是只在页面顶部一行小字）。
 */
import { reactive } from 'vue'

export type ToastKind = 'error' | 'success' | 'info'

export interface ToastItem {
  id: number
  kind: ToastKind
  message: string
}

export const toasts = reactive<ToastItem[]>([])

const MAX = 4
let seq = 0
let lastError = ''
let lastErrorAt = 0

export function dismissToast(id: number) {
  const i = toasts.findIndex((t) => t.id === id)
  if (i >= 0) toasts.splice(i, 1)
}

export function pushToast(message: string, kind: ToastKind = 'error', ttl = 4500): number {
  const text = String(message ?? '')
    .replace(/\s+/g, ' ')
    .trim()
  const msg = text || '操作失败'

  // 同一条错误 1.5 秒内只弹一次：一次点击里两三个请求同时失败，不该叠成一摞
  const now = Date.now()
  if (kind === 'error' && msg === lastError && now - lastErrorAt < 1500) return -1
  if (kind === 'error') {
    lastError = msg
    lastErrorAt = now
  }

  const id = ++seq
  toasts.push({ id, kind, message: msg })
  while (toasts.length > MAX) toasts.shift()

  window.setTimeout(() => dismissToast(id), ttl)
  return id
}

export function toastError(message: string) {
  return pushToast(message, 'error')
}

export function toastSuccess(message: string) {
  return pushToast(message, 'success', 3000)
}

export function toastInfo(message: string) {
  return pushToast(message, 'info', 3200)
}
