<script setup lang="ts">
// 选集网格。播放页的侧栏和影库详情页原来各画一套，
// 尺寸、圆角、选中色、缺集样式都不一样；这里统一成一份，靠 --min 调格子大小。
//
// 集数一多（电视剧 80 集、综艺 200 集很常见）整块网格会把侧栏撑到屏幕外，
// 所以按 chunk 分块，只渲染当前这一块，上面给一排「1-40 / 41-80」快切。
import { computed, ref, watch } from 'vue'

export interface PickItem {
  idx: number
  available?: boolean
  title?: string
}

const props = withDefaults(
  defineProps<{
    items: PickItem[]
    current: number
    /** 格子最小宽度，侧栏窄就给 36，通栏给 60 */
    min?: number
    /** 右上角那行小字，例如「12 / 24 集」 */
    hint?: string
    /** 缺集能不能点（影库默认不能，播放页没有缺集概念） */
    lockMissing?: boolean
    /** 一块放多少集，超过就出分段条 */
    chunk?: number
  }>(),
  { min: 46, hint: '', lockMissing: true, chunk: 40 }
)

const emit = defineEmits<{ (e: 'pick', idx: number): void }>()

const usable = computed(() => props.items.filter((x) => x.available !== false).length)

/** 按位置切块，页码只管显示，不依赖 idx 是否连续 */
const chunks = computed(() => {
  const size = Math.max(10, props.chunk)
  const out: { startIdx: number; endIdx: number; from: number; to: number; label: string }[] = []
  for (let i = 0; i < props.items.length; i += size) {
    const part = props.items.slice(i, i + size)
    if (!part.length) continue
    const startIdx = part[0].idx
    const endIdx = part[part.length - 1].idx
    out.push({
      startIdx,
      endIdx,
      from: i,
      to: i + part.length,
      label: startIdx === endIdx ? `${startIdx}` : `${startIdx}-${endIdx}`
    })
  }
  return out
})

const active = ref(0)

/** 外部换集（下一集 / 影库切集）时，把分段条跟着挪过去 */
const currentChunk = computed(() => {
  const i = chunks.value.findIndex((c) => props.current >= c.startIdx && props.current <= c.endIdx)
  return i >= 0 ? i : 0
})

watch(
  () => [props.current, props.items.length],
  () => {
    active.value = currentChunk.value
  },
  { immediate: true }
)

const shown = computed(() => {
  const c = chunks.value[active.value]
  return c ? props.items.slice(c.from, c.to) : props.items
})

/** 当前这一页里有没有「正在看的那集」——没有就给个一键跳回的入口 */
const inActiveChunk = computed(() => {
  const c = chunks.value[active.value]
  return !!c && props.current >= c.startIdx && props.current <= c.endIdx
})

function click(it: PickItem) {
  if (props.lockMissing && it.available === false) return
  emit('pick', it.idx)
}
</script>

<template>
  <div class="picker" :style="{ '--min': min + 'px' }">
    <div class="ph">
      <span>选集</span>
      <span class="num">{{ hint || `共 ${items.length} 集` }}</span>
    </div>

    <div v-if="chunks.length > 1" class="ranges">
      <button
        v-for="(c, i) in chunks"
        :key="c.label"
        type="button"
        class="range num"
        :class="{ on: i === active, has: current >= c.startIdx && current <= c.endIdx }"
        @click="active = i"
      >
        {{ c.label }}
      </button>
    </div>

    <div class="grid">
      <button
        v-for="it in shown"
        :key="it.idx"
        type="button"
        class="cell num"
        :class="{ on: it.idx === current, off: it.available === false }"
        :title="it.title || `第 ${it.idx} 集`"
        @click="click(it)"
      >
        {{ String(it.idx).padStart(2, '0') }}
      </button>
    </div>

    <p v-if="chunks.length > 1" class="tip">
      <span class="num">第 {{ chunks[active].startIdx }}–{{ chunks[active].endIdx }} 集 · 共 {{ items.length }} 集</span>
      <button v-if="!inActiveChunk" type="button" class="jump" @click="active = currentChunk">
        回到第 {{ current }} 集
      </button>
    </p>
  </div>
</template>

<style scoped>
.picker {
  display: flex;
  flex-direction: column;
  gap: 10px;
  min-height: 0;
}

.ph {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  font-size: var(--fz-body-s);
  color: var(--ink-2);
}

.ph .num {
  font-size: var(--fz-caption);
  color: var(--ink-3);
}

/* 集数分段：一排放不下就横向滚，不换行占高度 */
.ranges {
  display: flex;
  gap: 6px;
  overflow-x: auto;
  padding-bottom: 2px;
  scrollbar-width: none;
}

.ranges::-webkit-scrollbar {
  display: none;
}

.range {
  flex: none;
  padding: 3px 9px;
  border: 1px solid var(--line);
  border-radius: 999px;
  background: var(--surface);
  color: var(--ink-3);
  font-size: 11.5px;
  cursor: pointer;
  transition: border-color 0.14s ease, color 0.14s ease, background 0.14s ease;
}

.range:hover {
  border-color: var(--accent);
  color: var(--accent);
}

.range.on {
  border-color: var(--accent);
  background: var(--accent-soft);
  color: var(--accent);
  font-weight: 600;
}

/* 当前集不在这个分段里，但给个点提示「你在这一块」 */
.range.has::after {
  content: '';
  display: inline-block;
  width: 4px;
  height: 4px;
  margin-left: 5px;
  border-radius: 50%;
  background: var(--accent);
  vertical-align: middle;
}

.grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(var(--min, 46px), 1fr));
  gap: 7px;
  align-content: start;
}

.cell {
  height: 34px;
  padding: 0;
  border: 1px solid var(--line);
  border-radius: 9px;
  background: var(--surface);
  color: var(--ink-2);
  font-size: 12.5px;
  font-variant-numeric: tabular-nums;
  cursor: pointer;
  transition:
    transform 0.14s ease,
    border-color 0.14s ease,
    color 0.14s ease,
    background 0.14s ease;
}

.cell:hover:not(:disabled):not(.on) {
  border-color: var(--accent);
  color: var(--accent);
  transform: translateY(-1px);
}

.cell.on {
  background: var(--accent);
  border-color: var(--accent);
  color: #fff;
  font-weight: 600;
  box-shadow: 0 8px 16px -8px rgba(47, 107, 95, 0.85);
}

.cell.off {
  border-style: dashed;
  background: var(--surface-2);
  color: var(--ink-3);
  cursor: not-allowed;
}

.tip {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  margin: 0;
  font-size: 11.5px;
  color: var(--ink-3);
}

.jump {
  border: 0;
  background: transparent;
  padding: 0;
  color: var(--accent);
  font-size: 11.5px;
  cursor: pointer;
}

.jump:hover {
  text-decoration: underline;
}
</style>