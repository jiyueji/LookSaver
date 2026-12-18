<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import AppButton from '../components/AppButton.vue'
import DownloadDialog from '../components/DownloadDialog.vue'
import TransferDialog from '../components/TransferDialog.vue'
import { imgUrl, downloadExport, createExportFromSource, fetchExport, fetchSearchBook, type SearchBook } from '../api/client'
import { getCachedBook } from '../lib/bookStore'
import { toastError, toastSuccess } from '../lib/toast'
import { canTransfer, driveOf, shareCopyText } from '../utils/shareLink'

const route = useRoute()
const router = useRouter()
const key = computed(() => String(route.params.key || ''))
// 先用本机缓存秒开；缓存没有（换设备/清过 localStorage）再回查服务端最近搜索结果。
const book = ref<SearchBook | null>(null)
const bookLoading = ref(true)

async function loadBook() {
  bookLoading.value = true
  const cached = getCachedBook(key.value)
  if (cached) {
    book.value = cached
    bookLoading.value = false
    return
  }
  try {
    book.value = await fetchSearchBook(key.value)
  } catch {
    book.value = null
  } finally {
    bookLoading.value = false
  }
}

onMounted(loadBook)
watch(key, () => void loadBook())

const coverBroken = ref(false)
const downloadFor = ref<SearchBook | null>(null)
const transferFor = ref<SearchBook | null>(null)
const busyKey = ref('')

// 只为了在详情页顶部标个「这条链接是哪个网盘」
function hostOf(url: string): string {
  try {
    return new URL(url).host
  } catch {
    return '网盘链接'
  }
}

function sleep(ms: number) {
  return new Promise((r) => setTimeout(r, ms))
}

function readSource(s: SearchBook['sources'][number]) {
  if (!s.sourceId || !s.bookUrl) {
    toastError('这个来源没有可读地址')
    return
  }
  router.push({
    name: 'reader',
    query: {
      source: String(s.sourceId),
      url: s.bookUrl,
      title: book.value?.title || ''
    }
  })
}

let pollToken = 0
onBeforeUnmount(() => {
  // 离开详情页时让还在跑的导出轮询下一轮直接退出
  pollToken++
})

async function pickFormat(fmt: 'txt' | 'epub') {
  const b = downloadFor.value
  downloadFor.value = null
  if (!b) return
  const src = pickSource(b)
  if (!src) {
    toastError('这本书没有可导出的书源')
    return
  }
  busyKey.value = b.key
  try {
    const job = await createExportFromSource({
      sourceId: src.sourceId,
      bookUrl: src.bookUrl || '',
      format: fmt,
      title: b.title,
      author: b.author
    })
    toastSuccess(`《${b.title}》开始导出（任务 #${job.jobId}），好了会自动下载`)
    // 导出是后台任务：这里轮询到 done 再落盘，别让用户去任务页盯着
    const token = ++pollToken
    const started = Date.now()
    while (Date.now() - started < 20 * 60 * 1000 && token === pollToken) {
      await sleep(2500)
      if (token !== pollToken) return
      const j = await fetchExport(job.jobId)
      if (j.status === 'done') {
        await downloadExport(job.jobId, j.fileName || `${b.title}.${fmt}`)
        toastSuccess(`《${b.title}》已下载到本机`)
        return
      }
      if (j.status === 'failed') {
        toastError(`导出失败：${j.error || '未知原因'}`)
        return
      }
    }
    toastError('导出还在后台跑，去「任务」里看进度并手动下载')
  } catch (e: any) {
    toastError(e?.message || '导出失败')
  } finally {
    busyKey.value = ''
  }
}

function pickSource(b: SearchBook) {
  return b.sources?.find((s) => s.sourceId > 0 && s.bookUrl) || null
}

function copyShare() {
  const url = book.value?.shareUrl
  if (!url) return
  const text = shareCopyText(url, book.value?.passcode)
  navigator.clipboard
    ?.writeText(text)
    .then(() => toastSuccess(book.value?.passcode ? '链接和提取码已复制' : '链接已复制'))
    .catch(() => toastError('复制失败，手动选一下吧：' + text))
}

function openOriginal() {
  const url = book.value?.shareUrl
  if (!url) return
  window.open(url, '_blank', 'noopener')
}
</script>

<template>
  <div class="detail">
    <button class="back" type="button" @click="router.back()">← 返回</button>

    <div v-if="bookLoading" class="missing">
      <p>正在找这本书的详情…</p>
    </div>

    <div v-else-if="!book" class="missing">
      <p>找不到这本书的详情（可能超过了最近 300 本的缓存范围）。</p>
      <AppButton @click="router.push({ name: 'search' })">回找书页重新搜一次</AppButton>
    </div>

    <template v-else>
      <section class="hero">
        <div class="cover">
          <img
            v-if="book.cover && !coverBroken"
            :src="imgUrl(book.cover)"
            :alt="book.title"
            @error="coverBroken = true"
          />
          <div v-else class="cover-fallback">{{ book.title.slice(0, 4) }}</div>
        </div>
        <div class="head">
          <h1>{{ book.title }}</h1>
          <p class="meta">
            <span v-if="book.author">{{ book.author }}</span>
            <span v-if="book.sources?.length" class="num">{{ book.sources.length }} 个书源</span>
            <span v-if="book.shareUrl" class="num">{{ hostOf(book.shareUrl) }}</span>
          </p>
          <p class="intro">{{ book.intro || '暂无简介' }}</p>
          <div class="acts">
            <AppButton
              v-if="pickSource(book)"
              variant="primary"
              size="sm"
              @click="readSource(pickSource(book)!)"
            >
              在线阅读
            </AppButton>
            <AppButton
              size="sm"
              :disabled="!pickSource(book) || busyKey === book.key"
              :title="pickSource(book) ? '导出 TXT / EPUB 后下载' : '没有可导出的书源'"
              @click="downloadFor = book"
            >
              {{ busyKey === book.key ? '导出中…' : '下载' }}
            </AppButton>
            <AppButton
              v-if="book.shareUrl && canTransfer(book.shareUrl)"
              size="sm"
              @click="transferFor = book"
            >
              转存网盘
            </AppButton>
            <AppButton
              v-else-if="book.shareUrl && !driveOf(book.shareUrl)"
              size="sm"
              title="频道附件只能在原帖里下载"
              @click="openOriginal"
            >
              打开频道原帖
            </AppButton>
            <AppButton
              v-else-if="book.shareUrl"
              size="sm"
              :title="`${driveOf(book.shareUrl)}还没接转存，复制链接自己保存`"
              @click="copyShare"
            >
              复制链接{{ book.passcode ? '和提取码' : '' }}
            </AppButton>
          </div>
        </div>
      </section>

      <section class="block">
        <h2>书源</h2>
        <p v-if="!book.sources?.length" class="muted">这本书只以网盘分享存在，没有在线书源。</p>
        <ul v-else class="src-list">
          <li v-for="s in book.sources" :key="s.sourceName + (s.bookUrl || '')">
            <div class="src-main">
              <span class="src-name">{{ s.sourceName }}</span>
              <span v-if="s.latestChapter" class="src-latest">最新：{{ s.latestChapter }}</span>
            </div>
            <AppButton
              size="sm"
              :disabled="!s.sourceId || !s.bookUrl"
              :title="s.bookUrl ? '从这个源打开' : '这个源没给书籍地址'"
              @click="readSource(s)"
            >
              读这本
            </AppButton>
          </li>
        </ul>
      </section>

      <section v-if="book.shareUrl" class="block">
        <h2>{{ driveOf(book.shareUrl) ? '网盘分享' : '频道附件' }}</h2>
        <div class="share-row">
          <code class="share-url">{{ book.shareUrl }}</code>
          <button class="mini" type="button" @click="copyShare">复制</button>
        </div>
        <p v-if="book.passcode" class="muted">提取码：<code>{{ book.passcode }}</code></p>
        <p class="muted">
          {{
            canTransfer(book.shareUrl)
              ? '转存到自己的网盘，或下载到本机。'
              : `复制链接和提取码，去${driveOf(book.shareUrl) || '网盘'}里打开就能保存。`
          }}
        </p>
      </section>
    </template>

    <DownloadDialog
      v-if="downloadFor"
      :title="downloadFor.title"
      @close="downloadFor = null"
      @pick="pickFormat"
    />
    <TransferDialog
      v-if="transferFor?.shareUrl"
      :title="transferFor.title"
      :share-url="transferFor.shareUrl"
      :passcode="transferFor.passcode || ''"
      :offers="transferFor.offers"
      @close="transferFor = null"
    />
  </div>
</template>

<style scoped>
.detail {
  max-width: 860px;
  margin: 0 auto;
}

.back {
  border: 1px solid var(--line);
  background: transparent;
  color: var(--ink-2);
  font-size: var(--fz-body-s);
  padding: 5px 12px;
  border-radius: var(--r-6);
  cursor: pointer;
  margin-bottom: var(--sp-5);
}

.back:hover {
  border-color: var(--ink-3);
  color: var(--ink);
}

.missing {
  padding: var(--sp-10);
  text-align: center;
  border: 1px dashed var(--line);
  border-radius: var(--r-8);
}

.hero {
  display: grid;
  grid-template-columns: 132px 1fr;
  gap: var(--sp-6);
  padding: var(--sp-6);
  background: var(--surface);
  border: 1px solid var(--line);
  border-radius: var(--r-8);
}

.cover {
  width: 132px;
  height: 180px;
  border-radius: var(--r-6);
  overflow: hidden;
  background: var(--surface-2);
  border: 1px solid var(--line-2);
}

.cover img {
  width: 100%;
  height: 100%;
  object-fit: cover;
  display: block;
}

.cover-fallback {
  width: 100%;
  height: 100%;
  display: flex;
  align-items: center;
  justify-content: center;
  font-family: var(--font-serif);
  color: var(--ink-3);
  writing-mode: vertical-rl;
  letter-spacing: 0.12em;
}

.head h1 {
  margin: 0 0 var(--sp-2);
  font-family: var(--font-serif);
  font-size: var(--fz-h1);
}

.meta {
  margin: 0 0 var(--sp-3);
  display: flex;
  gap: var(--sp-4);
  color: var(--ink-3);
  font-size: var(--fz-body-s);
}

.intro {
  margin: 0 0 var(--sp-4);
  color: var(--ink-2);
  line-height: 1.75;
  font-size: var(--fz-body-s);
}

.acts {
  display: flex;
  gap: var(--sp-3);
  flex-wrap: wrap;
}

.block {
  margin-top: var(--sp-6);
  padding: var(--sp-6);
  background: var(--surface);
  border: 1px solid var(--line);
  border-radius: var(--r-8);
}

.block h2 {
  margin: 0 0 var(--sp-4);
  font-family: var(--font-serif);
  font-size: var(--fz-h3);
}

.muted {
  color: var(--ink-3);
  font-size: var(--fz-body-s);
  line-height: 1.7;
  margin: var(--sp-2) 0 0;
}

.src-list {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: var(--sp-3);
}

.src-list li {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--sp-4);
  padding: var(--sp-3);
  border: 1px solid var(--line-2);
  border-radius: var(--r-6);
}

.src-main {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}

.src-name {
  font-size: var(--fz-body-s);
  color: var(--ink);
}

.src-latest {
  font-size: var(--fz-caption);
  color: var(--ink-3);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.share-row {
  display: flex;
  align-items: center;
  gap: var(--sp-3);
  flex-wrap: wrap;
}

.share-url {
  font-size: var(--fz-caption);
  color: var(--ink-2);
  background: var(--surface-2);
  padding: 6px 10px;
  border-radius: var(--r-6);
  word-break: break-all;
}

.mini {
  border: 1px solid var(--line);
  background: transparent;
  color: var(--ink-2);
  font-size: var(--fz-caption);
  padding: 3px 10px;
  border-radius: var(--r-6);
  cursor: pointer;
}
</style>
