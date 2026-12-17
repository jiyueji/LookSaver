/* 收藏宝库的离线壳：只缓存页面骨架和静态资源，绝不碰 /api。
 *
 * 为什么这么克制：接口带 Bearer token、搜索走 SSE 流式，缓存它们只会
 * 让用户看到过期数据、甚至把别人的数据串出来。离线时能打开页面、看到
 * 一本已经在书架里的书，就够用了。
 *
 * 版本号里的 __BUILD_ID__ 由构建脚本（scripts/keep-dist.mjs）替换成时间戳。
 * 以前这里是写死的 'bs-v2'：图标、manifest、首页壳改了，老用户永远拿旧的，
 * 因为缓存名字没变，activate 时也就不会清。 */
const VERSION = 'bs-__BUILD_ID__'
// PNG 图标也进壳：安卓/桌面装应用时会去取这两张，断网时取不到就退回默认图标
const SHELL = ['/', '/manifest.webmanifest', '/icon.svg', '/icon-192.png', '/icon-512.png']

self.addEventListener('install', (event) => {
  event.waitUntil(
    caches
      .open(VERSION)
      .then((c) => c.addAll(SHELL))
      .then(() => self.skipWaiting())
      .catch(() => self.skipWaiting())
  )
})

self.addEventListener('activate', (event) => {
  event.waitUntil(
    caches
      .keys()
      .then((keys) => Promise.all(keys.filter((k) => k !== VERSION).map((k) => caches.delete(k))))
      .then(() => self.clients.claim())
  )
})

async function networkFirst(req, cacheKey) {
  const cache = await caches.open(VERSION)
  try {
    const res = await fetch(req)
    if (res.ok) cache.put(cacheKey || req, res.clone()).catch(() => {})
    return res
  } catch {
    const hit = await cache.match(cacheKey || req)
    return hit || Response.error()
  }
}

self.addEventListener('fetch', (event) => {
  const req = event.request
  if (req.method !== 'GET') return

  const url = new URL(req.url)
  if (url.origin !== self.location.origin) return
  // 接口（含 SSE、导出下载、封面代理）一律走网络
  if (url.pathname.startsWith('/api/') || url.pathname.startsWith('/healthz')) return

  // 页面导航：网络优先，断网时回退到缓存的首页
  if (req.mode === 'navigate') {
    event.respondWith(networkFirst(req))
    return
  }

  // 带内容哈希的构建产物：内容变了文件名就变了，可以放心缓存优先
  if (url.pathname.startsWith('/assets/')) {
    event.respondWith(
      caches.match(req).then((hit) => {
        if (hit) return hit
        return fetch(req).then((res) => {
          if (res.ok) {
            const copy = res.clone()
            caches.open(VERSION).then((c) => c.put(req, copy)).catch(() => {})
          }
          return res
        })
      })
    )
    return
  }

  // 固定文件名的壳资源（图标、manifest）：网络优先，拿不到才用缓存。
  // 缓存优先的话，换了图标用户几个月都看不到新的。
  if (/\.(svg|png|webmanifest|ico|woff2?)$/.test(url.pathname)) {
    event.respondWith(networkFirst(req))
  }
})
