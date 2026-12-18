<script setup lang="ts">
import { onBeforeUnmount, onMounted } from 'vue'
import { pushDialogEsc } from '../lib/dialogEsc'

const props = defineProps<{ title?: string }>()
const emit = defineEmits<{ (e: 'close'): void; (e: 'pick', format: 'txt' | 'epub'): void }>()

// Esc 关掉：这是一个打断式的小窗，用户多半想「算了」而不是找关闭按钮。
// 走全局弹窗栈，只关最上层，不把底下开着的弹窗一起带走
let popEsc: (() => void) | null = null
onMounted(() => {
  popEsc = pushDialogEsc(() => emit('close'))
})
onBeforeUnmount(() => {
  popEsc?.()
  popEsc = null
})
</script>

<template>
  <div class="scrim" @click="emit('close')" />
  <section class="panel" role="dialog" aria-label="选择下载格式">
    <header class="head">
      <div>
        <h3>下载<template v-if="title">《{{ title }}》</template></h3>
      </div>
      <button class="x" type="button" @click="emit('close')">✕</button>
    </header>

    <div class="body">
      <button class="opt" type="button" @click="emit('pick', 'txt')">
        <span class="tag">TXT</span>
        <span class="txt">
          <strong>纯文本</strong>
          <em>单文件，抓取最快。</em>
        </span>
        <span class="arrow">→</span>
      </button>

      <button class="opt" type="button" @click="emit('pick', 'epub')">
        <span class="tag">EPUB</span>
        <span class="txt">
          <strong>带目录与封面</strong>
          <em>标准电子书，带章节导航。</em>
        </span>
        <span class="arrow">→</span>
      </button>

      <p class="tip">
        选完开始抓章节，完成后自动下载到浏览器默认目录。进度可在任务中心查看。
      </p>
    </div>
  </section>
</template>

<style scoped>
.scrim {
  position: fixed;
  inset: 0;
  background: rgba(20, 18, 15, 0.35);
  z-index: 60;
}

.panel {
  position: fixed;
  left: 50%;
  top: 16vh;
  transform: translateX(-50%);
  width: min(460px, calc(100vw - 32px));
  background: var(--surface);
  border: 1px solid var(--line);
  border-radius: var(--r-8);
  box-shadow: 0 24px 60px rgba(24, 22, 18, 0.18);
  z-index: 61;
}

.head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: var(--sp-3);
  padding: var(--sp-4) var(--sp-5) var(--sp-3);
  border-bottom: 1px solid var(--line-2);
}

.head h3 {
  margin: 0 0 4px;
  font-family: var(--font-serif);
  font-size: var(--fz-h3);
}

.sub {
  margin: 0;
  font-size: var(--fz-caption);
  color: var(--ink-3);
}

.x {
  border: 0;
  background: none;
  color: var(--ink-3);
  font-size: 16px;
  cursor: pointer;
  padding: 2px 4px;
}

.body {
  padding: var(--sp-3) var(--sp-4) var(--sp-4);
  display: flex;
  flex-direction: column;
  gap: var(--sp-2);
}

.opt {
  display: grid;
  grid-template-columns: auto 1fr auto;
  gap: var(--sp-3);
  align-items: center;
  padding: var(--sp-3);
  text-align: left;
  background: var(--surface-2);
  border: 1px solid var(--line-2);
  border-radius: var(--r-6);
  font-family: inherit;
  cursor: pointer;
  transition: border-color 120ms ease, background 120ms ease;
}

.opt:hover {
  border-color: var(--accent);
  background: var(--surface);
}

.tag {
  font-size: var(--fz-caption);
  letter-spacing: 0.08em;
  color: #fff;
  background: var(--accent);
  border-radius: var(--r-6);
  padding: 4px 8px;
}

.txt {
  display: flex;
  flex-direction: column;
  gap: 3px;
  min-width: 0;
}

.txt strong {
  font-size: var(--fz-body-s);
  color: var(--ink);
  font-weight: 600;
}

.txt em {
  font-style: normal;
  font-size: var(--fz-caption);
  color: var(--ink-3);
  line-height: 1.6;
}

.arrow {
  color: var(--ink-3);
  font-size: 14px;
}

.opt:hover .arrow {
  color: var(--accent);
}

.tip {
  margin: var(--sp-1) 0 0;
  font-size: var(--fz-caption);
  color: var(--ink-3);
  line-height: 1.7;
}
</style>
