<script setup lang="ts">
import { computed, ref, onMounted, onUnmounted } from 'vue'

type State = 'ok' | 'degraded' | 'down' | 'unknown'

const state = ref<State>('unknown')
const latency = ref(0)
let timer: number | undefined

// 这个灯只说明「本机服务还在应答」，不代表书源可抓：源站全挂了它照样是绿的。
// 所以提示文案必须说清边界，不能让人拿它当「一切正常」的依据。
const tip = computed(() => {
  const base = '本机服务'
  if (state.value === 'down') return `${base}连不上`
  if (state.value === 'degraded') return `${base}响应偏慢 ${latency.value}ms`
  return `${base}应答 ${latency.value}ms`
})

async function probe() {
  const t0 = performance.now()
  try {
    const res = await fetch('/healthz', { cache: 'no-store' })
    const ms = Math.round(performance.now() - t0)
    latency.value = ms
    state.value = res.ok ? (ms > 500 ? 'degraded' : 'ok') : 'down'
  } catch {
    state.value = 'down'
  }
}

// 轮询跟着页面可见性走（同 ActivityBar 的做法）：标签页切到后台就别每 30 秒
// 空打一次 /healthz，回来立刻补一次。挂着的后台标签最省，数字也最新鲜。
function onVisible() {
  if (document.hidden) return
  if (timer) window.clearTimeout(timer)
  void tick()
}

async function tick() {
  await probe()
  if (!alive) return
  timer = window.setTimeout(tick, 30_000)
}

let alive = false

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
  <div class="health" :class="state" :title="tip">
    <i class="dot" />
    <span class="num">{{ state === 'down' ? '离线' : latency + 'ms' }}</span>
  </div>
</template>

<style scoped>
.health {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: var(--fz-caption);
  color: var(--ink-3);
  padding: 3px 8px;
  border: 1px solid var(--line-2);
  border-radius: 999px;
}

.dot {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: var(--ink-3);
}

.ok .dot {
  background: var(--ok);
}

.degraded .dot {
  background: var(--warn);
}

.down .dot {
  background: var(--warn);
}
</style>
