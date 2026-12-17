<script setup lang="ts">
// 影库：自己收进来的片子。搜索页点「入库」之后都落在这里。
// 一条原则：影库只管片子，不掺书也不掺歌 —— 所以这里只查 video 类的 kind。
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import AppButton from '../components/AppButton.vue'
import ActivityBar from '../components/ActivityBar.vue'
import EmptyState from '../components/EmptyState.vue'
import { libraryList, imgUrl, scrapeBatch, type LibraryItem } from '../api/client'
import { toastError, toastSuccess } from '../lib/toast'

const router = useRouter()
const items = ref<LibraryItem[]>([])
const loading = ref(true)
const error = ref('')
const q = ref('')
const status = ref<'all' | 'want' | 'doing' | 'done'>('all')
const sort = ref<'recent' | 'title' | 'rating' | 'year'>('recent')
const sortOpen = ref(false)
const sortOptions = [
  { v: 'recent', n: '最近加入' },
  { v: 'title', n: '按片名' },
  { v: 'rating', n: '按评分' },
  { v: 'year', n: '按年份' }
] as const
const sortLabel = computed(() => sortOptions.find((o) => o.v === sort.value)?.n ?? '最近加入')

function setSort(v: (typeof sortOptions)[number]['v']) {
  sort.value = v
  sortOpen.value = false
  load()
}

function closeSort(e: MouseEvent) {
  if (!(e.target as HTMLElement | null)?.closest('.sortwrap')) sortOpen.value = false
}

onMounted(() => {
  document.addEventListener('click', closeSort)
  load()
})
onBeforeUnmount(() => document.removeEventListener('click', closeSort))
const view = ref<'grid' | 'list'>('grid')
const scraping = ref(false)

const VIDEO = 'movie,tv,variety,anime'

/* ---------- 继续看 ---------- */

// 进度以服务端为准（lastEpisode / lastSeconds 随列表一起来），换设备也在；
// 只有服务端还没记过时，才回落到本机 localStorage 的老数据。
interface Resume {
  e: number
  ep: number
  t: number
}

function resume(it: LibraryItem): Resume | null {
  if (it.lastSeconds && it.lastSeconds > 30) {
    return { e: it.lastEdition ?? 0, ep: it.lastEpisode || 1, t: it.lastSeconds }
  }
  if (!it.mediaId) return null
  try {
    const raw = localStorage.getItem(`looksaver.playProgress.${it.mediaId}`)
    if (!raw) return null
    const v = JSON.parse(raw)
    if (typeof v?.t !== 'number' || v.t < 30) return null
    return { e: Number(v.e ?? 0), ep: Number(v.ep ?? 1), t: v.t }
  } catch {
    return null
  }
}

function clock(s: number) {
  const m = Math.floor(s / 60)
  const ss = Math.floor(s % 60)
  const h = Math.floor(m / 60)
  if (h) return `${h}:${String(m % 60).padStart(2, '0')}:${String(ss).padStart(2, '0')}`
  return `${m}:${String(ss).padStart(2, '0')}`
}

function continueWatch(it: LibraryItem) {
  const r = resume(it)
  if (!r || !it.mediaId) return
  router.push({
    name: 'play',
    params: { id: String(it.mediaId) },
    query: { e: String(r.e), ep: String(r.ep), t: String(Math.floor(r.t)) }
  })
}

const statusLabel: Record<string, string> = {
  want: '待看',
  doing: '在看',
  done: '看完'
}

// 批量补海报：只补「还没刮到」的；匹配不确定的留着不动，等人工挑
async function scrapeMissing() {
  scraping.value = true
  try {
    const r = await scrapeBatch({ limit: 20 })
    if (!r.total) {
      toastSuccess('都刮过了，没有待补的')
    } else {
      const bad = r.results.filter((x) => !x.ok).length
      toastSuccess(`处理 ${r.total} 条，补上 ${r.done} 条${bad ? `，${bad} 条需要手动挑` : ''}`)
    }
    await load()
  } catch (e: any) {
    toastError(
      e?.message ||
        '刮削没开，先去「设置 → 刮削」填 TMDB key。'
    )
  } finally {
    scraping.value = false
  }
}

async function load() {
  loading.value = true
  error.value = ''
  try {
    const r = await libraryList({
      kind: VIDEO,
      status: status.value === 'all' ? '' : status.value,
      q: q.value.trim(),
      sort: sort.value,
      limit: 300
    })
    items.value = r.items ?? []
  } catch (e: any) {
    error.value = e?.message || '影库读取失败'
  } finally {
    loading.value = false
  }
}

const counts = computed(() => {
  const c = { all: items.value.length, want: 0, doing: 0, done: 0 }
  for (const it of items.value) {
    if (it.status === 'want') c.want++
    else if (it.status === 'doing') c.doing++
    else if (it.status === 'done') c.done++
  }
  return c
})

function open(it: LibraryItem) {
  router.push({ name: 'libraryDetail', params: { id: String(it.id) } })
}

function poster(it: LibraryItem) {
  return it.poster ? imgUrl(it.poster) : ''
}

function setStatus(s: 'all' | 'want' | 'doing' | 'done') {
  status.value = s
  void load()
}

</script>

<template>
  <section class="head">
    <div>
      <h1>影库</h1>
      <p class="muted">
        共 <span class="num">{{ counts.all }}</span> 部，待看
        <span class="num">{{ counts.want }}</span>，在看
        <span class="num">{{ counts.doing }}</span>
      </p>
    </div>
    <div class="acts">
      <button class="ghost" type="button" @click="view = view === 'grid' ? 'list' : 'grid'">
        {{ view === 'grid' ? '列表视图' : '海报视图' }}
      </button>
      <AppButton size="sm" :disabled="loading" @click="load">刷新</AppButton>
      <AppButton
        size="sm"
        :disabled="loading || scraping"
        :title="'给还没刮到海报的片子补一次（20 条）'"
        @click="scrapeMissing()"
      >
        {{ scraping ? '正在刮…' : '补齐海报' }}
      </AppButton>
    </div>
  </section>

  <ActivityBar kind="video" />

  <div class="toolbar">
    <input v-model="q" class="q" type="search" placeholder="搜片名、导演或演员" @keyup.enter="load" />
    <div class="pills">
      <button :class="{ on: status === 'all' }" @click="setStatus('all')">全部 {{ counts.all }}</button>
      <button :class="{ on: status === 'want' }" @click="setStatus('want')">待看 {{ counts.want }}</button>
      <button :class="{ on: status === 'doing' }" @click="setStatus('doing')">在看 {{ counts.doing }}</button>
      <button :class="{ on: status === 'done' }" @click="setStatus('done')">看完 {{ counts.done }}</button>
    </div>
    <div class="sortwrap">
      <button class="sortbtn" type="button" :aria-expanded="sortOpen" @click.stop="sortOpen = !sortOpen">
        {{ sortLabel }}
        <span class="caret">▾</span>
      </button>
      <ul v-if="sortOpen" class="sortmenu" role="listbox">
        <li v-for="o in sortOptions" :key="o.v" role="none">
          <button
            type="button"
            role="option"
            :aria-selected="sort === o.v"
            :class="{ on: sort === o.v }"
            @click="setSort(o.v)"
          >
            {{ o.n }}
            <span v-if="sort === o.v" class="tick">✓</span>
          </button>
        </li>
      </ul>
    </div>
  </div>

  <section v-if="error" class="state">
    <p>{{ error }}</p>
    <AppButton size="sm" @click="load">重试</AppButton>
  </section>

  <section v-else-if="loading" class="grid">
    <div v-for="i in 8" :key="i" class="card sk" />
  </section>

  <EmptyState
    v-else-if="!items.length"
    title="影库还是空的"
    desc="去搜索页搜一部片子，在卡片上点「入库」。"
  >
    <AppButton size="sm" variant="primary" @click="router.push('/')">去搜索</AppButton>
  </EmptyState>

  <section v-else class="grid" :class="{ list: view === 'list' }">
    <article
      v-for="it in items"
      :key="it.id"
      class="card"
      role="button"
      tabindex="0"
      :aria-label="`${it.title}${it.year ? ' ' + it.year : ''}`"
      @click="open(it)"
      @keydown.enter.prevent="open(it)"
      @keydown.space.prevent="open(it)"
    >
      <div class="poster">
        <img v-if="poster(it)" :src="poster(it)" :alt="it.title" loading="lazy" />
        <span v-else class="ph">{{ it.title.slice(0, 2) }}</span>
        <span class="kind">{{ it.kindLabel }}</span>
        <span v-if="it.status !== 'want'" class="mark">{{ statusLabel[it.status] }}</span>
        <button
          v-if="resume(it)"
          class="resume"
          type="button"
          :title="`上次看到 ${clock(resume(it)!.t)}，点这里接着看`"
          @click.stop="continueWatch(it)"
        >
          ▶ {{ clock(resume(it)!.t) }}
        </button>
      </div>
      <div class="meta">
        <h3>{{ it.title }}</h3>
        <p class="sub">
          <span v-if="it.year" class="num">{{ it.year }}</span>
          <span v-if="it.rating" class="score num">{{ it.rating.toFixed(1) }}</span>
          <span v-if="it.entries" class="num">{{ it.entries }} 集</span>
        </p>
        <p class="path">{{ it.scrapeState === 'ok' ? '信息已补全' : '信息待补全' }}</p>
      </div>
    </article>

    <article class="card add" role="button" tabindex="0" @click="router.push('/')" @keydown.enter.prevent="router.push('/')" @keydown.space.prevent="router.push('/')">
      <span class="plus">＋</span>
      <span class="hint">去搜索一部片子</span>
    </article>
  </section>
</template>

<style scoped>
.head {
  display: flex;
  align-items: flex-end;
  justify-content: space-between;
  gap: var(--sp-4);
  margin-bottom: var(--sp-6);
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

.acts {
  display: flex;
  gap: var(--sp-2);
  align-items: center;
}

.ghost {
  border: 1px solid var(--line);
  background: transparent;
  color: var(--ink-2);
  font-size: var(--fz-body-s);
  padding: 6px 12px;
  border-radius: var(--r-6);
  cursor: pointer;
}

.toolbar {
  display: flex;
  align-items: center;
  gap: var(--sp-3);
  flex-wrap: wrap;
  margin-bottom: var(--sp-5);
}

.q {
  flex: 1 1 240px;
  max-width: 340px;
  height: 34px;
  padding: 0 var(--sp-3);
  border: 1px solid var(--line);
  border-radius: var(--r-6);
  background: var(--surface);
  color: var(--ink);
  font-size: var(--fz-body-s);
}

.pills {
  display: flex;
  gap: 6px;
  flex-wrap: wrap;
}

.pills button {
  height: 30px;
  padding: 0 12px;
  border-radius: 999px;
  border: 1px solid var(--line);
  background: var(--surface);
  color: var(--ink-2);
  font-size: var(--fz-caption);
  cursor: pointer;
}

.pills button.on {
  background: var(--accent);
  border-color: var(--accent);
  color: #fff;
}

.sortwrap {
  position: relative;
  flex: none;
}

.sortbtn {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 30px;
  padding: 0 10px;
  border: 1px solid var(--line);
  border-radius: var(--r-6);
  background: var(--surface);
  color: var(--ink-2);
  font-family: inherit;
  font-size: var(--fz-caption);
  cursor: pointer;
}

.sortbtn:hover {
  border-color: var(--accent);
  color: var(--accent);
}

.caret {
  font-size: 10px;
  color: var(--ink-3);
}

.sortmenu {
  position: absolute;
  top: calc(100% + 4px);
  right: 0;
  z-index: 30;
  min-width: 118px;
  margin: 0;
  padding: 4px;
  list-style: none;
  background: var(--surface);
  border: 1px solid var(--line);
  border-radius: var(--r-6);
  box-shadow: 0 10px 28px rgb(0 0 0 / 12%);
}

.sortmenu button {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  width: 100%;
  padding: 6px 8px;
  border: 0;
  border-radius: var(--r-4);
  background: transparent;
  color: var(--ink-2);
  font-family: inherit;
  font-size: var(--fz-body-s);
  text-align: left;
  cursor: pointer;
}

.sortmenu button:hover {
  background: var(--surface-2);
  color: var(--ink);
}

.sortmenu button.on {
  color: var(--accent);
}

.tick {
  font-size: 11px;
}

.grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(150px, 1fr));
  gap: var(--sp-4);
}

/* 手机：两列半变三列太挤，直接压到 2 列并缩小间距，海报才不至于被裁成一条缝 */
@media (max-width: 560px) {
  .grid {
    grid-template-columns: repeat(2, minmax(0, 1fr));
    gap: var(--sp-3);
  }
  .head {
    flex-direction: column;
    align-items: flex-start;
    gap: var(--sp-3);
  }
  .acts {
    flex-wrap: wrap;
  }
}

.grid.list {
  grid-template-columns: 1fr;
}

.card {
  cursor: pointer;
}

.poster {
  position: relative;
  aspect-ratio: 2 / 3;
  border-radius: var(--r-8);
  overflow: hidden;
  background: linear-gradient(160deg, var(--accent-soft), var(--surface-2));
  border: 1px solid var(--line);
}

.poster img {
  width: 100%;
  height: 100%;
  object-fit: cover;
  display: block;
}

.ph {
  position: absolute;
  inset: 0;
  display: flex;
  align-items: center;
  justify-content: center;
  font-family: var(--font-serif);
  font-size: 26px;
  color: var(--accent);
  opacity: 0.55;
}

.kind,
.mark {
  position: absolute;
  top: 8px;
  font-size: 11px;
  padding: 2px 7px;
  border-radius: 999px;
  background: rgba(0, 0, 0, 0.55);
  color: #fff;
}

.kind {
  left: 8px;
}

.mark {
  right: 8px;
  background: var(--accent);
}

/* 海报左下角「▶ 12:34」：上次看到哪儿，点一下接着看 */
.resume {
  position: absolute;
  left: 8px;
  bottom: 8px;
  border: 0;
  cursor: pointer;
  font-size: 11px;
  line-height: 1.6;
  padding: 2px 8px;
  border-radius: 999px;
  background: rgba(0, 0, 0, 0.62);
  color: #fff;
  display: inline-flex;
  align-items: center;
  gap: 3px;
}

.resume:hover {
  background: var(--accent);
}

.meta h3 {
  font-size: var(--fz-body);
  margin: var(--sp-2) 0 4px;
  font-weight: 600;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.sub {
  display: flex;
  gap: var(--sp-2);
  margin: 0;
  font-size: var(--fz-caption);
  color: var(--ink-3);
}

.score {
  color: var(--warn);
}

.path {
  margin: 4px 0 0;
  font-size: 11px;
  color: var(--ink-3);
}

.card.sk {
  height: 300px;
  background: var(--surface-2);
  border: 1px dashed var(--line);
  border-radius: var(--r-8);
}

.card.add {
  aspect-ratio: 2 / 3;
  border: 1px dashed var(--line);
  border-radius: var(--r-8);
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 6px;
  color: var(--ink-3);
  font-size: var(--fz-caption);
}

.plus {
  font-size: 26px;
  color: var(--accent);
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

.grid.list .card {
  display: grid;
  grid-template-columns: 64px 1fr;
  gap: var(--sp-3);
  align-items: center;
  padding: var(--sp-2);
  border: 1px solid var(--line);
  border-radius: var(--r-8);
}

.grid.list .poster {
  aspect-ratio: 2 / 3;
}
</style>