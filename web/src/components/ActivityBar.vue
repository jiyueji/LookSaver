<script setup lang="ts">
// 库内活动条：书架 / 影库 / 音仓 顶上那一条。
//
// 为什么要有它：任务以前只在「任务」页看得见，人在书架里点完「下载全书」
// 就走开了，回来看不到进度，也不知道有一半章节失败了。
// 这条只做一件事——把「跟你现在看的这个库有关的任务」摆到眼前，点一下去任务页。
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { fetchJobs, type JobRow } from '../api/client'
import { useRouter } from 'vue-router'

const props = defineProps<{ kind: 'book' | 'video' | 'music' }>()

const router = useRouter()
const jobs = ref<JobRow[]>([])
let timer: number | undefined

/** 每一类库关心哪几种任务：书的导出 / 上传，影音的下载。转存归网盘页，不在这儿重复 */
const TYPES: Record<string, string[]> = {
  book: ['export', 'upload'],
  video: ['mediadl'],
  music: ['mediadl']
}

const mine = computed(() => {
  const want = TYPES[props.kind] ?? []
  return jobs.value.filter((j) => want.includes(j.type))
})

const running = computed(() => mine.value.filter((j) => j.status === 'running' || j.status === 'queued'))
const failed = computed(() => mine.value.filter((j) => j.status === 'failed'))

/** 正在跑的那条拿来说一句话，多了就只说数量 */
const lead = computed(() => {
  const r = running.value[0]
  if (!r) return ''
  const pct = r.type === 'mediadl' ? '' : ` ${Math.round(r.progress ?? 0)}%`
  return running.value.length > 1 ? `${r.title}${pct} 等 ${running.value.length} 个` : `${r.title}${pct}`
})

async function load() {
  try {
    const r = await fetchJobs(50)
    jobs.value = r.items ?? []
  } catch {
    // 任务服务挂了不该把库页面搞红，静默
  }
}

function go() {
  router.push({ name: 'tasks', query: { type: props.kind === 'book' ? 'export' : 'mediadl' } })
}

/**
 * 轮询不再固定 5 秒：有任务在跑才 4 秒一看，闲下来 30 秒扫一次就够。
 * 页面切到后台就停，回来立刻补一次——省下的都是浏览器空闲时的无谓请求。
 */
const IDLE_MS = 30000
const BUSY_MS = 4000
let alive = false

function nextDelay() {
  return running.value.length ? BUSY_MS : IDLE_MS
}

async function tick() {
  if (!alive) return
  if (document.hidden) {
    timer = window.setTimeout(tick, IDLE_MS)
    return
  }
  await load()
  if (!alive) return
  timer = window.setTimeout(tick, nextDelay())
}

function onVisible() {
  if (document.hidden) return
  if (timer) window.clearTimeout(timer)
  void tick()
}

onMounted(() => {
  alive = true
  void tick()
  document.addEventListener('visibilitychange', onVisible)
})

onUnmounted(() => {
  alive = false
  if (timer) window.clearTimeout(timer)
  document.removeEventListener('visibilitychange', onVisible)
})
</script>

<template>
  <div v-if="running.length || failed.length" class="bar" :class="{ bad: failed.length }">
    <span class="dot" :class="{ spin: running.length && !failed.length }" />
    <p class="txt">
      <template v-if="failed.length">
        <b>{{ failed.length }}</b> 个任务失败
        <span v-if="running.length" class="sub">· 还有 {{ running.length }} 个在跑</span>
        <span v-else class="sub">· {{ failed[0].error || '点开看原因，可以重试' }}</span>
      </template>
      <template v-else>
        正在处理 <b>{{ lead }}</b>
      </template>
    </p>
    <button class="go" type="button" @click="go">去任务中心 →</button>
  </div>
</template>

<style scoped>
.bar {
  display: flex;
  align-items: center;
  gap: 9px;
  padding: 8px 12px;
  margin-bottom: var(--sp-4);
  border: 1px solid var(--line);
  border-radius: var(--r-8);
  background: var(--surface-2, #f7f5f0);
  font-size: var(--fz-caption);
  color: var(--ink-2);
}

.bar.bad {
  border-color: color-mix(in srgb, var(--danger, #b3261e) 30%, var(--line));
  background: color-mix(in srgb, var(--danger, #b3261e) 6%, var(--surface));
}

.dot {
  width: 7px;
  height: 7px;
  border-radius: 50%;
  flex: none;
  background: var(--accent);
}

.bar.bad .dot {
  background: var(--danger, #b3261e);
}

.dot.spin {
  animation: pulse 1.2s ease-in-out infinite;
}

@keyframes pulse {
  50% {
    opacity: 0.3;
  }
}

.txt {
  margin: 0;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.txt b {
  color: var(--ink);
  font-weight: 600;
}

.sub {
  color: var(--ink-3);
}

.go {
  margin-left: auto;
  flex: none;
  border: 0;
  background: transparent;
  color: var(--accent);
  font-size: var(--fz-caption);
  cursor: pointer;
  padding: 2px 0;
}

.go:hover {
  text-decoration: underline;
}

@media (max-width: 560px) {
  .go {
    display: none;
  }
}
</style>