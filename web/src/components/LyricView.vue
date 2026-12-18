<script setup lang="ts">
// 歌词滚动视图：外面只给「行」和「当前秒数」，滚动和淡出都在这里。
import { computed, nextTick, onMounted, ref, watch } from 'vue'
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

/** 第一次定位用瞬时滚动：歌放到一半才打开弹窗时应该直接落在当前句，
 *  而不是从第一句一路平滑滑过去；之后的换行才是平滑滚动。 */
let positioned = false

/** 把第 i 行滚到可视区正中。用 scrollTo 而不是锚点，避免整页跟着跳；
 *  用两边的 getBoundingClientRect 差值算位移，不依赖 offsetParent——
 *  弹窗里的容器 offsetTop 是相对面板算的，直接用会把滚动静默滚偏。 */
async function centerLine(i: number) {
  if (i < 0) return
  await nextTick()
  const el = box.value
  if (!el) return
  const row = el.querySelector<HTMLElement>(`[data-i="${i}"]`)
  if (!row) return
  const delta = row.getBoundingClientRect().top - el.getBoundingClientRect().top
  el.scrollTo({
    top: el.scrollTop + delta - el.clientHeight / 2 + row.clientHeight / 2,
    behavior: positioned ? 'smooth' : 'auto'
  })
  positioned = true
}

// 歌词是 v-if 挂出来的：歌放到一半才点开弹窗时 active 已经是中间某行，
// watch 只在「变化」时触发，不在挂载时补这一下就会永远停在第一句。
onMounted(() => {
  if (props.lines.length) centerLine(active.value)
})

// 之后每次换行平滑滚到中间。
watch(active, (i) => centerLine(i))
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
