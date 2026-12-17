/**
 * 开发期截图脚本：用本机 Chrome 的 CDP 打开真实页面并截图。
 * 用法：node scripts/shot.mjs <baseUrl> <token> <outDir> <file1.png> [file2.png ...]
 *   每个文件名对应一个路径：home.png -> /, search.png -> /?q=...
 */
import { spawn } from 'node:child_process'
import { mkdirSync, rmSync, writeFileSync } from 'node:fs'
import { setTimeout as sleep } from 'node:timers/promises'

const CHROME = 'C:\\Program Files\\Google\\Chrome\\Application\\chrome.exe'
const [baseUrl, token, outDir, ...shots] = process.argv.slice(2)
if (!baseUrl || !outDir) {
  console.error('用法: node scripts/shot.mjs <baseUrl> <token> <outDir> <name.png>...')
  process.exit(1)
}
mkdirSync(outDir, { recursive: true })
// 复用 profile 会命中 HTTP 缓存，截到上一版页面，每次先清掉
const profileDir = outDir + '\\.chrome-profile'
rmSync(profileDir, { recursive: true, force: true })

const port = 9333
const chrome = spawn(
  CHROME,
  [
    '--headless=new',
    `--remote-debugging-port=${port}`,
    '--user-data-dir=' + profileDir,
    '--window-size=1440,900',
    '--force-device-scale-factor=2',
    '--hide-scrollbars',
    '--no-first-run',
    '--no-default-browser-check',
    'about:blank'
  ],
  { stdio: 'ignore' }
)

async function waitForDevtools() {
  for (let i = 0; i < 60; i++) {
    try {
      const r = await fetch(`http://127.0.0.1:${port}/json/version`)
      if (r.ok) return (await r.json()).webSocketDebuggerUrl
    } catch {}
    await sleep(300)
  }
  throw new Error('Chrome DevTools 未就绪')
}

const browserWsUrl = await waitForDevtools()
const target = await (
  await fetch(`http://127.0.0.1:${port}/json/new?about:blank`, { method: 'PUT' })
).json()

const ws = new WebSocket(target.webSocketDebuggerUrl)
await new Promise((res, rej) => {
  ws.onopen = res
  ws.onerror = rej
})

let seq = 0
const pending = new Map()
ws.onmessage = (e) => {
  const msg = JSON.parse(e.data)
  if (msg.id && pending.has(msg.id)) {
    pending.get(msg.id)(msg.result)
    pending.delete(msg.id)
  }
}
const send = (method, params = {}) =>
  new Promise((res) => {
    const id = ++seq
    pending.set(id, res)
    ws.send(JSON.stringify({ id, method, params }))
  })

await send('Page.enable')
await send('Runtime.enable')
await send('Network.enable')
await send('Network.setCacheDisabled', { cacheDisabled: true })
await send('Emulation.setDeviceMetricsOverride', {
  width: 1440,
  height: 900,
  deviceScaleFactor: 2,
  mobile: false
})

// 先落到同源页面，写入 token
await send('Page.navigate', { url: `${baseUrl}/login` })
await sleep(1200)
if (token) {
  await send('Runtime.evaluate', {
    expression: `localStorage.setItem('looksaver.token', ${JSON.stringify(token)});
      localStorage.setItem('looksaver.user', JSON.stringify({id:1,username:'admin',role:'admin'}))`
  })
}

const routes = {
  home: '/',
  'search-history': '/',
  'download-dialog': '/?q=' + encodeURIComponent(process.env.SHOT_Q || '诡秘之主'),
  'download-epub': '/?q=' + encodeURIComponent(process.env.SHOT_Q || '诡秘之主'),
  'search-fixme': '/',
  search: '/?q=' + encodeURIComponent(process.env.SHOT_Q || '诡秘之主'),
  'search-share': '/?q=' + encodeURIComponent(process.env.SHOT_Q || '诡秘之主'),
  'search-tg': '/?q=' + encodeURIComponent(process.env.SHOT_Q || '诡秘之主'),
  'search-back': '/?q=' + encodeURIComponent(process.env.SHOT_Q || '诡秘之主'),
  'transfer-dialog': '/?q=' + encodeURIComponent(process.env.SHOT_SHARE_Q || '找到你的为什么'),
  'transfer-dirs': '/?q=' + encodeURIComponent(process.env.SHOT_SHARE_Q || '找到你的为什么'),
  'transfer-preview': '/?q=' + encodeURIComponent(process.env.SHOT_SHARE_Q || '找到你的为什么'),
  'transfer-done': '/?q=' + encodeURIComponent(process.env.SHOT_SHARE_Q || '找到你的为什么'),
  sources: '/sources',
  'source-debug': '/sources?debug=' + (process.env.SHOT_DEBUG_ID || '1213'),
  shelf: '/shelf',
  tasks: '/tasks',
  'tasks-upload': '/tasks',
  'tasks-dirs': '/tasks',
  'tasks-missing': '/tasks',
  drives: '/drives',
  shares: '/shares',
  'shares-tg': '/shares',
  'shares-edit': '/shares',
  settings: '/settings',
  'settings-users': '/settings',
  shelf: '/shelf',
  'shelf-search': '/shelf',
  'drives-preview': '/drives',
  'drives-bind': '/drives',
  reader:
    '/read?source=' +
    (process.env.SHOT_SOURCE_ID || '1213') +
    '&bsid=' +
    (process.env.SHOT_BS_ID || '1') +
    '&title=' +
    encodeURIComponent('诡秘之主'),
  'reader-export':
    '/read?source=' +
    (process.env.SHOT_SOURCE_ID || '1213') +
    '&bsid=' +
    (process.env.SHOT_BS_ID || '1') +
    '&title=' +
    encodeURIComponent('诡秘之主'),
  'reader-toc':
    '/read?source=' +
    (process.env.SHOT_SOURCE_ID || '1213') +
    '&bsid=' +
    (process.env.SHOT_BS_ID || '1') +
    '&title=' +
    encodeURIComponent('诡秘之主'),
  login: '/login'
}

// 搜索页真的会并发打真实站点，要等流式结果落定
const waits = { 'download-dialog': 14000, 'download-epub': 14000, search: 14000, 'search-share': 14000, 'search-tg': 14000, 'search-back': 14000, 'transfer-dialog': 14000, 'transfer-dirs': 14000, 'transfer-preview': 14000, 'transfer-done': 14000, 'source-debug': 5000, reader: 6000, 'reader-toc': 5500, 'reader-export': 6000, shelf: 3000 }

for (const name of shots) {
  const key = name.replace(/\.png$/, '').replace(/^app-/, '')
  await send('Page.navigate', { url: baseUrl + (routes[key] ?? '/') })
  await sleep(waits[key] ?? 2600)
  // 调试面板在表格下方，视口内截不到，先滚到底再截
  if (key === 'source-debug') {
    await send('Runtime.evaluate', {
      expression: 'window.scrollTo(0, document.body.scrollHeight)'
    })
    await sleep(400)
  }
  // 导出弹窗
  if (key === 'reader-export') {
    await send('Runtime.evaluate', {
      expression: "[...document.querySelectorAll('.bar-tools button')].find(b => b.textContent.includes('导出'))?.click()"
    })
    await sleep(800)
  }
  // 阅读页带目录抽屉的版本：点一下「目录」按钮
  if (key === 'reader-toc') {
    await send('Runtime.evaluate', {
      expression: "document.querySelector('.toc-btn')?.click()"
    })
    await sleep(900)
  }
  // 任务中心：点「存网盘」展开上传面板（选网盘 + 目录）
  if (key === 'tasks-upload') {
    await send('Runtime.evaluate', {
      expression: "[...document.querySelectorAll('button')].find(b => b.textContent.trim() === '存网盘')?.click()"
    })
    await sleep(1200)
    await send('Runtime.evaluate', {
      expression: "document.querySelector('.panel')?.scrollIntoView({ block: 'center' })"
    })
    await sleep(500)
  }
  // 任务中心：上传面板里展开目录选择器（验证「目录真的能点着选」）
  if (key === 'tasks-dirs') {
    await send('Runtime.evaluate', {
      expression: "[...document.querySelectorAll('button')].find(b => b.textContent.trim() === '存网盘')?.click()"
    })
    await sleep(1200)
    await send('Runtime.evaluate', {
      expression: "[...document.querySelectorAll('.panel button')].find(b => b.textContent.trim() === '选择')?.click()"
    })
    await sleep(1200)
    await send('Runtime.evaluate', {
      expression: "document.querySelector('.panel')?.scrollIntoView({ block: 'center' })"
    })
    await sleep(500)
  }
  // 任务中心：展开第一个任务的缺章清单
  if (key === 'tasks-missing') {
    await send('Runtime.evaluate', {
      expression: "document.querySelector('.missing .link')?.click()"
    })
    await sleep(500)
  }
  // 网盘页：填一条分享链接并点「预览内容」，把勾选清单拍进来
  if (key === 'drives-preview') {
    await send('Runtime.evaluate', {
      expression: `(() => {
        const inp = document.querySelector('input[placeholder*="quark"]') || document.querySelector('input');
        if (!inp) return 'no input';
        inp.value = 'https://pan.quark.cn/s/abc123def';
        inp.dispatchEvent(new Event('input', { bubbles: true }));
        return 'ok';
      })()`
    })
    await sleep(300)
    await send('Runtime.evaluate', {
      expression: "[...document.querySelectorAll('button')].find(b => b.textContent.includes('预览内容'))?.click()"
    })
    await sleep(2200)
  }
  // 搜索结果卡上的「转存网盘」应该弹出转存面板（以前是个死按钮）；跳过灰的那种
  if (key === 'transfer-dialog' || key === 'transfer-dirs' || key === 'transfer-preview' || key === 'transfer-done') {
    await send('Runtime.evaluate', {
      expression:
        "[...document.querySelectorAll('button')].find(b => b.textContent.includes('转存网盘') && !b.disabled)?.click()"
    })
    await sleep(1200)
  }
  // 目录选择器：点开「选择」，再进一层子目录，把面包屑和列表拍进来
  if (key === 'transfer-dirs') {
    await send('Runtime.evaluate', {
      expression: "[...document.querySelectorAll('.panel button')].find(b => b.textContent.trim() === '选择')?.click()"
    })
    await sleep(1800)
    await send('Runtime.evaluate', {
      expression:
        "[...document.querySelectorAll('.drow')].find(b => b.textContent.includes('LookSaver'))?.click()"
    })
    await sleep(1500)
    await send('Runtime.evaluate', {
      expression: "document.querySelector('.browse')?.scrollIntoView({ block: 'center' })"
    })
    await sleep(500)
  }
  if (key === 'transfer-preview' || key === 'transfer-done') {
    await send('Runtime.evaluate', {
      expression: `(() => {
        const inp = document.querySelector('.panel input[type=url]');
        if (!inp) return 'no input';
        inp.value = 'https://pan.quark.cn/s/abc123def';
        inp.dispatchEvent(new Event('input', { bubbles: true }));
        return 'ok';
      })()`
    })
    await sleep(300)
    await send('Runtime.evaluate', {
      expression: "[...document.querySelectorAll('.panel button')].find(b => b.textContent.includes('先看里面有什么'))?.click()"
    })
    await sleep(2000)
  }
  if (key === 'transfer-done') {
    await send('Runtime.evaluate', {
      expression: "[...document.querySelectorAll('.panel button')].find(b => b.textContent.includes('转存选中'))?.click()"
    })
    await sleep(3500)
  }
  // 绑定表单：填一条 Cookie 后点「验证并绑定」，确认结果就显示在按钮下面
  if (key === 'drives-bind') {
    await send('Runtime.evaluate', {
      expression: `(() => {
        const ta = document.querySelector('textarea');
        if (!ta) return 'no textarea';
        ta.value = 'kps=testcookie; kp=1; _uid=1';
        ta.dispatchEvent(new Event('input', { bubbles: true }));
        return 'ok';
      })()`
    })
    await sleep(300)
    await send('Runtime.evaluate', {
      expression: "[...document.querySelectorAll('button')].find(b => b.textContent.includes('验证并绑定'))?.click()"
    })
    await sleep(2500)
    await send('Runtime.evaluate', {
      expression: "document.querySelector('.grid .col:nth-child(2) .card:last-child')?.scrollIntoView({block:'center'})"
    })
    await sleep(500)
  }
  // 分享库：滚到电报频道区，把「同步 / 全量重抓」这排按钮拍进来
  if (key === 'shares-tg') {
    await send('Runtime.evaluate', {
      expression: "document.querySelector('.tg')?.scrollIntoView({ block: 'start' })"
    })
    await sleep(700)
  }
  // 分享库：点第一条的「编辑」，把内联编辑表单拍进来
  if (key === 'shares-edit') {
    await send('Runtime.evaluate', {
      expression: "[...document.querySelectorAll('.rows li .link')].find(b => b.textContent.trim() === '编辑')?.click()"
    })
    await sleep(800)
    await send('Runtime.evaluate', {
      expression: "document.querySelector('.edit')?.closest('li')?.scrollIntoView({ block: 'center' })"
    })
    await sleep(600)
  }
  // 设置页：切到「账号」tab
  if (key === 'settings-users') {
    await send('Runtime.evaluate', {
      expression: "[...document.querySelectorAll('.tabs button')].find(b => b.textContent.includes('账号'))?.click()"
    })
    await sleep(800)
  }
  // 书架：搜一个词，把「最近在读/进度/按书名」排序和筛选结果拍进来
  if (key === 'shelf-search') {
    await send('Runtime.evaluate', {
      expression: `(() => {
        const inp = document.querySelector('.tools .q');
        if (!inp) return 'no input';
        inp.value = '三体';
        inp.dispatchEvent(new Event('input', { bubbles: true }));
        return 'ok';
      })()`
    })
    await sleep(600)
  }
  // 缓存验证：搜完点导航「书架」，再点「找书」回来 —— 结果应该原地还在（keep-alive）
  if (key === 'search-back') {
    await send('Runtime.evaluate', {
      expression: "[...document.querySelectorAll('.nav-links a')].find(a => a.textContent.trim() === '书架')?.click()"
    })
    await sleep(1500)
    await send('Runtime.evaluate', {
      expression: "[...document.querySelectorAll('.nav-links a')].find(a => a.textContent.trim() === '找书')?.click()"
    })
    await sleep(900)
  }
  // 二级 tab：点「网盘资源」/「电报频道」，确认切换后只剩这一类（没数据时是空态说明）
  if (key === 'search-share' || key === 'search-tg') {    const label = key === 'search-tg' ? '电报频道' : '网盘资源'
    await send('Runtime.evaluate', {
      expression: `[...document.querySelectorAll('.tab')].find(b => b.textContent.includes('${label}'))?.click()`
    })
    await sleep(700)
  }
  // 搜索历史只存在浏览器里，先塞几条再回首页，拍「最近」那排
  if (key === 'search-history') {
    await send('Runtime.evaluate', {
      expression: `localStorage.setItem('looksaver.searchHistory', JSON.stringify(['诡秘之主','找到你的为什么','剑来','三体']))`
    })
    await sleep(300)
    await send('Page.navigate', { url: baseUrl + '/' })
    await sleep(1800)
  }
  if (key === 'download-epub' || key === 'download-dialog') {
    await send('Runtime.evaluate', {
      expression:
        "[...document.querySelectorAll('button')].find(b => b.textContent.trim() === '下载' && !b.disabled)?.click()"
    })
    await sleep(900)
  }
  // 选完格式应该真的提交任务，顶部出现「已提交…任务 #」的回执
  if (key === 'download-epub') {
    await send('Runtime.evaluate', {
      expression:
        "[...document.querySelectorAll('.panel .opt')].find(b => b.textContent.includes('EPUB'))?.click()"
    })
    await sleep(3500)
  }
  if (key === 'search-fixme') {    await send('Runtime.evaluate', {
      expression: "(() => { const inp = document.querySelector('.searchbar input'); if (!inp) return 'no input'; inp.value='找到你的为什么'; inp.dispatchEvent(new Event('input',{bubbles:true})); document.querySelector('.searchbar button')?.click(); return 'ok' })()"
    })
    await sleep(15000)
  }
  const { data } = await send('Page.captureScreenshot', { format: 'png', captureBeyondViewport: false })
  writeFileSync(`${outDir}\\${name}`, Buffer.from(data, 'base64'))
  console.log('saved', name)
}

ws.close()
chrome.kill()
process.exit(0)
