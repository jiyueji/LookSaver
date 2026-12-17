<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import AppButton from '../components/AppButton.vue'
import { discover, imgUrl, type DiscoverItem } from '../api/client'
import { toastError, toastInfo } from '../lib/toast'

// 发现页只做一件事：告诉你「最近有什么值得搜」。
// 数据默认来自豆瓣热门榜（不用配 key），配了 TMDB 的人可以在设置里切回 TMDB。
// 点一张海报不是直接播（手里只有榜单 ID，没有片源），
// 而是把标题带回去搜一遍——这样点进来的人一定拿得到能看的结果。

const router = useRouter()

const kind = ref<'all' | 'movie' | 'tv'>('all')
const page = ref(1)
const items = ref<DiscoverItem[]>([])
const loading = ref(true)
const ready = ref(true)
const hint = ref('')
const source = ref<'douban' | 'tmdb' | 'off'>('douban')
const broken = ref<Record<number, boolean>>({})

const tabs: { key: 'all' | 'movie' | 'tv'; label: string }[] = [
  { key: 'all', label: '都在追' },
  { key: 'movie', label: '电影' },
  { key: 'tv', label: '剧集' }
]

async function load(append = false) {
  loading.value = true
  try {
    const r = await discover(kind.value, page.value)
    ready.value = r.ready
    hint.value = r.hint || ''
    source.value = r.source || 'douban'
    items.value = append ? [...items.value, ...r.items] : r.items
  } catch (e: any) {
    toastError(e?.message || '取不到推荐')
  } finally {
    loading.value = false
  }
}

function switchKind(k: 'all' | 'movie' | 'tv') {
  if (k === kind.value) return
  kind.value = k
  page.value = 1
  void load()
}

function nextPage() {
  page.value += 1
  void load(true)
}

function searchIt(it: DiscoverItem) {
  // 带上年份能明显减少同名误命中
  const q = it.year ? `${it.title}` : it.title
  toastInfo(`去搜索《${it.title}》，从结果里挑源`)
  void router.push({ path: '/', query: { q, y: String(it.year || '') } })
}

// 首屏自己拉一次：这个页面没有搜索框，不主动拉就永远是骨架
onMounted(() => {
  void load()
})
</script>

<template>
  <section class="page">
    <header class="hd">
      <div>
        <h1>发现</h1>
      </div>
      <div class="tabs">
        <button
          v-for="t in tabs"
          :key="t.key"
          type="button"
          class="tab"
          :class="{ on: kind === t.key }"
          @click="switchKind(t.key)"
        >
          {{ t.label }}
        </button>
      </div>
    </header>

    <div v-if="!ready" class="empty">
      <p class="big">{{ source === 'off' ? '发现页关掉了' : '这会儿没取到榜单' }}</p>
      <p class="muted">{{ hint || '榜单取不到，稍后重试。' }}</p>
      <div class="empty-acts">
        <AppButton size="sm" variant="primary" :disabled="loading" @click="load()">
          {{ loading ? '重试中…' : '重试' }}
        </AppButton>
        <AppButton v-if="source !== 'douban'" size="sm" @click="router.push('/settings')">
          去设置
        </AppButton>
      </div>
    </div>

    <template v-else>
      <div v-if="loading && !items.length" class="grid">
        <div v-for="i in 12" :key="i" class="card sk" />
      </div>
      <div v-else class="grid">
        <button
          v-for="it in items"
          :key="`${it.mediaType}-${it.id}`"
          type="button"
          class="card"
          :title="`在搜索里找《${it.title}》`"
          @click="searchIt(it)"
        >
          <span class="poster">
            <img
              v-if="it.poster && !broken[it.id]"
              :src="imgUrl(it.poster)"
              :alt="it.title"
              loading="lazy"
              @error="broken[it.id] = true"
            />
            <span v-else class="poster-fb">{{ it.title.slice(0, 4) }}</span>
            <span v-if="it.rating" class="score num">★ {{ it.rating.toFixed(1) }}</span>
            <span class="badge">{{ it.mediaType === 'tv' ? '剧集' : '电影' }}</span>
          </span>
          <span class="t">{{ it.title }}</span>
          <span class="y num">{{ it.year || '—' }}</span>
        </button>
      </div>

      <div class="more">
        <AppButton size="sm" :disabled="loading" @click="nextPage">
          {{ loading ? '加载中…' : '再看一批' }}
        </AppButton>
      </div>
    </template>
  </section>
</template>

<style scoped>
.hd {
  display: flex;
  align-items: flex-start;
  gap: var(--sp-6);
  flex-wrap: wrap;
  margin-bottom: var(--sp-6);
}

.hd h1 {
  margin: 0 0 var(--sp-2);
  font-family: var(--font-serif);
  font-size: var(--fz-h2);
}

.hd p {
  margin: 0;
  max-width: 42em;
  font-size: var(--fz-body-s);
  line-height: 1.7;
}

.tabs {
  margin-left: auto;
  display: flex;
  gap: 6px;
}

.tab {
  border: 1px solid var(--line);
  background: var(--surface);
  color: var(--ink-2);
  border-radius: 999px;
  padding: 5px 14px;
  font-size: var(--fz-body-s);
  cursor: pointer;
}

.tab.on {
  border-color: var(--accent);
  background: var(--accent-soft);
  color: var(--accent);
}

.grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(148px, 1fr));
  gap: var(--sp-4);
}

.card {
  display: flex;
  flex-direction: column;
  gap: 6px;
  padding: 0;
  border: 0;
  background: transparent;
  text-align: left;
  cursor: pointer;
  min-height: 260px;
}

.card.sk {
  border-radius: var(--r-8);
  background: var(--surface-2);
  animation: pulse 1.4s ease-in-out infinite;
}

.poster {
  position: relative;
  display: block;
  width: 100%;
  aspect-ratio: 2 / 3;
  border-radius: var(--r-8);
  overflow: hidden;
  background: var(--surface-2);
  border: 1px solid var(--line);
}

.poster img {
  width: 100%;
  height: 100%;
  object-fit: cover;
  display: block;
  transition: transform 0.3s ease;
}

.card:hover .poster img {
  transform: scale(1.04);
}

.poster-fb {
  position: absolute;
  inset: 0;
  display: flex;
  align-items: center;
  justify-content: center;
  background: linear-gradient(150deg, #22303a, #5d7a74);
  color: #fff;
  font-family: var(--font-serif);
  letter-spacing: 0.1em;
}

.score {
  position: absolute;
  left: 6px;
  top: 6px;
  padding: 1px 6px;
  border-radius: var(--r-6);
  background: rgba(0, 0, 0, 0.55);
  color: #f3d98a;
  font-size: var(--fz-caption);
}

.badge {
  position: absolute;
  right: 6px;
  bottom: 6px;
  padding: 1px 6px;
  border-radius: var(--r-6);
  background: rgba(0, 0, 0, 0.55);
  color: #fff;
  font-size: var(--fz-caption);
}

.t {
  font-size: var(--fz-body-s);
  color: var(--ink);
  line-height: 1.4;
  display: -webkit-box;
  -webkit-line-clamp: 2;
  line-clamp: 2;
  -webkit-box-orient: vertical;
  overflow: hidden;
}

.y {
  font-size: var(--fz-caption);
  color: var(--ink-3);
}

.empty {
  padding: var(--sp-10) 0;
  text-align: center;
}

.empty .big {
  margin: 0 0 var(--sp-2);
  font-family: var(--font-serif);
  font-size: var(--fz-h3);
}

.empty .small {
  font-size: var(--fz-caption);
  max-width: 38em;
  margin: var(--sp-2) auto var(--sp-4);
}

.empty-acts {
  display: flex;
  gap: var(--sp-2);
  justify-content: center;
}

.more {
  display: flex;
  justify-content: center;
  margin-top: var(--sp-6);
}

@keyframes pulse {
  0%,
  100% {
    opacity: 0.6;
  }
  50% {
    opacity: 1;
  }
}
</style>