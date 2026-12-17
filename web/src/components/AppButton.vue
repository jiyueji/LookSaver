<script setup lang="ts">
withDefaults(
  defineProps<{
    variant?: 'primary' | 'secondary' | 'ghost' | 'danger'
    size?: 'sm' | 'md'
    disabled?: boolean
    block?: boolean
  }>(),
  { variant: 'secondary', size: 'md', disabled: false, block: false }
)
</script>

<template>
  <button
    class="btn"
    :class="[variant, size, { block }]"
    :disabled="disabled"
    type="button"
  >
    <slot />
  </button>
</template>

<style scoped>
.btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 6px;
  border-radius: var(--r-6);
  border: 1px solid transparent;
  cursor: pointer;
  transition: background 120ms ease, border-color 120ms ease, color 120ms ease;
  white-space: nowrap;
  font-size: var(--fz-body);
  padding: 8px 18px;
  line-height: 1.4;
}

.btn:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}

.sm {
  font-size: var(--fz-body-s);
  padding: 5px 12px;
}

.block {
  width: 100%;
}

.primary {
  background: var(--accent);
  color: var(--accent-ink);
}

.primary:hover:not(:disabled) {
  background: #285c52;
}

.secondary {
  background: var(--surface);
  border-color: var(--line);
  color: var(--ink);
}

.secondary:hover:not(:disabled) {
  border-color: var(--ink-3);
}

.ghost {
  background: transparent;
  color: var(--ink-2);
  padding: 4px 8px;
}

.ghost:hover:not(:disabled) {
  color: var(--ink);
  background: var(--surface-2);
}

/* 删除 / 清空这类不可逆动作：描边红，别用实心红抢主按钮的注意力 */
.danger {
  background: var(--surface);
  border-color: var(--warn);
  color: var(--warn);
}

.danger:hover:not(:disabled) {
  background: var(--warn);
  color: #fff;
}
</style>
