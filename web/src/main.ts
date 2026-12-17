import { createApp } from 'vue'
import { createPinia } from 'pinia'
import { createRouter, createWebHistory } from 'vue-router'
import App from './App.vue'
import './styles/base.css'
import { getToken, syncImgKey } from './api/client'
import { initTheme } from './lib/theme'
import { toastError } from './lib/toast'

initTheme()

// 最后一道兜底：页面里忘了 catch 的 Promise 和同步异常，也要让用户看见
window.addEventListener('unhandledrejection', (e) => {
  const reason: any = e.reason
  if (reason?.name === 'AbortError') return
  toastError(reason?.message || reason?.toString?.() || '操作失败')
})

window.addEventListener('error', (e) => {
  // 资源加载失败没有 message，不值得弹；脚本报错才弹
  if (e.message) toastError(e.message)
})

const router = createRouter({
  history: createWebHistory(),
  routes: [
    { path: '/', name: 'search', component: () => import('./pages/SearchPage.vue') },
    // 发现：豆瓣口碑榜 + 库里的热门，点海报带着年份回搜索页找片源
    { path: '/discover', name: 'discover', component: () => import('./pages/DiscoverPage.vue') },
    { path: '/book/:key', name: 'book', component: () => import('./pages/BookPage.vue') },
    // 二期：影视 / 综艺 / 音乐
    { path: '/media/:id', name: 'media', component: () => import('./pages/MediaDetailPage.vue') },
    { path: '/play/:id', name: 'play', component: () => import('./pages/MediaPlayerPage.vue') },
    // 三期：影库 / 音仓（书库就是 /shelf）
    { path: '/library', name: 'library', component: () => import('./pages/LibraryPage.vue') },
    { path: '/library/:id', name: 'libraryDetail', component: () => import('./pages/LibraryDetailPage.vue') },
    { path: '/music', name: 'music', component: () => import('./pages/MusicPage.vue') },
    // 直播：自己填的 M3U + XMLTV
    { path: '/live', name: 'live', component: () => import('./pages/LivePage.vue') },
    { path: '/shelf', name: 'shelf', component: () => import('./pages/ShelfPage.vue') },
    { path: '/read', name: 'reader', component: () => import('./pages/ReaderPage.vue') },
    { path: '/sources', name: 'sources', component: () => import('./pages/SourcesPage.vue') },
    { path: '/tasks', name: 'tasks', component: () => import('./pages/TasksPage.vue') },
    { path: '/drives', name: 'drives', component: () => import('./pages/DrivesPage.vue') },
    { path: '/shares', name: 'shares', component: () => import('./pages/SharesPage.vue') },
    { path: '/settings', name: 'settings', component: () => import('./pages/SettingsPage.vue') },
    { path: '/login', name: 'login', component: () => import('./pages/LoginPage.vue') },
    { path: '/:pathMatch(.*)*', redirect: '/' }
  ]
})

router.beforeEach((to) => {
  if (to.name !== 'login' && !getToken()) return { name: 'login' }
  if (to.name === 'login' && getToken()) return { name: 'search' }
  return true
})

// 只在打包后的站点注册 Service Worker：开发时它会把 vite 的热更新请求也缓存住，
// 改代码看不到效果，很难查。
if (import.meta.env.PROD && 'serviceWorker' in navigator) {
  window.addEventListener('load', () => {
    navigator.serviceWorker.register('/sw.js').catch(() => {
      /* 注册失败不影响使用，只是没有离线壳 */
    })
  })
}

createApp(App).use(createPinia()).use(router).mount('#app')

// 升级上来的老会话没有看图凭证，补一张，否则封面全是灰块
void syncImgKey()
