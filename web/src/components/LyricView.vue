<script setup lang="ts">
// 歌词滚动视图：外面只给「行」和「当前秒数」，滚动和淡出都在这里。
import { computed, nextTick, ref, watch } from 'vue'
import { activeLine, type LyricLine } from '../lib/lrc'

const props = withDefaults(
  defineProps<{
    lines: LyricLine[]
    /** 当前播放秒数 */
    cur: number
    /** 可视高度，px */
    height?: number
    /** 没有歌词时的提示 */
    placeholder?: string
  }>(),
  { height: 320, placeholder: '这首歌没有歌词' }
)

const emit = defineEmits<{ (e: 'seek', t: number): void }>()

/** 首尾留白，保证第一句和最后一句也能滚到正中 */
const pad = computed(() => Math.round(props.height * 0.42) + 'px')

const box = ref<HTMLElement | null>(null)
const active = computed(() => activeLine(props.lines, props.cur))

// 每次换行把当前行滚到中间；用 scrollTo 而不是锚点，避免整页跟着跳。
// 用两边的 getBoundingClientRect 差值算位移，不依赖 offsetParent——
// 弹窗里的容器 offsetTop 是相对面板算的，直接用会把滚动静默滚偏。
watch(active, async (i) => {
  if (i < 0) return
  await nextTick()
  const el = box.value
  if (!el) return
  const row = el.querySelector<HTMLElement>(`[data-i="${i}"]`)
  if (!row) return
  const delta = row.getBoundingClientRect().top - el.getBoundingClientRect().top
  el.scrollTo({
    top: el.scrollTop + delta - el.clientHeight / 2 + row.clientHeight / 2,
    behavior: 'smooth'
  })
})
</script>

<template>
  <div v-if="lines.length" ref="box" class="lyric" :style="{ height: `${height}px` }">
    <div class="pad" :style="{ height: pad }" />
    <p
      v-for="(l, i) in lines"
      :key="i"
      :data-i="i"
      class="ln"
      :class="{ on: i === active, near: Math.abs(i - active) === 1 }"
      @click="emit('seek', l.t)"
    >
      {{ l.text || '·' }}
    </p>
    <div class="pad" :style="{ height: pad }" />
  </div>
  <p v-else class="none">{{ placeholder }}</p>
</template>

<style scoped>
.lyric {
  position: relative;
  overflow-y: auto;
  overflow-x: hidden;
  scrollbar-width: thin;
  mask-image: linear-gradient(180deg, transparent 0, #000 18%, #000 82%, transparent 100%);
  -webkit-mask-image: linear-gradient(180deg, transparent 0, #000 18%, #000 82%, transparent 100%);
  padding: 0;
  box-sizing: border-box;
}

.ln {
  margin: 0;
  padding: 7px 4px;
  text-align: center;
  font-size: var(--fz-body);
  line-height: 1.6;
  color: var(--ink-3);
  transition: color 200ms ease, transform 200ms ease, opacity 200ms ease;
  cursor: pointer;
  opacity: 0.7;
}

.ln.near {
  opacity: 0.9;
}

/* 当前行：加粗、上提一点，像卡拉 OK 里被顶到中间那句 */
.ln.on {
  color: var(--accent);
  font-weight: 600;
  font-size: calc(var(--fz-body) + 1px);
  transform: scale(1.02);
  opacity: 1;
}

.ln:hover {
  color: var(--ink);
}

.none {
  margin: 0;
  padding: var(--sp-8) 0;
  text-align: center;
  color: var(--ink-3);
  font-size: var(--fz-body-s);
}
</style>