<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import ExportDialog from '../components/ExportDialog.vue'
import {
  addToShelf,
  fetchChapter,
  fetchToc,
  fetchShelf,
  getProgress,
  saveProgress,
  type ChapterResponse,
  type ShelfItem,
  type TocResponse
} from '../api/client'
import { toastError, toastSuccess } from '../lib/toast'
import { hasDialogEsc } from '../lib/dialogEsc'
import { loadAlts, sameChapter, type AltSource } from '../lib/bookAlts'

const route = useRoute()
const router = useRouter()

const sourceId = ref(Number(route.query.source || 0))
const bookUrl = ref(String(route.query.url || ''))
const bsHint = Number(route.query.bsid || 0)
// 换源后直接接着读这一章：路由上的 idx 优先于书架进度
const startIdx = Number(route.query.idx || 0)
const titleHint = String(route.query.title || '')

const toc = ref<TocResponse | null>(null)
const chapter = ref<ChapterResponse | null>(null)
const loadingToc = ref(true)
const loadingChapter = ref(false)
const errMsg = ref('')
const chapterErr = ref('')
// 换源：当前这本书在别的书源里也有，这一章抓不到时顺着候选表换一个源读
const switching = ref(false)
const altTried = ref(0)
// 服务端在某章抓不到后自动后跳时给的提示，比如「第 1 章正文为空，已跳到第 3 章」
const skipNotice = ref('')
// 目录是从历史记录兜底来的（源站地址失效），跟章节提示分开显示
const staleNote = ref('')

const tocOpen = ref(false)
const filter = ref('')
const activeIdx = ref(0)
// 目录可能有几千章，全部 v-for 出来首次打开会明显卡顿。这里按固定行高
// 只渲染视口附近的一小段，上下用占位块撑开滚动高度。
const TOC_ROW_H = 33
const tocListEl = ref<HTMLElement | null>(null)
const tocScrollTop = ref(0)
const tocViewportH = ref(480)

// 排版：字体大小 / 行高 / 主题，存本地，下次进来还是自己的口味
const fontSize = ref(Number(localStorage.getItem('bs.fontSize') || 19))
const lineHeight = ref(Number(localStorage.getItem('bs.lineHeight') || 1.9))
// 没单独选过阅读配色时，跟随全站深浅色：夜里从影库点进书，不会突然被一片白闪一下
const theme = ref(
  localStorage.getItem('bs.theme') ||
    (document.documentElement.dataset.theme === 'dark' ? 'dark' : 'paper')
) // paper | sepia | dark

const shelfBookId = ref<number | null>(null)
const shelfMsg = ref('')
// 已经在书架里就显示「已在书架」，别再摆一个点了没用的「加入书架」
const inShelf = ref(false)
// 上次读到这一章的哪个位置：进来先记着，等正文渲染完再滚过去
let pendingPct = 0
const scrollEl = ref<HTMLElement | null>(null)
const exportOpen = ref(false)

const paragraphs = computed(() => (chapter.value?.content || '').split('\n').filter(Boolean))

/**
 * 有些源站抓不到正文时会把「请记住本书首发」「最新网址」这类提示当正文返回，
 * 以前会原样排版成一章，看着像书坏了。短、且只含网址/提示语的，直接当抓取失败。
 */
const junkContent = computed(() => {
  const t = (chapter.value?.content || '').trim()
  if (!t || t.length > 320) return false
  return /请记住本书|最新网址|首发地址|收藏本站|http:\/\/[^\s]+\.(?:html?|php)/i.test(t)
})

const filteredChapters = computed(() => {
  const list = toc.value?.chapters || []
  const q = filter.value.trim()
  if (!q) return list
  return list.filter((c) => c.title.includes(q) || String(c.idx) === q)
})

const tocStart = computed(() => {
  const visible = Math.ceil(tocViewportH.value / TOC_ROW_H)
  return Math.max(0, Math.floor(tocScrollTop.value / TOC_ROW_H) - visible)
})
const tocEnd = computed(() => {
  const visible = Math.ceil(tocViewportH.value / TOC_ROW_H)
  return Math.min(filteredChapters.value.length, tocStart.value + visible * 3)
})
const tocRows = computed(() => filteredChapters.value.slice(tocStart.value, tocEnd.value))
const tocPadTop = computed(() => tocStart.value * TOC_ROW_H)
const tocPadBottom = computed(() => Math.max(0, (filteredChapters.value.length - tocEnd.value) * TOC_ROW_H))

const currentTitle = computed(() => chapter.value?.title || toc.value?.title || titleHint || '阅读')

const canPrev = computed(() => !!chapter.value && chapter.value.prev > 0)
const canNext = computed(() => !!chapter.value && chapter.value.next > 0)

const themeLabel = computed(() => ({ paper: '纸白', sepia: '米黄', dark: '夜间' }[theme.value] || '纸白'))

const styleVars = computed(() => ({
  '--reader-fs': `${fontSize.value}px`,
  '--reader-lh': String(lineHeight.value)
}))

let saveTimer: number | undefined

function toast(msg: string) {
  shelfMsg.value = msg
  window.setTimeout(() => {
    if (shelfMsg.value === msg) shelfMsg.value = ''
  }, 2400)
}

function persistPrefs() {
  // 隐私模式 / 存储被禁时 setItem 会抛：阅读偏好存不上不该打断阅读
  try {
    localStorage.setItem('bs.fontSize', String(fontSize.value))
    localStorage.setItem('bs.lineHeight', String(lineHeight.value))
    localStorage.setItem('bs.theme', theme.value)
  } catch {
    /* ignore */
  }
}

function scrollPct() {
  const el = scrollEl.value
  if (!el) return 0
  const max = el.scrollHeight - el.clientHeight
  if (max <= 0) return 0
  return Math.min(1, Math.max(0, el.scrollTop / max))
}

function scheduleProgress() {
  const bookId = shelfBookId.value
  if (!bookId || !chapter.value) return
  window.clearTimeout(saveTimer)
  saveTimer = window.setTimeout(() => {
    void saveProgress(bookId, {
      bookSourceId: chapter.value!.bookSourceId,
      chapterIdx: chapter.value!.idx,
      scrollPct: scrollPct()
    }).catch(() => {})
  }, 700)
}

async function loadToc(forceIdx = 0) {
  loadingToc.value = true
  errMsg.value = ''
  try {
    const data = await fetchToc(sourceId.value, {
      url: bookUrl.value || undefined,
      bsid: bsHint || undefined,
      title: titleHint || undefined
    })
    toc.value = data
    shelfBookId.value = data.bookId
    // 目录是从历史记录兜底来的：源站地址已经打不开，章节还能读，但新章可能抓不到。
    // 不把这件事说清楚，用户会以为「书还在、只是站点抽风」。
    staleNote.value = data.stale
      ? '源地址已打不开，显示的是上次的目录，已缓存章节仍可读。'
      : ''
    let start = 1
    // 换源跳进来的：直接落到同一章，别再从第一章重读
    if (forceIdx > 0) {
      start = forceIdx
    } else {
      // 已经在书架里的书：接着上次那章读
      try {
        const p = await getProgress(data.bookId)
        if (p && typeof p.chapterIdx === 'number' && p.chapterIdx > 0) {
          start = p.chapterIdx
          // 只记不改：等 openChapter 把正文渲染出来再按这个比例滚，不然高度还是 0
          if (typeof p.scrollPct === 'number' && p.scrollPct > 0) pendingPct = p.scrollPct
        }
      } catch {
        /* 没进度就从第一章开始，不用当错误 */
      }
    }
    await openChapter(start > 0 ? start : 1)
    void syncShelfState(data.bookId)
  } catch (e: any) {
    errMsg.value = e?.message || '拉取目录失败'
  } finally {
    loadingToc.value = false
  }
}

function syncTocViewport() {
  const el = tocListEl.value
  if (!el) return
  tocViewportH.value = el.clientHeight || tocViewportH.value
  tocScrollTop.value = el.scrollTop
}

function onTocScroll() {
  const el = tocListEl.value
  if (el) tocScrollTop.value = el.scrollTop
}

function scrollTocToActive(center = false) {
  const i = filteredChapters.value.findIndex((c) => c.idx === activeIdx.value)
  if (i < 0) return
  void nextTick(() => {
    const el = tocListEl.value
    if (!el) return
    const offset = center ? (el.clientHeight - TOC_ROW_H) / 2 : TOC_ROW_H
    el.scrollTop = Math.max(0, i * TOC_ROW_H - offset)
    tocScrollTop.value = el.scrollTop
  })
}

// 打不开时别让用户回首页重新打一遍书名：带上书名直接跳搜索页自动搜。
function searchElsewhere() {
  const q = (titleHint || toc.value?.title || '').trim()
  router.push({ name: 'search', query: q ? { q } : {} })
}

async function openChapter(idx: number) {
  if (!toc.value || loadingChapter.value) return
  loadingChapter.value = true
  chapterErr.value = ''
  activeIdx.value = idx
  try {
    const data = await fetchChapter(sourceId.value, toc.value.bookSourceId, idx)
    chapter.value = data
    activeIdx.value = data.idx
    skipNotice.value = data.notice || ''
    await nextTick()
    if (scrollEl.value) {
      // 从书架点进来：恢复上次的滚动位置；切章才回到章首
      const restore = pendingPct
      pendingPct = 0
      const max = scrollEl.value.scrollHeight - scrollEl.value.clientHeight
      scrollEl.value.scrollTop = restore > 0 && max > 0 ? Math.round(max * restore) : 0
    }
    scheduleProgress()
    // 目录里当前章滚进可视区
    scrollTocToActive()
  } catch (e: any) {
    chapterErr.value = e?.message || '这一章没取到'
  } finally {
    loadingChapter.value = false
  }
}

function go(idx: number) {
  if (idx < 1) return
  void openChapter(idx)
}

// 这一章抓不到 / 正文空白时，从候选源里找一本能读的。
// 找的是「同一章」：先按章节名精确对，对不上按章节序号对——换源不是为了从头读，
// 而是接着往下看，所以别的源里没有这一章就继续试下一个源。
async function switchSource() {
  if (!toc.value || switching.value) return
  const title = (toc.value.title || titleHint || '').trim()
  const want = chapter.value?.title || currentTitle.value
  const alts: AltSource[] = loadAlts(title).filter((a) => a.sourceId !== sourceId.value && a.bookUrl)
  if (!alts.length) {
    toastError('没有可换的书源，先回搜索页搜这本书')
    return
  }
  switching.value = true
  altTried.value = 0
  try {
    for (const alt of alts) {
      altTried.value++
      try {
        const t = await fetchToc(alt.sourceId, { url: alt.bookUrl })
        const hit = (t.chapters || []).find((c) => sameChapter(c.title, want))
        if (!hit) continue
        // 原地换源：同路由 push 不会重新挂载组件，直接改状态更稳
        sourceId.value = alt.sourceId
        bookUrl.value = alt.bookUrl || ''
        toc.value = t
        shelfBookId.value = t.bookId
        staleNote.value = ''
        skipNotice.value = ''
        await openChapter(hit.idx)
        toastSuccess(`已换到「${alt.sourceName || '其它源'}」，接着读这一章`)
        return
      } catch {
        /* 这个源打不开就试下一个，不打断用户 */
      }
    }
    toastError('其它源里也没有这一章，换个时间再试')
  } finally {
    switching.value = false
  }
}

async function onShelf() {
  if (!toc.value || inShelf.value) return
  try {
    const r = await addToShelf(toc.value.bookSourceId)
    shelfBookId.value = r.bookId
    inShelf.value = true
    toast(`已加入书架：${r.title}`)
    scheduleProgress()
  } catch (e: any) {
    toast(e?.message || '加入书架失败')
  }
}

// 打开阅读页时对一次书架：已经在架上的书，「加入书架」按钮不该还能点
async function syncShelfState(bookId: number) {
  try {
    const rows = await fetchShelf()
    inShelf.value = (rows.items ?? []).some((r: ShelfItem) => r.bookId === bookId)
  } catch {
    /* 查不到就按未加入处理，不影响读书 */
  }
}

function toggleTheme() {
  theme.value = theme.value === 'paper' ? 'sepia' : theme.value === 'sepia' ? 'dark' : 'paper'
  persistPrefs()
}

function bumpFont(delta: number) {
  fontSize.value = Math.min(30, Math.max(15, fontSize.value + delta))
  persistPrefs()
}

function bumpLine(delta: number) {
  lineHeight.value = Math.min(2.4, Math.max(1.5, Math.round((lineHeight.value + delta) * 10) / 10))
  persistPrefs()
}

function onKey(ev: KeyboardEvent) {
  const tag = (ev.target as HTMLElement)?.tagName
  if (tag === 'INPUT' || tag === 'TEXTAREA') return
  if (ev.key === 'ArrowLeft') go((chapter.value?.prev || 0) - 0 || activeIdx.value - 1)
  // 已经是最后一章就别再去请求 idx+1，那只会换回一个 400/404 的红字
  else if (ev.key === 'ArrowRight' && canNext.value) go(chapter.value!.next)
  // 目录抽屉只在没有弹窗开着时响应 Esc：弹窗（下载框之类）叠在阅读器上时，Esc 属于它
  else if (ev.key === 'Escape' && !hasDialogEsc()) tocOpen.value = false
}

onMounted(() => {
  if (!sourceId.value || (!bookUrl.value && !bsHint)) {
    errMsg.value = '缺少书籍参数，请从搜索结果重新进入'
    loadingToc.value = false
    return
  }
  void loadToc(startIdx)
  window.addEventListener('keydown', onKey)
  window.addEventListener('beforeunload', onUnload)
})

function onUnload() {
  const bookId = shelfBookId.value
  if (!bookId || !chapter.value) return
  const body = JSON.stringify({
    bookSourceId: chapter.value.bookSourceId,
    chapterIdx: chapter.value.idx,
    scrollPct: scrollPct()
  })
  // 关页面时用 keepalive 捎带一次，避免丢进度
  void fetch(`/api/v1/progress/${bookId}`, {
    method: 'PUT',
    keepalive: true,
    headers: {
      'Content-Type': 'application/json',
      Authorization: `Bearer ${localStorage.getItem('looksaver.token') || ''}`
    },
    body
  }).catch(() => {})
}

onBeforeUnmount(() => {
  onUnload()
  // 进度保存的 debounce 还挂着就立即落一次，别丢最后一次滚动位置
  if (saveTimer) window.clearTimeout(saveTimer)
  window.removeEventListener('keydown', onKey)
  window.removeEventListener('beforeunload', onUnload)
  document.body.style.overflow = ''
})

watch(filter, () => {
  tocScrollTop.value = 0
  if (tocListEl.value) tocListEl.value.scrollTop = 0
})

watch(tocOpen, (open) => {
  if (open) {
    void nextTick(() => {
      syncTocViewport()
      scrollTocToActive(true)
    })
  }
  // 移动端（≤860px）目录才是全屏抽屉，那时候才锁 body 防滚动穿透；
  // 桌面端目录是内嵌侧栏，正文本来就不在 body 上滚，不能跟着锁
  if (window.matchMedia('(max-width: 860px)').matches) {
    document.body.style.overflow = open ? 'hidden' : ''
  }
})

function back() {
  if (window.history.length > 1) router.back()
  else router.push('/')
}
</script>

<template>
  <div class="reader" :class="`t-${theme}`" :style="styleVars">
    <div class="bar">
      <button class="icon" type="button" title="返回" @click="back">←</button>
      <button class="icon toc-btn" type="button" title="目录" @click="tocOpen = !tocOpen">
        <span class="toc-glyph">☰</span>
        <span class="toc-word">目录</span>
      </button>
      <div class="bar-title">
        <strong>{{ toc?.title || titleHint || '阅读' }}</strong>
        <span v-if="toc?.author" class="bar-author">{{ toc.author }}</span>
      </div>

      <div class="bar-tools">
        <button class="icon" type="button" title="字小一点" @click="bumpFont(-1)">A−</button>
        <button class="icon" type="button" title="字大一点" @click="bumpFont(1)">A+</button>
        <button class="icon wide" type="button" title="行距" @click="bumpLine(0.1)">行距</button>
        <button class="icon wide" type="button" title="换配色" @click="toggleTheme">{{ themeLabel }}</button>
        <button class="icon wide" type="button" title="导出 TXT / EPUB" @click="exportOpen = true">
          导出
        </button>
        <button class="icon wide shelf" type="button" :disabled="inShelf" @click="onShelf">
          {{ inShelf ? '已在书架' : '加入书架' }}
        </button>
      </div>
    </div>

    <div v-if="shelfMsg" class="toast">{{ shelfMsg }}</div>

    <div class="stage">
      <aside class="toc" :class="{ open: tocOpen }">
        <div class="toc-head">
          <input v-model="filter" class="toc-filter" type="search" placeholder="搜章节名 / 章号" />
          <span class="toc-count">{{ toc?.chapters.length || 0 }} 章</span>
        </div>
        <div v-if="loadingToc" class="toc-hint">正在拉目录…</div>
        <div v-else-if="errMsg" class="toc-hint err">{{ errMsg }}</div>
        <div v-else ref="tocListEl" class="toc-list" @scroll.passive="onTocScroll">
          <div :style="{ height: `${tocPadTop}px` }" />
          <button
            v-for="c in tocRows"
            :key="c.idx"
            class="toc-item"
            :class="{ active: c.idx === activeIdx }"
            type="button"
            @click="openChapter(c.idx)"
          >
            <span class="toc-idx num">{{ c.idx }}</span>
            <span class="toc-title">{{ c.title }}</span>
          </button>
          <div :style="{ height: `${tocPadBottom}px` }" />
          <div v-if="!filteredChapters.length" class="toc-hint">没有匹配的章节</div>
        </div>
      </aside>

      <main ref="scrollEl" class="paper-pane" @scroll.passive="scheduleProgress">
        <article class="paper">
          <div v-if="loadingToc" class="skeleton">
            <div class="sk-line w60" />
            <div v-for="i in 8" :key="i" class="sk-line" />
          </div>

          <div v-else-if="errMsg" class="state">
            <h2>这本没打开</h2>
            <p>{{ errMsg }}</p>
            <p class="state-tip">
              源站可能改了版式或暂时不可达，用书名找别的来源。
            </p>
            <div class="state-acts">
              <button class="cta" type="button" @click="searchElsewhere">用《{{ titleHint || '这本书' }}》找其它来源</button>
              <button class="cta ghost" type="button" @click="router.push('/')">回到搜索</button>
            </div>
          </div>

          <template v-else>
            <header class="ch-head">
              <h1>{{ currentTitle }}</h1>
              <p class="ch-meta">
                <span v-if="chapter" class="num">{{ chapter.idx }} / {{ chapter.total }}</span>
                <span v-if="chapter?.cached" class="cached">本地缓存</span>
              </p>
            </header>

            <div v-if="staleNote" class="skip-note">
              <span>{{ staleNote }}</span>
              <button class="note-x" type="button" @click="staleNote = ''">知道了</button>
            </div>

            <div v-if="skipNotice" class="skip-note">
              <span>{{ skipNotice }}</span>
              <button class="note-x" type="button" @click="skipNotice = ''">知道了</button>
            </div>

            <div v-if="chapterErr" class="state inline">
              <p>{{ chapterErr }}</p>
              <div class="state-acts">
                <button class="cta sm" type="button" @click="openChapter(activeIdx)">重试这一章</button>
                <button class="cta ghost sm" type="button" :disabled="switching" @click="switchSource">
                  {{ switching ? `正在试其它源…（${altTried}）` : '换个源读这一章' }}
                </button>
              </div>
            </div>
            <div v-else-if="loadingChapter && !paragraphs.length" class="skeleton">
              <div v-for="i in 6" :key="i" class="sk-line" />
            </div>
            <div v-else-if="junkContent" class="state inline">
              <p>这一章抓回来的是源站的提示文字（网址 / “请记住本书首发”），不是正文。</p>
              <div class="state-acts">
                <button class="cta sm" type="button" @click="openChapter(activeIdx)">重试这一章</button>
                <button class="cta ghost sm" type="button" :disabled="switching" @click="switchSource">
                  {{ switching ? `正在试其它源…（${altTried}）` : '换个源读这一章' }}
                </button>
              </div>
            </div>
            <div v-else class="content" :class="{ dim: loadingChapter }">
              <p v-for="(p, i) in paragraphs" :key="i">{{ p }}</p>
              <div v-if="!paragraphs.length" class="empty">
                <p>这一章正文是空的，可能源站改版了。</p>
                <button class="cta ghost sm" type="button" :disabled="switching" @click="switchSource">
                  {{ switching ? `正在试其它源…（${altTried}）` : '换个源读这一章' }}
                </button>
              </div>
            </div>

            <footer class="ch-foot">
              <button class="cta ghost" type="button" :disabled="!canPrev" @click="go(chapter!.prev)">
                ← 上一章
              </button>
              <button class="cta" type="button" :disabled="!canNext" @click="go(chapter!.next)">
                下一章 →
              </button>
            </footer>
          </template>
        </article>
      </main>
    </div>

    <div v-if="tocOpen" class="scrim" @click="tocOpen = false" />

    <ExportDialog
      v-if="exportOpen && toc"
      :book-source-id="toc.bookSourceId"
      :title="toc.title"
      @close="exportOpen = false"
    />
  </div>
</template>

<style scoped>
.reader {
  --paper-bg: #fbf8f2;
  --paper-ink: #23211d;
  --paper-ink-2: #6b6459;
  min-height: 100vh;
  background: var(--paper-bg);
  color: var(--paper-ink);
  display: flex;
  flex-direction: column;
}

.t-sepia {
  --paper-bg: #f4ecdc;
  --paper-ink: #35302a;
  --paper-ink-2: #7a7060;
}

.t-dark {
  --paper-bg: #16181b;
  --paper-ink: #cfccc4;
  --paper-ink-2: #8d8a83;
}

.bar {
  position: sticky;
  top: 0;
  z-index: 10;
  display: flex;
  align-items: center;
  gap: var(--sp-3);
  padding: var(--sp-2) var(--sp-4);
  background: var(--paper-bg);
  border-bottom: 1px solid color-mix(in srgb, var(--paper-ink) 10%, transparent);
  backdrop-filter: blur(8px);
}

.icon {
  border: 1px solid color-mix(in srgb, var(--paper-ink) 18%, transparent);
  background: transparent;
  color: var(--paper-ink);
  border-radius: var(--r-6);
  padding: 4px 9px;
  font-size: var(--fz-body-s);
  cursor: pointer;
  line-height: 1.5;
}

.icon:hover {
  border-color: color-mix(in srgb, var(--paper-ink) 40%, transparent);
}

.icon.wide {
  letter-spacing: 0.04em;
}

.icon.shelf {
  background: var(--accent);
  border-color: var(--accent);
  color: var(--accent-ink);
}

/* 已经在书架：按钮退成普通文字按钮，别再用主色催着点 */
.icon.shelf:disabled {
  background: transparent;
  border-color: color-mix(in srgb, var(--paper-ink) 18%, transparent);
  color: var(--paper-ink-2);
  cursor: default;
}

.toc-btn {
  display: inline-flex;
  align-items: center;
  gap: 6px;
}

.bar-title {
  display: flex;
  align-items: baseline;
  gap: var(--sp-3);
  min-width: 0;
}

.bar-title strong {
  font-family: var(--font-serif);
  font-size: var(--fz-h3);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.bar-author {
  font-size: var(--fz-caption);
  color: var(--paper-ink-2);
  white-space: nowrap;
}

.bar-tools {
  margin-left: auto;
  display: flex;
  gap: var(--sp-2);
}

.toast {
  position: fixed;
  left: 50%;
  top: 64px;
  transform: translateX(-50%);
  z-index: 40;
  background: var(--ink);
  color: #fff;
  padding: 7px 16px;
  border-radius: 999px;
  font-size: var(--fz-body-s);
  box-shadow: var(--shadow-md);
}

.stage {
  flex: 1;
  display: grid;
  grid-template-columns: 268px 1fr;
  min-height: 0;
}

.toc {
  border-right: 1px solid color-mix(in srgb, var(--paper-ink) 10%, transparent);
  display: flex;
  flex-direction: column;
  max-height: calc(100vh - 46px);
  position: sticky;
  top: 46px;
  overflow: hidden;
}

.toc-head {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  padding: var(--sp-3);
  border-bottom: 1px solid color-mix(in srgb, var(--paper-ink) 8%, transparent);
}

.toc-filter {
  flex: 1;
  min-width: 0;
  border: 1px solid color-mix(in srgb, var(--paper-ink) 16%, transparent);
  background: color-mix(in srgb, var(--paper-bg) 70%, #fff 30%);
  color: var(--paper-ink);
  border-radius: var(--r-6);
  padding: 5px 8px;
  font-size: var(--fz-body-s);
  outline: none;
}

.toc-count {
  font-size: var(--fz-caption);
  color: var(--paper-ink-2);
  white-space: nowrap;
}

.toc-list {
  overflow-y: auto;
  padding: var(--sp-2) 0 var(--sp-6);
}

.toc-item {
  width: 100%;
  height: 33px;
  box-sizing: border-box;
  display: flex;
  gap: var(--sp-2);
  align-items: baseline;
  padding: 6px var(--sp-3);
  border: 0;
  background: transparent;
  color: var(--paper-ink-2);
  text-align: left;
  font-size: var(--fz-body-s);
  cursor: pointer;
  line-height: 1.5;
}

.toc-item:hover {
  background: color-mix(in srgb, var(--paper-ink) 5%, transparent);
  color: var(--paper-ink);
}

.toc-item.active {
  color: var(--accent);
  background: color-mix(in srgb, var(--accent) 10%, transparent);
  font-weight: 600;
}

.toc-idx {
  flex: 0 0 34px;
  font-size: 11px;
  color: color-mix(in srgb, var(--paper-ink) 45%, transparent);
}

.toc-title {
  flex: 1;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.toc-hint {
  padding: var(--sp-4);
  font-size: var(--fz-body-s);
  color: var(--paper-ink-2);
}

.toc-hint.err {
  color: var(--warn);
}

.paper-pane {
  overflow-y: auto;
  max-height: calc(100vh - 46px);
}

.paper {
  max-width: 720px;
  margin: 0 auto;
  padding: var(--sp-10) var(--sp-6) var(--sp-14);
}

.ch-head h1 {
  font-family: var(--font-serif);
  font-size: calc(var(--reader-fs) + 7px);
  line-height: 1.4;
  margin: 0 0 var(--sp-2);
}

.ch-meta {
  display: flex;
  gap: var(--sp-3);
  font-size: var(--fz-caption);
  color: var(--paper-ink-2);
  margin: 0 0 var(--sp-8);
}

.cached {
  color: var(--ok);
}

.content {
  font-family: var(--font-serif);
  font-size: var(--reader-fs);
  line-height: var(--reader-lh);
  letter-spacing: 0.01em;
  transition: opacity 120ms ease;
}

.content.dim {
  opacity: 0.35;
}

.content p {
  margin: 0 0 calc(var(--reader-fs) * 0.85);
  text-indent: 2em;
  text-align: justify;
}

.empty {
  color: var(--paper-ink-2);
  text-indent: 0;
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: var(--sp-3);
}

.empty .cta {
  text-indent: 0;
}

.ch-foot {
  display: flex;
  justify-content: space-between;
  gap: var(--sp-4);
  margin-top: var(--sp-10);
  padding-top: var(--sp-6);
  border-top: 1px solid color-mix(in srgb, var(--paper-ink) 10%, transparent);
}

.cta {
  border: 1px solid var(--accent);
  background: var(--accent);
  color: var(--accent-ink);
  padding: 8px 18px;
  border-radius: var(--r-6);
  font-size: var(--fz-body-s);
  cursor: pointer;
}

.cta.ghost {
  background: transparent;
  color: var(--paper-ink);
  border-color: color-mix(in srgb, var(--paper-ink) 22%, transparent);
}

.state-acts {
  display: flex;
  gap: var(--sp-3);
  flex-wrap: wrap;
  margin-top: var(--sp-3);
}

.cta.sm {
  padding: 5px 12px;
}

.cta[disabled] {
  opacity: 0.4;
  cursor: not-allowed;
}

.state {
  padding: var(--sp-10) 0;
}

/* 跳章提示：低调但不能看不见，用户需要知道「这不是我点的那一章」 */
.skip-note {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--sp-4);
  margin: 0 0 var(--sp-6);
  padding: var(--sp-3) var(--sp-4);
  border: 1px solid var(--line);
  border-left: 3px solid var(--warn);
  border-radius: var(--r-8);
  background: var(--surface-2);
  font-size: var(--fz-body-s);
  color: var(--ink-2);
}

.skip-note .note-x {
  flex: none;
  border: none;
  background: none;
  padding: 0;
  color: var(--warn);
  font-size: var(--fz-body-s);
  cursor: pointer;
}

.state.inline {
  padding: var(--sp-6) 0;
}

.state h2 {
  font-family: var(--font-serif);
  margin: 0 0 var(--sp-3);
}

.state p {
  color: var(--paper-ink-2);
  font-size: var(--fz-body-s);
  margin: 0 0 var(--sp-3);
}

.state-tip {
  color: var(--ink-3);
}

.skeleton {
  padding-top: var(--sp-4);
}

.sk-line {
  height: 14px;
  border-radius: 3px;
  margin-bottom: 14px;
  background: color-mix(in srgb, var(--paper-ink) 8%, transparent);
  animation: pulse 1.2s ease-in-out infinite;
}

.sk-line.w60 {
  width: 60%;
  height: 22px;
}

@keyframes pulse {
  0%,
  100% {
    opacity: 0.55;
  }
  50% {
    opacity: 1;
  }
}

.scrim {
  display: none;
}

@media (max-width: 860px) {
  .stage {
    grid-template-columns: 1fr;
  }

  .toc-btn .toc-word {
    display: none;
  }

  /* 移动端以前把行距和配色直接 display:none 藏掉了，晚上看书切不了夜间模式也没法调行距 */
  .bar {
    gap: var(--sp-2);
    padding: var(--sp-2) var(--sp-3);
  }

  .bar-author {
    display: none;
  }

  .bar-title strong {
    font-size: var(--fz-body);
  }

  .bar-tools {
    gap: 4px;
  }

  .bar-tools .icon {
    padding: 3px 6px;
    font-size: 12px;
  }

  .toc {
    position: fixed;
    top: 0;
    left: 0;
    bottom: 0;
    width: 82vw;
    max-width: 320px;
    max-height: none;
    z-index: 30;
    background: var(--paper-bg);
    transform: translateX(-102%);
    transition: transform 160ms ease;
  }

  .toc.open {
    transform: none;
    box-shadow: var(--shadow-md);
  }

  .scrim {
    display: block;
    position: fixed;
    inset: 0;
    background: rgba(0, 0, 0, 0.28);
    z-index: 25;
  }

  .paper {
    padding: var(--sp-6) var(--sp-4) var(--sp-10);
  }

  .paper-pane {
    max-height: none;
  }
}
</style>
