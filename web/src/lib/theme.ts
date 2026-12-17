// 配色只有浅 / 深两套，跟着 <html data-theme> 走，所有颜色都在 tokens.css 里，
// 组件不需要知道当前是哪套。
//
// 首次进入没有存过选择时跟系统走；之后用户点过就记住，不再被系统改回去。
import { ref } from 'vue'

export type Theme = 'light' | 'dark'

const KEY = 'looksaver.theme'

export const theme = ref<Theme>('light')

function systemDark(): boolean {
  return window.matchMedia?.('(prefers-color-scheme: dark)').matches ?? false
}

function paint(t: Theme) {
  document.documentElement.dataset.theme = t
  // 手机地址栏跟着变色，不然深色页面顶上是块白的
  const meta = document.querySelector('meta[name="theme-color"]')
  if (meta) meta.setAttribute('content', t === 'dark' ? '#14161a' : '#f7f4ef')
}

export function setTheme(t: Theme, remember = true) {
  theme.value = t
  paint(t)
  if (remember) {
    try {
      localStorage.setItem(KEY, t)
    } catch {
      /* 隐私模式下写不了，本次会话照样生效 */
    }
  }
}

export function toggleTheme() {
  setTheme(theme.value === 'dark' ? 'light' : 'dark')
}

export function initTheme() {
  let saved: string | null = null
  try {
    saved = localStorage.getItem(KEY)
  } catch {
    /* ignore */
  }
  setTheme(saved === 'dark' || saved === 'light' ? (saved as Theme) : systemDark() ? 'dark' : 'light', false)
  // 没手动选过的人才跟随系统切换
  window.matchMedia?.('(prefers-color-scheme: dark)').addEventListener?.('change', (e) => {
    let chosen: string | null = null
    try {
      chosen = localStorage.getItem(KEY)
    } catch {
      /* ignore */
    }
    if (!chosen) setTheme(e.matches ? 'dark' : 'light', false)
  })
}
