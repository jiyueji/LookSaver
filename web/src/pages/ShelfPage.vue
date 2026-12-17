<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import AppButton from '../components/AppButton.vue'
import ActivityBar from '../components/ActivityBar.vue'
import EmptyState from '../components/EmptyState.vue'
import { fetchShelf, imgUrl, removeFromShelf, type ShelfItem } from '../api/client'
import { confirm } from '../lib/confirm'

const router = useRouter()
const items = ref<ShelfItem[]>([])
const loading = ref(true)
const error = ref('')
const busyId = ref<number | null>(null)

const reading = computed(() => items.value.filter((b) => b.chapterIdx > 0))

const q = ref('')
const sortBy = ref<'recent' | 'progress' | 'title'>('recent')

function stamp(b: ShelfItem) {
  const t = Date.parse(b.lastReadAt || b.addedAt || '')
  return Number.isNaN(t) ? 0 : t
}

// 书架一多就找不到书：搜索按书名/作者/来源名匹配，排序默认「最近在读」。
const visible = computed(() => {
  const kw = q.value.trim().toLowerCase()
  const list = kw
    ? items.value.filter((b) =>
        [b.title, b.author || '', b.sourceName].some((s) => s.toLowerCase().includes(kw))
      )
    : items.value.slice()
  return list.sort((a, b) => {
    if (sortBy.value === 'title') return a.title.localeCompare(b.title, 'zh-CN')
    if (sortBy.value === 'progress') {
      const pa = a.chapterCount ? a.chapterIdx / a.chapterCount : 0
      const pb = b.chapterCount ? b.chapterIdx / b.chapterCount : 0
      return pb - pa
    }
    return stamp(b) - stamp(a)
  })
})

async function load() {
  loading.value = true
  error.value = ''
  try {
    const r = await fetchShelf()
    items.value = r.items || []
  } catch (e: any) {
    error.value = e?.message || '书架读取失败'
  } finally {
    loading.value = false
  }
}

function open(b: ShelfItem) {
  router.push({
    name: 'reader',
    query: {
      source: String(b.sourceId || ''),
      bsid: String(b.bookSourceId || ''),
      url: b.bookUrl || '',
      title: b.title
    }
  })
}

async function drop(b: ShelfItem) {
  // 移出会丢掉这本书记的阅读进度，重新加回来是从头开始，值得问一句
  const ok = await confirm({
    title: `把《${b.title}》移出书架？`,
    message: '阅读进度会一起清掉，重新加回来得从第一章读。',
    okText: '移出',
    danger: true
  })
  if (!ok) return
  busyId.value = b.bookId
  try {
    await removeFromShelf(b.bookId)
    items.value = items.value.filter((x) => x.bookId !== b.bookId)
  } catch (e: any) {
    error.value = e?.message || '移出书架失败'
  } finally {
    busyId.value = null
  }
}

function pct(b: ShelfItem) {
  if (!b.chapterCount) return 0
  return Math.min(100, Math.round((b.chapterIdx / b.chapterCount) * 100))
}

onMounted(() => void load())
</script>

<template>
  <section class="head">
    <div>
      <h1>书架</h1>
      <p class="muted">
        共 <span class="num">{{ items.length }}</span> 本，在读 <span class="num">{{ reading.length }}</span> 本。
      </p>
    </div>
    <AppButton size="sm" :disabled="loading" @click="load">刷新</AppButton>
  </section>

  <ActivityBar kind="book" />

  <section v-if="error" class="state">
    <p>{{ error }}</p>
    <AppButton size="sm" @click="load">重试</AppButton>
  </section>

  <section v-else-if="loading" class="grid">
    <div v-for="i in 4" :key="i" class="card sk" />
  </section>

  <EmptyState
    v-else-if="!items.length"
    title="书架还是空的"
    desc="搜到书后点「在线阅读」，在阅读页点「加入书架」。"
  />

  <section v-else class="shelf">
    <div class="tools">
      <input v-model="q" class="q" type="search" placeholder="搜书名、作者或来源" />
      <select v-model="sortBy" class="sort">
        <option value="recent">最近在读</option>
        <option value="progress">进度最多</option>
        <option value="title">按书名</option>
      </select>
      <span class="muted small">
        显示 <span class="num">{{ visible.length }}</span> / {{ items.length }} 本
      </span>
    </div>

    <p v-if="!visible.length" class="state empty inner">
      没有匹配「{{ q }}」的书。
    </p>

  <div v-else class="grid">
    <article
      v-for="b in visible"
      :key="b.bookId"
      class="card"
      role="button"
      tabindex="0"
      :aria-label="b.title"
      @click="open(b)"
      @keydown.enter.prevent="open(b)"
      @keydown.space.prevent="open(b)"
    >
      <div class="cover">
        <img
          v-if="b.cover"
          :src="imgUrl(b.cover)"
          :alt="b.title"
          loading="lazy"
          @error="($event.target as HTMLImageElement).style.display = 'none'"
        />
        <span class="cover-word">{{ b.title.slice(0, 4) }}</span>
      </div>

      <div class="meta">
        <h3 class="title">{{ b.title }}</h3>
        <p class="byline">
          <span v-if="b.author">{{ b.author }}</span>
          <span class="src">{{ b.sourceName }}</span>
        </p>
        <p class="progress">
          <span class="num">{{ b.chapterIdx }} / {{ b.chapterCount || '?' }} 章</span>
          <span v-if="b.latestChapter" class="latest">最新：{{ b.latestChapter }}</span>
        </p>
        <div class="bar"><i :style="{ width: pct(b) + '%' }" /></div>
        <div class="acts" @click.stop>
          <AppButton variant="primary" size="sm" @click="open(b)">继续读</AppButton>
          <button class="link" type="button" :disabled="busyId === b.bookId" @click="drop(b)">
            {{ busyId === b.bookId ? '移除中…' : '移出' }}
          </button>
        </div>
      </div>
    </article>
  </div>
  </section>
</template>

<style scoped>
.head {
  display: flex;
  align-items: flex-end;
  justify-content: space-between;
  gap: var(--sp-4);
  margin-bottom: var(--sp-8);
}

h1 {
  font-family: var(--font-serif);
  font-size: var(--fz-h1);
  margin: 0 0 var(--sp-2);
}

.muted {
  color: var(--ink-3);
  font-size: var(--fz-body-s);
  margin: 0;
}

.grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(320px, 1fr));
  gap: var(--sp-4);
}

.card {
  display: grid;
  grid-template-columns: 76px 1fr;
  gap: var(--sp-4);
  padding: var(--sp-4);
  background: var(--surface);
  border: 1px solid var(--line);
  border-radius: var(--r-8);
}

.card.sk {
  height: 150px;
  background: var(--surface-2);
  border-style: dashed;
}

.cover {
  width: 76px;
  height: 106px;
  border-radius: var(--r-6);
  overflow: hidden;
  background: var(--surface-2);
  border: 1px solid var(--line-2);
  position: relative;
  cursor: pointer;
}

.cover img {
  width: 100%;
  height: 100%;
  object-fit: cover;
  display: block;
}

.cover-word {
  position: absolute;
  inset: 0;
  display: flex;
  align-items: center;
  justify-content: center;
  font-family: var(--font-serif);
  font-size: var(--fz-body-s);
  color: var(--ink-3);
  text-align: center;
  padding: 4px;
}

.meta {
  min-width: 0;
}

.title {
  font-family: var(--font-serif);
  font-size: var(--fz-h3);
  margin: 0 0 var(--sp-1);
  cursor: pointer;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.byline {
  display: flex;
  gap: var(--sp-2);
  margin: 0 0 var(--sp-2);
  font-size: var(--fz-caption);
  color: var(--ink-3);
}

.src {
  color: var(--accent);
}

.progress {
  display: flex;
  flex-wrap: wrap;
  gap: var(--sp-2);
  margin: 0 0 var(--sp-2);
  font-size: var(--fz-caption);
  color: var(--ink-2);
}

.latest {
  color: var(--ink-3);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.bar {
  height: 3px;
  background: var(--line-2);
  border-radius: 2px;
  overflow: hidden;
  margin-bottom: var(--sp-3);
}

.bar i {
  display: block;
  height: 100%;
  background: var(--accent);
}

.acts {
  display: flex;
  align-items: center;
  gap: var(--sp-3);
}

.link {
  border: 0;
  background: transparent;
  color: var(--ink-3);
  font-size: var(--fz-caption);
  cursor: pointer;
  padding: 0;
}

.link:hover {
  color: var(--warn);
}

.state {
  padding: var(--sp-10) 0;
  color: var(--ink-2);
}

.state h2 {
  font-family: var(--font-serif);
  color: var(--ink);
  font-size: var(--fz-h2);
  margin: 0 0 var(--sp-2);
}

.state p {
  font-size: var(--fz-body-s);
  margin: 0 0 var(--sp-3);
}

.tools {
  display: flex;
  align-items: center;
  gap: var(--sp-3);
  margin-bottom: var(--sp-4);
  flex-wrap: wrap;
}

.q {
  flex: 1 1 220px;
  max-width: 320px;
  height: 34px;
  padding: 0 var(--sp-3);
  border: 1px solid var(--line);
  border-radius: var(--r-6);
  background: var(--surface);
  color: var(--ink);
  font-size: var(--fz-body-s);
}

.sort {
  height: 34px;
  padding: 0 var(--sp-2);
  border: 1px solid var(--line);
  border-radius: var(--r-6);
  background: var(--surface);
  color: var(--ink);
  font-size: var(--fz-body-s);
}

.small {
  font-size: var(--fz-caption);
}

.state.inner {
  padding: var(--sp-8) 0;
}
</style>
