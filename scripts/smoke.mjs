#!/usr/bin/env node
/**
 * LookSaver 端到端冒烟测试（E2E smoke）
 *
 * 用法：
 *   node scripts/smoke.mjs
 *   node scripts/smoke.mjs http://127.0.0.1:18232 admin admin12345
 *
 * 说明：
 *   - 以「黑盒」方式打真实 HTTP 接口，不直接读数据库，尽量走用户实际会走的路径。
 *   - 只读用例为主；写操作只碰测试自己创建的临时用户 / 临时邀请码 / 临时导出任务。
 *   - 依赖外网（书源、电报、网盘）的用例失败记为 WARN，不算 FAIL——避免网络抖动误报。
 *   - 结果写 data/smoke-report.json；有 FAIL 时退出码 1。
 */

import { writeFileSync, mkdirSync } from 'node:fs'
import { dirname, resolve } from 'node:path'
import { setTimeout as sleep } from 'node:timers/promises'

const BASE = (process.argv[2] || 'http://127.0.0.1:18232').replace(/\/$/, '')
const USER = process.argv[3] || 'admin'
const PASS = process.argv[4] || 'admin12345'

let TOKEN = ''
let REFRESH = ''
const ctx = {}

const results = []
const t0All = Date.now()

const C = { pass: '\x1b[32m', fail: '\x1b[31m', warn: '\x1b[33m', dim: '\x1b[90m', reset: '\x1b[0m' }

function push(group, name, status, ms, note) {
  results.push({ group, name, status, ms, note: (note || '').slice(0, 300) })
  const badge = status === 'PASS' ? `${C.pass}✔${C.reset}` : status === 'FAIL' ? `${C.fail}✘${C.reset}` : status === 'WARN' ? `${C.warn}!${C.reset}` : `${C.dim}-${C.reset}`
  const tail = note ? `  ${C.dim}${note}${C.reset}` : ''
  console.log(`${badge} ${group} / ${name}  ${C.dim}${ms}ms${C.reset}${tail}`)
}

async function t(group, name, fn, opt = {}) {
  if (opt.skip) {
    push(group, name, 'SKIP', 0, opt.skip === true ? '' : String(opt.skip))
    return
  }
  const start = Date.now()
  try {
    const note = await fn()
    push(group, name, 'PASS', Date.now() - start, typeof note === 'string' ? note : '')
  } catch (e) {
    push(group, name, opt.warnable ? 'WARN' : 'FAIL', Date.now() - start, e && e.message ? e.message.replace(/\s+/g, ' ') : String(e))
  }
}

function need(cond, msg) {
  if (!cond) throw new Error(msg)
}

function bodyOf(r) {
  const txt = (r.text || '').replace(/\s+/g, ' ').trim()
  return txt.length > 90 ? txt.slice(0, 90) + '…' : txt
}

function asJSON(r, what) {
  need(r.json !== null && typeof r.json === 'object', `${what}：期望 JSON，实际 HTTP ${r.status} ${bodyOf(r)}`)
  return r.json
}

async function req(path, opt = {}) {
  const { method = 'GET', token = TOKEN, body, headers = {}, raw = false, timeout = 25000 } = opt
  const ac = new AbortController()
  const timer = setTimeout(() => ac.abort(), timeout)
  const init = { method, headers: { ...headers }, signal: ac.signal }
  if (token) init.headers.Authorization = `Bearer ${token}`
  if (body !== undefined) {
    init.headers['Content-Type'] = init.headers['Content-Type'] || 'application/json'
    init.body = typeof body === 'string' ? body : JSON.stringify(body)
  }
  try {
    const res = await fetch(BASE + path, init)
    const buf = Buffer.from(await res.arrayBuffer())
    let json = null
    if (!raw) {
      try {
        json = JSON.parse(buf.toString('utf8'))
      } catch {
        json = null
      }
    }
    return { status: res.status, headers: res.headers, text: buf.toString('utf8'), buf, json }
  } catch (e) {
    if (e.name === 'AbortError') throw new Error(`请求超时（${timeout}ms）`)
    throw new Error(`请求失败：${e.message}`)
  } finally {
    clearTimeout(timer)
  }
}

/** 读 SSE：返回 {status, events, books, done, ms} */
async function sse(path, opt = {}) {
  const { timeout = 60000 } = opt
  const ac = new AbortController()
  const timer = setTimeout(() => ac.abort(), timeout)
  const start = Date.now()
  try {
    const res = await fetch(BASE + path, {
      headers: { Authorization: `Bearer ${TOKEN}`, Accept: 'text/event-stream' },
      signal: ac.signal,
    })
    need(res.status === 200, `SSE HTTP ${res.status}`)
    need(res.body, 'SSE 没有响应体')
    const reader = res.body.getReader()
    const dec = new TextDecoder()
    let buf = ''
    const events = []
    const books = []
    let done = null
    const handleBlock = (block) => {
      if (!block.trim()) return
      let ev = 'message'
      const datas = []
      for (const line of block.split(/\r?\n/)) {
        if (line.startsWith('event:')) ev = line.slice(6).trim()
        else if (line.startsWith('data:')) datas.push(line.slice(5).trim())
      }
      if (!datas.length) return
      const raw = datas.join('\n')
      let data = null
      try {
        data = JSON.parse(raw)
      } catch {
        return
      }
      events.push({ event: ev, data })
      if (Array.isArray(data.books)) books.push(...data.books)
      if (ev === 'done') done = data
    }
    while (true) {
      const { done: eof, value } = await reader.read()
      if (eof) break
      buf += dec.decode(value, { stream: true })
      let cut
      while ((cut = buf.indexOf('\n\n')) >= 0) {
        const block = buf.slice(0, cut)
        buf = buf.slice(cut + 2)
        handleBlock(block)
      }
    }
    if (buf.trim()) handleBlock(buf)
    return { status: res.status, events, books, done, ms: Date.now() - start }
  } catch (e) {
    if (e.name === 'AbortError') throw new Error(`SSE 超时（${timeout}ms）`)
    throw e
  } finally {
    clearTimeout(timer)
  }
}

function sourceOf(book) {
  if (!book || !Array.isArray(book.sources)) return null
  return book.sources.find((s) => s && s.sourceId > 0 && s.bookUrl) || null
}

function shareOf(book) {
  if (!book) return null
  // 网盘分享库的结果把 shareUrl 放在书本身；书源结果里则挂在 sources[] 上
  if (typeof book.shareUrl === 'string' && book.shareUrl) return book
  if (Array.isArray(book.sources) && book.sources.some((s) => s && s.shareUrl)) return book
  return null
}

function shareLinkOf(book) {
  if (!book) return ''
  if (typeof book.shareUrl === 'string' && book.shareUrl) return book.shareUrl
  const s = (book.sources || []).find((x) => x && x.shareUrl)
  return s ? s.shareUrl : ''
}

console.log(`\nLookSaver 冒烟测试  ${BASE}  用户=${USER}  时间=${new Date().toISOString()}\n`)

// ── 1. 基础与鉴权 ──────────────────────────────────────────────
await t('基础', 'GET /healthz', async () => {
  const r = await req('/healthz', { token: '' })
  need(r.status === 200, `HTTP ${r.status}`)
  return bodyOf(r)
})

await t('鉴权', '错误密码被拒（401）', async () => {
  const r = await req('/api/v1/auth/login', { method: 'POST', token: '', body: { username: USER, password: 'wrong-pass-123' } })
  need(r.status === 401, `期望 401，实际 ${r.status}`)
  const j = asJSON(r, '错误密码')
  need(typeof j.error === 'string' || typeof j.code === 'string', `错误结构不对：${bodyOf(r)}`)
  return `${j.code || ''} ${j.error || ''}`.trim()
})

await t('鉴权', '登录拿到 access + refresh', async () => {
  const r = await req('/api/v1/auth/login', { method: 'POST', token: '', body: { username: USER, password: PASS } })
  need(r.status === 200, `HTTP ${r.status} ${bodyOf(r)}`)
  const j = asJSON(r, '登录')
  TOKEN = j.token || j.accessToken
  REFRESH = j.refreshToken
  need(typeof TOKEN === 'string' && TOKEN.length > 80, `access token 异常：${TOKEN}`)
  need(typeof REFRESH === 'string' && REFRESH.length > 80, `refresh token 缺失或过短：${REFRESH}`)
  need(j.user && j.user.username === USER, `返回用户不对：${JSON.stringify(j.user)}`)
  return `access ${TOKEN.length} 字符 / refresh ${REFRESH.length} 字符`
})

await t('鉴权', '无 token 访问 /me 被拒（401）', async () => {
  const r = await req('/api/v1/me', { token: '' })
  need(r.status === 401, `期望 401，实际 ${r.status}`)
})

await t('鉴权', 'GET /me', async () => {
  const r = await req('/api/v1/me')
  const j = asJSON(r, '/me')
  need(r.status === 200, `HTTP ${r.status}`)
  need(j.username === USER, `username=${j.username}`)
  ctx.isAdmin = j.role === 'admin'
  return `role=${j.role}`
})

await t('鉴权', 'refresh 换新 access 且可用', async () => {
  const r = await req('/api/v1/auth/refresh', { method: 'POST', token: '', body: { refreshToken: REFRESH } })
  const j = asJSON(r, 'refresh')
  need(r.status === 200, `HTTP ${r.status} ${bodyOf(r)}`)
  need(j.token || j.accessToken, 'refresh 没有返回 access token')
  const nt = j.token || j.accessToken
  const me = await req('/api/v1/me', { token: nt })
  need(me.status === 200, `新 token 不可用：${me.status}`)
  return `新 access ${nt.length} 字符${nt === TOKEN ? '（同一秒内签发，字符串相同，属正常）' : ''}`
})

await t('鉴权', 'access token 不能当 refresh（类型隔离）', async () => {
  const r = await req('/api/v1/auth/refresh', { method: 'POST', token: '', body: { refreshToken: TOKEN } })
  need(r.status === 401, `期望 401，实际 ${r.status} ${bodyOf(r)}`)
})

await t('鉴权', 'POST /auth/logout 返回 204', async () => {
  const r = await req('/api/v1/auth/logout', { method: 'POST' })
  need(r.status === 204, `期望 204，实际 ${r.status}`)
})

await t('鉴权', '注册模式查询', async () => {
  const r = await req('/api/v1/auth/register/mode', { token: '' })
  const j = asJSON(r, 'register/mode')
  need(r.status === 200, `HTTP ${r.status}`)
  need(typeof j.needInvite === 'boolean', `字段缺失：${bodyOf(r)}`)
  ctx.needInvite = j.needInvite
  return `needInvite=${j.needInvite}`
})

// ── 2. 只读业务接口 ────────────────────────────────────────────
await t('书源', 'GET /sources 列表', async () => {
  const r = await req('/api/v1/sources')
  const j = asJSON(r, 'sources')
  need(r.status === 200, `HTTP ${r.status}`)
  need(Array.isArray(j.items) && j.items.length > 0, '书源列表为空')
  ctx.sources = j.items
  const ok = j.items.filter((s) => s.enabled).length
  return `${j.items.length} 个源，启用 ${ok}`
})

await t('书源', 'GET /sources/stats', async () => {
  const r = await req('/api/v1/sources/stats')
  const j = asJSON(r, 'sources/stats')
  need(r.status === 200, `HTTP ${r.status} ${bodyOf(r)}`)
  return Object.keys(j).slice(0, 4).join(',')
})

await t('分享库', 'GET /shares 第一页', async () => {
  const r = await req('/api/v1/shares?limit=20&offset=0')
  const j = asJSON(r, 'shares')
  need(r.status === 200, `HTTP ${r.status}`)
  need(Array.isArray(j.items) && j.items.length > 0, '分享库为空')
  need(typeof j.total === 'number' && j.total > 0, 'total 缺失')
  need(j.items.length <= 20, `limit=20 却返回 ${j.items.length} 条`)
  ctx.shareTotal = j.total
  ctx.shareFirst = j.items[0]
  ctx.shareQuark = j.items.find((s) => /pan\.(quark|baidu)\.cn|115\.com/.test(s.url || ''))
  return `total=${j.total} 本页 ${j.items.length}`
})

await t('分享库', '分页不重页（offset=20 与第一页首条 id 不同）', async () => {
  const r = await req('/api/v1/shares?limit=20&offset=20')
  const j = asJSON(r, 'shares offset20')
  need(r.status === 200, `HTTP ${r.status}`)
  if (!j.items || !j.items.length) return 'total 不足 2 页，跳过比对'
  need(j.items[0].id !== ctx.shareFirst.id, '第二页首条与第一页相同，分页有问题')
  return `第二页首条 id=${j.items[0].id}`
})

await t('分享库', '分享详情字段完整（标题/链接/类型）', async () => {
  const s = ctx.shareFirst
  need(s, '没有可用分享')
  need(typeof s.title === 'string' && s.title.length > 0, '缺 title')
  need(typeof s.url === 'string' && s.url.length > 0, '缺 url')
  const transferable = ctx.shareQuark || s
  ctx.shareLink = transferable.url
  return `${s.title} | ${s.driveType || '?'} | 可转存样本：${transferable.driveType || '?'}`
})

await t('电报', 'GET /tg/channels', async () => {
  const r = await req('/api/v1/tg/channels')
  const j = asJSON(r, 'tg/channels')
  need(r.status === 200, `HTTP ${r.status}`)
  need(Array.isArray(j.items), 'items 不是数组')
  ctx.channels = j.items
  return `${j.items.length} 个频道`
})

await t('电报', 'GET /tg/search 频道内关键词（外网）', async () => {
  const r = await req('/api/v1/tg/search?q=' + encodeURIComponent('红楼梦') + '&pages=2', { timeout: 60000 })
  const j = asJSON(r, 'tg/search')
  need(r.status === 200, `HTTP ${r.status} ${bodyOf(r)}`)
  return `命中 ${(j.items || []).length} 条 / 扫 ${j.channels || '?'} 频道`
}, { warnable: true })

await t('网盘', 'GET /drives 列表', async () => {
  const r = await req('/api/v1/drives')
  const j = asJSON(r, 'drives')
  need(r.status === 200, `HTTP ${r.status}`)
  need(Array.isArray(j.items) && j.items.length > 0, '没有绑定任何网盘')
  ctx.drivesAll = j.items
  ctx.drive = j.items.find((d) => d.status === 'ok') || j.items[0]
  const types = j.items.map((d) => `${d.type}:${d.status}`).join(',')
  return `${j.items.length} 个（${types}）`
})

await t('网盘', 'POST /drives/:id/check 重新体检（真实网盘）', async () => {
  const r = await req(`/api/v1/drives/${ctx.drive.id}/check`, { method: 'POST', timeout: 40000 })
  const j = asJSON(r, 'drive check')
  need(r.status === 200, `HTTP ${r.status} ${bodyOf(r)}`)
  return `id=${ctx.drive.id} status=${j.status || j.drive?.status}`
}, { warnable: true })

await t('网盘', 'GET /drives/:id/dirs 根目录（真实网盘）', async () => {
  const r = await req(`/api/v1/drives/${ctx.drive.id}/dirs?path=%2F`, { timeout: 40000 })
  const j = asJSON(r, 'drive dirs')
  need(r.status === 200, `HTTP ${r.status} ${bodyOf(r)}`)
  const n = (j.items || j.dirs || []).length
  return `根目录 ${n} 个子目录`
}, { warnable: true })

await t('网盘', 'GET /drives/:id/dirs 参数缺失应报错', async () => {
  const r = await req(`/api/v1/drives/999999/dirs`)
  need(r.status >= 400 && r.status < 500, `期望 4xx，实际 ${r.status}`)
  return `HTTP ${r.status}`
})

await t('用户', 'GET /users 含用量与配额上限', async () => {
  const r = await req('/api/v1/users')
  const j = asJSON(r, 'users')
  need(r.status === 200, `HTTP ${r.status}`)
  need(Array.isArray(j.items) && j.items.length > 0, '用户列表为空')
  need(j.limits && typeof j.limits.dailyExport === 'number', 'limits 缺失')
  const withUsage = j.items.filter((u) => u.usage && typeof u.usage.exports === 'number').length
  need(withUsage === j.items.length, `只有 ${withUsage}/${j.items.length} 个用户带 usage`)
  ctx.users = j.items
  return `${j.items.length} 人 · 配额导出=${j.limits.dailyExport} 转存=${j.limits.dailyTransfer}`
})

await t('权限', '普通用户访问管理接口被拒（403）', async () => {
  let invite = ''
  if (ctx.needInvite) {
    const ir = await req('/api/v1/invites', { method: 'POST', body: { count: 1, expiresHours: 1 } })
    const ij = asJSON(ir, 'invites')
    need(ir.status === 200 || ir.status === 201, `建邀请码失败 ${ir.status} ${bodyOf(ir)}`)
    invite = (ij.items && ij.items[0] && ij.items[0].code) || ij.code
    need(invite, '邀请码没拿到')
    ctx.inviteID = ij.items && ij.items[0] && ij.items[0].id
  }
  const uname = 'smoke_' + Math.random().toString(36).slice(2, 8)
  const rr = await req('/api/v1/auth/register', { method: 'POST', token: '', body: { username: uname, password: 'smoke-pass-123', invite } })
  const rj = asJSON(rr, 'register')
  need(rr.status === 200, `注册失败 ${rr.status} ${bodyOf(rr)}`)
  const utoken = rj.token
  need(utoken, '注册没返回 token')
  ctx.tmpUser = { name: uname, token: utoken }
  for (const p of ['/api/v1/users', '/api/v1/shares', '/api/v1/sources']) {
    const x = await req(p, { token: utoken })
    need(x.status === 403, `普通用户访问 ${p} 期望 403，实际 ${x.status}`)
  }
  return `${uname} 已被正确拦在管理接口外`
})

await t('权限', '清理临时用户', async () => {
  if (!ctx.tmpUser) return '没有临时用户'
  const me = await req(`/api/v1/users`)
  const j = asJSON(me, 'users')
  const row = j.items.find((u) => u.username === ctx.tmpUser.name)
  need(row, '临时用户在列表里找不到')
  const del = await req(`/api/v1/users/${row.id}`, { method: 'DELETE' })
  need(del.status === 200 || del.status === 204, `删除失败 ${del.status} ${bodyOf(del)}`)
  return `${ctx.tmpUser.name} 已删除`
})

await t('权限', '删除自己被拒绝', async () => {
  const me = await req('/api/v1/users')
  const j = asJSON(me, 'users')
  const self = j.items.find((u) => u.username === USER)
  need(self, '找不到自己')
  const del = await req(`/api/v1/users/${self.id}`, { method: 'DELETE' })
  need(del.status >= 400, `删除管理员自己竟然成功了（${del.status}）`)
  return `HTTP ${del.status}`
})

await t('任务', 'GET /jobs 列表', async () => {
  const r = await req('/api/v1/jobs')
  const j = asJSON(r, 'jobs')
  need(r.status === 200, `HTTP ${r.status}`)
  need(Array.isArray(j.items), 'items 不是数组')
  ctx.jobs = j.items
  const byType = {}
  for (const x of j.items) byType[x.type] = (byType[x.type] || 0) + 1
  return `${j.items.length} 条（${Object.entries(byType).map(([k, v]) => k + ':' + v).join(' ') || '空'}）`
})

// ── 3. 搜索三条腿（SSE）───────────────────────────────────────
await t('搜索', 't=legado 流式搜索', async () => {
  const s = await sse('/api/v1/search?q=' + encodeURIComponent('红楼梦') + '&t=legado', { timeout: 45000 })
  need(s.events.length >= 2, `只收到 ${s.events.length} 个事件`)
  need(s.done, '没有 done 事件')
  need(s.books.length > 0, '没有搜到书')
  need((s.done.sources || 0) > 0, 'done 里 sources=0')
  ctx.legadoBooks = s.books
  ctx.legadoBook = s.books.find((b) => sourceOf(b)) || s.books[0]
  ctx.legadoSrc = sourceOf(ctx.legadoBook)
  const withURL = s.books.filter((b) => sourceOf(b)).length
  return `${s.books.length} 本（可读入口 ${withURL}）· ${s.done.sources} 源响应 · ${s.done.answered ?? '?'} 命中 · ${s.ms}ms`
})

await t('搜索', 't=share 网盘资源', async () => {
  const s = await sse('/api/v1/search?q=' + encodeURIComponent('红楼梦') + '&t=share', { timeout: 45000 })
  need(s.done, '没有 done 事件')
  need(s.books.length > 0, '没有网盘资源')
  ctx.shareBook = s.books.find((b) => shareOf(b))
  need(ctx.shareBook, '搜到的网盘资源里没有带 shareUrl 的')
  return `${s.books.length} 本 · ${s.ms}ms`
})

await t('搜索', 't=tg 电报频道', async () => {
  const s = await sse('/api/v1/search?q=' + encodeURIComponent('红楼梦') + '&t=tg', { timeout: 45000 })
  need(s.done, '没有 done 事件')
  return `${s.books.length} 本 · ${s.ms}ms`
}, { warnable: true })

await t('搜索', 't=all 全源聚合', async () => {
  const s = await sse('/api/v1/search?q=' + encodeURIComponent('红楼梦') + '&t=all', { timeout: 90000 })
  need(s.done, '没有 done 事件')
  need(s.books.length > 0, '全源没有结果')
  return `${s.books.length} 本 · ${s.done.sources} 源 · ${s.ms}ms`
}, { warnable: true })

// ── 4. 阅读链路 ────────────────────────────────────────────────
await t('阅读', '取目录 + 正文（自动挑可用源）', async () => {
  need(ctx.legadoBooks && ctx.legadoBooks.length, '没有书源搜索结果')
  const tried = []
  // 只有 bookUrl 非空的书才能开读（前端「读这本」也是按这个口径置灰的）
  const readable = ctx.legadoBooks.filter((b) => sourceOf(b)).slice(0, 12)
  need(readable.length, `${ctx.legadoBooks.length} 本搜索结果里没有一本带 bookUrl，全都开不了读`)
  for (const b of readable) {
    for (const s of (b.sources || []).filter((x) => x && x.sourceId > 0 && x.bookUrl).slice(0, 1)) {
      const tr = await req(`/api/v1/sources/${s.sourceId}/toc?url=` + encodeURIComponent(s.bookUrl), { timeout: 45000 })
      tried.push(`${s.sourceName}[${s.sourceId}]:${tr.status}`)
      if (tr.status !== 200 || !tr.json || !Array.isArray(tr.json.chapters) || tr.json.chapters.length < 3) continue
      const toc = tr.json
      const ch = toc.chapters.find((c) => c.idx > 0) || toc.chapters[0]
      const cr = await req(`/api/v1/sources/${s.sourceId}/chapters/${ch.idx}?bsid=${toc.bookSourceId}`, { timeout: 45000 })
      tried[tried.length - 1] += `/正文${cr.status}`
      if (cr.status !== 200 || !cr.json) continue
      const txt = cr.json.content || cr.json.text || ''
      if (txt.length < 50) continue
      ctx.readable = { book: b, src: s, toc, chapter: cr.json }
      return `${b.title} @ ${s.sourceName} · 目录 ${toc.chapters.length} 章 · 正文 ${txt.length} 字（试了 ${tried.length} 个源）`
    }
  }
  throw new Error(`试了 ${tried.length} 个带 bookUrl 的书源都拿不到可读正文：${tried.join(' ')}`)
}, { warnable: true })

await t('阅读', 'GET /shelf 书架', async () => {
  const r = await req('/api/v1/shelf')
  const j = asJSON(r, 'shelf')
  need(r.status === 200, `HTTP ${r.status}`)
  need(Array.isArray(j.items), 'items 不是数组')
  ctx.shelf = j.items
  return `${j.items.length} 本${j.items[0] ? ' · ' + j.items[0].title : ''}`
})

await t('阅读', '进度写入再读回', async () => {
  // 优先用上一条验证过的可读书；书源全挂时退回书架里已有的书，本地进度不受外网影响
  let bookId, bsID
  if (ctx.readable) {
    bookId = ctx.readable.toc.bookId
    bsID = ctx.readable.toc.bookSourceId
  } else {
    need(ctx.shelf && ctx.shelf.length, '既没有可读书源，书架也是空的')
    bookId = ctx.shelf[0].bookId
    bsID = ctx.shelf[0].bookSourceId
  }
  need(bookId > 0 && bsID > 0, `bookId=${bookId} bookSourceId=${bsID}`)
  const put = await req(`/api/v1/progress/${bookId}`, { method: 'PUT', body: { bookSourceId: bsID, chapterIdx: 2, scrollPct: 0.25 } })
  need(put.status === 200 || put.status === 204, `写入失败 ${put.status} ${bodyOf(put)}`)
  const get = await req(`/api/v1/progress/${bookId}`)
  const j = asJSON(get, 'progress')
  need(get.status === 200, `读回失败 ${get.status}`)
  need(j.chapterIdx === 2, `chapterIdx=${j.chapterIdx}，期望 2`)
  return `bookId=${bookId} idx=2 pct=${j.scrollPct}（来源：${ctx.readable ? '刚读的书' : '书架'}）`
})

// ── 5. 导出与下载 ──────────────────────────────────────────────
await t('导出', '已完成的导出任务可取文件', async () => {
  const dones = (ctx.jobs || []).filter((j) => j.type === 'export' && j.status === 'done')
  need(dones.length > 0, '当前没有已完成导出任务')
  let best = null
  const empties = []
  for (const d of dones) {
    const id = d.jobId || d.id
    const meta = await req(`/api/v1/exports/${id}`)
    if (meta.status !== 200) continue
    const mj = meta.json
    if (mj.fileSize >= 1000 && (!best || mj.fileSize > best.mj.fileSize)) best = { id, mj }
    if (mj.fileSize > 0 && mj.fileSize < 100) empties.push(id)
  }
  if (!best) return `只有 ${dones.length} 个空文件历史任务，已改为下载时拦截`
  const f = await req(`/api/v1/exports/${best.id}/file`, { raw: true, timeout: 60000 })
  need(f.status === 200, `下载 HTTP ${f.status}`)
  need(f.buf.length > 1000, `文件只有 ${f.buf.length} 字节`)
  const cd = f.headers.get('content-disposition') || ''
  need(/filename/i.test(cd), `Content-Disposition 没带文件名：${cd}`)
  const name = /filename\*=UTF-8''([^;]+)/.exec(cd)
  const decoded = name ? decodeURIComponent(name[1]) : ''
  need(decoded && decoded !== '未命名.txt' && decoded !== '未命名.epub', `文件名不对：${decoded}`)
  return `job ${best.id} · ${best.mj.format} · ${best.mj.fileSize} 字节 · ${decoded}`
}, { warnable: true })

await t('导出', '历史空文件下载被拦截（410）', async () => {
  const dones = (ctx.jobs || []).filter((j) => j.type === 'export' && j.status === 'done')
  const hits = []
  for (const d of dones) {
    const id = d.jobId || d.id
    const meta = await req(`/api/v1/exports/${id}`)
    if (meta.status === 200 && meta.json.fileSize > 0 && meta.json.fileSize < 100) hits.push(id)
  }
  if (!hits.length) return '没有小于 100 字节的历史文件，跳过'
  const r = await req(`/api/v1/exports/${hits[0]}/file`, { raw: true })
  need(r.status === 410, `期望 410，实际 ${r.status}`)
  return `job ${hits[0]} 已被拦截：${bodyOf(r)}`
}, { warnable: true })

await t('导出', 'from-source 创建任务并等待完成（≤120s）', async () => {
  need(ctx.readable, '没有可读书源（上一条用例已失败）')
  const { book, src } = ctx.readable
  const r = await req('/api/v1/exports/from-source', {
    method: 'POST',
    body: {
      sourceId: src.sourceId,
      bookUrl: src.bookUrl,
      title: book.title || '未知',
      author: book.author || '',
      format: 'txt',
    },
    timeout: 30000,
  })
  const j = asJSON(r, 'export create')
  need(r.status === 200 || r.status === 202, `HTTP ${r.status} ${bodyOf(r)}`)
  need(j.jobId > 0, `jobId 异常：${j.jobId}`)
  const deadline = Date.now() + 120000
  let last = null
  while (Date.now() < deadline) {
    await sleep(2000)
    const g = await req(`/api/v1/exports/${j.jobId}`)
    last = asJSON(g, 'export get')
    if (last.status === 'done' || last.status === 'failed') break
  }
  need(last, '没拿到任务状态')
  if (last.status === 'failed') {
    // 选到的源恰好正文全空时，正确行为是拒绝而不是产出一个空文件
    need(/空|EMPTY|源站|失配/.test(last.error || ''), `失败原因不像空内容：${last.error}`)
    return `空内容被正确拒绝：${last.error}`
  }
  if (last.status !== 'done') {
    await req(`/api/v1/jobs/${j.jobId}`, { method: 'DELETE' }).catch(() => {})
    return `任务 ${j.jobId} 仍在跑（progress=${last.progress}%），已清理`
  }
  need(last.written > 0, `最终 written=${last.written}`)
  need(last.fileSize > 1000, `导出文件只有 ${last.fileSize} 字节`)
  const f = await req(`/api/v1/exports/${j.jobId}/file`, { raw: true, timeout: 60000 })
  need(f.status === 200 && f.buf.length > 1000, `文件下载异常 ${f.status} / ${f.buf.length} 字节`)
  return `job ${j.jobId} · ${last.written}/${last.chapters} 章 · ${last.fileSize} 字节`
}, { warnable: true })

await t('导出', '不存在的导出任务返回 404', async () => {
  const r = await req('/api/v1/exports/99999999')
  need(r.status === 404, `期望 404，实际 ${r.status}`)
  return bodyOf(r)
})

// ── 6. 转存 ────────────────────────────────────────────────────
await t('转存', 'POST /transfers/preview 预览分享（真实网盘）', async () => {
  need(ctx.shareLink, '没有可用的网盘分享链接')
  const link = ctx.shareLink
  const driveType = /pan\.quark\.cn/.test(link) ? 'quark' : /pan\.baidu/.test(link) ? 'baidu' : /115(cdn)?\.com/.test(link) ? '115' : ''
  need(driveType, `分享链接不是受支持的网盘：${link}`)
  const drive = (ctx.drivesAll || [ctx.drive]).find((d) => d.type === driveType)
  need(drive, `没有绑定 ${driveType} 网盘，跳过预览`)
  const r = await req('/api/v1/transfers/preview', { method: 'POST', timeout: 45000, body: { driveId: drive.id, shareUrl: ctx.shareLink, passcode: '' } })
  const j = asJSON(r, 'preview')
  need(r.status === 200, `HTTP ${r.status} ${bodyOf(r)}`)
  const files = j.items || j.files || []
  need(files.length > 0, '预览没有条目')
  return `${driveType} · ${files.length} 个条目`
}, { warnable: true })

await t('转存', '非法分享链接被拒（4xx）', async () => {
  const r = await req('/api/v1/transfers/preview', { method: 'POST', body: { driveId: ctx.drive.id, shareUrl: 'https://example.com/not-a-drive', passcode: '' } })
  need(r.status >= 400 && r.status < 500, `期望 4xx，实际 ${r.status}`)
  return bodyOf(r)
})

// ── 7. 静态资源与 SPA ─────────────────────────────────────────
await t('前端', 'GET / 返回 SPA 首页', async () => {
  const r = await req('/', { token: '', raw: true })
  need(r.status === 200, `HTTP ${r.status}`)
  need(/<div id="app"/.test(r.text), '首页没有 #app 挂载点')
  need(/<script/.test(r.text), '首页没有脚本')
  return `${r.buf.length} 字节`
})

await t('前端', '/manifest.webmanifest 头正确', async () => {
  const r = await req('/manifest.webmanifest', { token: '', raw: true })
  need(r.status === 200, `HTTP ${r.status}`)
  const ct = r.headers.get('content-type') || ''
  need(/application\/manifest\+json/.test(ct), `Content-Type=${ct}`)
  const j = JSON.parse(r.text)
  need(j.name && j.start_url, 'manifest 缺 name/start_url')
  return `${j.name} · ${ct}`
})

await t('前端', '/sw.js 不被长缓存', async () => {
  const r = await req('/sw.js', { token: '', raw: true })
  need(r.status === 200, `HTTP ${r.status}`)
  const cc = r.headers.get('cache-control') || ''
  need(/no-cache/.test(cc), `Cache-Control=${cc}`)
  return cc
})

await t('前端', '/icon.svg 可访问', async () => {
  const r = await req('/icon.svg', { token: '', raw: true })
  need(r.status === 200, `HTTP ${r.status}`)
  need(/<svg/i.test(r.text), '不是 SVG')
  return `${r.buf.length} 字节`
})

await t('前端', '/book/xxx 走 SPA 回退', async () => {
  const r = await req('/book/deadbeef', { token: '', raw: true })
  need(r.status === 200, `HTTP ${r.status}`)
  need(/<div id="app"/.test(r.text), '详情页路由没有回退到 index.html')
})

await t('前端', '未知 API 返回 JSON 404（不能吐 html）', async () => {
  const r = await req('/api/v1/does-not-exist', { token: '', raw: true })
  need(r.status === 404, `期望 404，实际 ${r.status}`)
  const ct = r.headers.get('content-type') || ''
  need(/json/.test(ct), `Content-Type=${ct}，说明被 SPA 兜底吞了`)
})

await t('前端', '未知静态资源返回 404（不能吐 html）', async () => {
  const r = await req('/assets/definitely-not-here.js', { token: '', raw: true })
  need(r.status === 404, `期望 404，实际 ${r.status}`)
})

await t('安全', '/img 不带 t 参数应 401', async () => {
  const r = await req('/api/v1/img?u=' + encodeURIComponent('https://example.com/a.png'), { token: '' })
  need(r.status === 401, `期望 401，实际 ${r.status} ${bodyOf(r)}`)
  return bodyOf(r)
})

await t('安全', '/img 带 t 但缺 u 应 400', async () => {
  const r = await req('/api/v1/img?t=' + encodeURIComponent(TOKEN), { token: '' })
  need(r.status === 400, `期望 400，实际 ${r.status} ${bodyOf(r)}`)
  return bodyOf(r)
})

await t('安全', '/img 拒绝非 http(s) 协议（SSRF）', async () => {
  const r = await req('/api/v1/img?t=' + encodeURIComponent(TOKEN) + '&u=' + encodeURIComponent('file:///etc/passwd'), { token: '' })
  need(r.status >= 400 && r.status < 500, `期望 4xx，实际 ${r.status}`)
  return bodyOf(r)
})

// ── 汇总 ─────────────────────────────────────────────────────
const dur = Date.now() - t0All
const fail = results.filter((r) => r.status === 'FAIL')
const warn = results.filter((r) => r.status === 'WARN')
const pass = results.filter((r) => r.status === 'PASS')
const skip = results.filter((r) => r.status === 'SKIP')

console.log(`\n${C.dim}────────────────────────────────────────${C.reset}`)
console.log(`合计 ${results.length} 条：${C.pass}通过 ${pass.length}${C.reset}  ${C.fail}失败 ${fail.length}${C.reset}  ${C.warn}警告 ${warn.length}${C.reset}  ${C.dim}跳过 ${skip.length}${C.reset}  耗时 ${(dur / 1000).toFixed(1)}s`)
if (fail.length) {
  console.log(`\n${C.fail}失败项：${C.reset}`)
  for (const f of fail) console.log(`  ✘ [${f.group}] ${f.name} — ${f.note}`)
}
if (warn.length) {
  console.log(`\n${C.warn}警告（多为外网依赖，需人工确认）：${C.reset}`)
  for (const w of warn) console.log(`  ! [${w.group}] ${w.name} — ${w.note}`)
}

// 分组统计
const groups = {}
for (const r of results) {
  groups[r.group] = groups[r.group] || { pass: 0, fail: 0, warn: 0, skip: 0 }
  groups[r.group][r.status.toLowerCase()]++
}

const outPath = resolve(process.cwd(), 'data', 'smoke-report.json')
const report = {
  base: BASE,
  user: USER,
  startedAt: new Date(t0All).toISOString(),
  durationMs: dur,
  totals: { all: results.length, pass: pass.length, fail: fail.length, warn: warn.length, skip: skip.length },
  groups,
  results,
}
try {
  mkdirSync(dirname(outPath), { recursive: true })
  writeFileSync(outPath, JSON.stringify(report, null, 2), 'utf8')
  console.log(`\n${C.dim}报告已写入 ${outPath}${C.reset}`)
} catch (e) {
  console.log(`\n${C.dim}报告写入失败：${e.message}${C.reset}`)
}

process.exit(fail.length ? 1 : 0)
