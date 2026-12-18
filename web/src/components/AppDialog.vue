<script setup lang="ts">
// 通用弹窗：全站的「输入 / 确认 / 选一项」都走这里，不用 window.prompt。
//
// 用 Teleport 挂到 body：页面里那些带 transform 的容器不会把 fixed 定位带偏。
import { onBeforeUnmount, onMounted, ref } from 'vue'
import { pushDialogEsc } from '../lib/dialogEsc'

const props = withDefaults(
  defineProps<{
    title: string
    subtitle?: string
    /** 面板宽度，默认 480 */
    width?: number
    /** 点遮罩是否关掉，表单类弹窗建议关掉，避免误触丢输入 */
    maskClose?: boolean
  }>(),
  { width: 480, maskClose: true }
)

const emit = defineEmits<{ close: [] }>()

const panelEl = ref<HTMLElement | null>(null)
let prevOverflow = ''
let prevFocus: HTMLElement | null = null
let popEsc: (() => void) | null = null

/** Tab 困在弹窗里（焦点陷阱）：不然键盘用户会 Tab 到被遮罩盖住的页面上，
 *  屏幕阅读器也一样迷路——这是 WAI-ARIA 对 modal 的基本要求。 */
function onTab(e: KeyboardEvent) {
  if (e.key !== 'Tab') return
  const panel = panelEl.value
  if (!panel) return
  const focusables = Array.from(
    panel.querySelectorAll<HTMLElement>(
      'a[href], button:not([disabled]), input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])'
    )
  ).filter((el) => el.offsetParent !== null || el === document.activeElement)
  if (!focusables.length) {
    e.preventDefault()
    panel.focus()
    return
  }
  const first = focusables[0]
  const last = focusables[focusables.length - 1]
  const active = document.activeElement as HTMLElement | null
  if (e.shiftKey && (active === first || !panel.contains(active))) {
    e.preventDefault()
    last.focus()
  } else if (!e.shiftKey && (active === last || !panel.contains(active))) {
    e.preventDefault()
    first.focus()
  }
}

onMounted(() => {
  // Esc 只关最上层：弹窗可能叠着开（确认框压在表单上），一次 Esc 连锅端会丢用户输入
  popEsc = pushDialogEsc(() => emit('close'))
  window.addEventListener('keydown', onTab)
  // 锁背景滚动：手机上在弹窗里滑到底，页面不会跟着一起滚
  prevFocus = document.activeElement as HTMLElement | null
  prevOverflow = document.body.style.overflow
  document.body.style.overflow = 'hidden'
  panelEl.value?.focus()
})
onBeforeUnmount(() => {
  popEsc?.()
  popEsc = null
  window.removeEventListener('keydown', onTab)
  document.body.style.overflow = prevOverflow
  prevFocus?.focus?.()
})
</script>

<template>
  <Teleport to="body">
    <div class="mask" @click.self="props.maskClose && emit('close')">
      <div
        ref="panelEl"
        class="panel"
        :style="{ width: `min(${props.width}px, calc(100vw - 32px))` }"
        role="dialog"
        aria-modal="true"
        tabindex="-1"
      >
        <header class="hd">
          <div class="hd-text">
            <h3>{{ props.title }}</h3>
            <p v-if="props.subtitle" class="sub">{{ props.subtitle }}</p>
          </div>
          <button class="x" type="button" aria-label="关闭" @click="emit('close')">×</button>
        </header>
        <!-- 纯确认类弹窗没有正文，别留一块空白 -->
        <div v-if="$slots.default" class="body">
          <slot />
        </div>
        <footer v-if="$slots.footer" class="ft">
          <slot name="footer" />
        </footer>
      </div>
    </div>
  </Teleport>
</template>

<style scoped>
.mask {
  position: fixed;
  inset: 0;
  z-index: 90;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: var(--sp-4);
  background: rgb(20 24 22 / 42%);
  backdrop-filter: blur(2px);
}

.panel {
  display: flex;
  flex-direction: column;
  max-height: min(82vh, 720px);
  background: var(--surface);
  border: 1px solid var(--line);
  border-radius: var(--r-8);
  box-shadow: 0 24px 60px rgb(0 0 0 / 18%);
  overflow: hidden;
}

.panel:focus {
  outline: none;
}

.hd {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: var(--sp-3);
  padding: var(--sp-4) var(--sp-5) var(--sp-3);
  border-bottom: 1px solid var(--line);
}

.hd-text h3 {
  margin: 0 0 4px;
  font-family: var(--font-serif);
  font-size: var(--fz-h3);
  color: var(--ink);
}

.sub {
  margin: 0;
  color: var(--ink-3);
  font-size: var(--fz-caption);
  line-height: 1.6;
}

.x {
  flex: none;
  padding: 2px 4px;
  border: 0;
  background: transparent;
  color: var(--ink-3);
  font-size: 20px;
  line-height: 1;
  cursor: pointer;
}

.x:hover {
  color: var(--ink);
}

.body {
  flex: 1;
  min-height: 0;
  padding: var(--sp-4) var(--sp-5);
  overflow-y: auto;
}

.ft {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  padding: var(--sp-3) var(--sp-5);
  border-top: 1px solid var(--line);
}
</style>