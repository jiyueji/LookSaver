<script setup lang="ts">
import { toasts, dismissToast } from '../lib/toast'

function mark(kind: string) {
  if (kind === 'error') return '!'
  if (kind === 'success') return '✓'
  return 'i'
}
</script>

<template>
  <div class="toasts" aria-live="assertive" aria-atomic="false">
    <TransitionGroup name="toast">
      <div v-for="t in toasts" :key="t.id" class="toast" :class="t.kind" role="status">
        <span class="mark" aria-hidden="true">{{ mark(t.kind) }}</span>
        <p class="msg">{{ t.message }}</p>
        <button class="close" type="button" aria-label="关闭提示" @click="dismissToast(t.id)">×</button>
      </div>
    </TransitionGroup>
  </div>
</template>

<style scoped>
.toasts {
  position: fixed;
  top: calc(var(--nav-h) + var(--sp-3));
  right: var(--sp-6);
  /* 弹窗遮罩是 90：toast 必须压过它，否则弹窗里操作失败时提示被遮罩盖糊 */
  z-index: 130;
  display: flex;
  flex-direction: column;
  gap: var(--sp-2);
  width: min(380px, calc(100vw - var(--sp-6) * 2));
  pointer-events: none;
}

.toast {
  pointer-events: auto;
  display: flex;
  align-items: flex-start;
  gap: var(--sp-3);
  padding: 12px 12px 12px var(--sp-4);
  background: var(--surface);
  border: 1px solid var(--line);
  border-left: 3px solid var(--warn);
  border-radius: var(--r-8);
  box-shadow: var(--shadow-md);
}

.toast.success {
  border-left-color: var(--ok);
}

.toast.info {
  border-left-color: var(--drive);
}

.mark {
  flex: 0 0 auto;
  width: 18px;
  height: 18px;
  margin-top: 2px;
  border-radius: 50%;
  background: var(--warn-soft);
  color: var(--warn);
  font-size: 12px;
  font-weight: 700;
  line-height: 18px;
  text-align: center;
}

.toast.success .mark {
  background: var(--ok-soft);
  color: var(--ok);
}

.toast.info .mark {
  background: var(--drive-soft);
  color: var(--drive);
}

.msg {
  flex: 1;
  margin: 0;
  font-size: var(--fz-body-s);
  line-height: 1.55;
  color: var(--ink);
  word-break: break-word;
}

.close {
  flex: 0 0 auto;
  border: 0;
  background: transparent;
  color: var(--ink-3);
  font-size: 16px;
  line-height: 1;
  padding: 2px 4px;
  cursor: pointer;
  border-radius: var(--r-6);
}

.close:hover {
  color: var(--ink);
  background: var(--surface-2);
}

/* 进场：从右侧滑入 + 淡入；出场：淡出并收掉高度 */
.toast-enter-active,
.toast-leave-active {
  transition:
    opacity 0.18s ease,
    transform 0.18s ease;
}

.toast-enter-from,
.toast-leave-to {
  opacity: 0;
  transform: translateX(12px);
}
</style>
