<script setup lang="ts">
withDefaults(defineProps<{ name: string; kind?: 'source' | 'drive' | 'legado' }>(), {
  kind: 'source'
})
</script>

<template>
  <span class="badge" :class="kind">{{ name }}</span>
</template>

<style scoped>
.badge {
  display: inline-flex;
  align-items: center;
  height: 20px;
  padding: 0 7px;
  border-radius: 3px;
  font-size: 11.5px;
  letter-spacing: 0.02em;
  background: var(--surface-2);
  border: 1px solid var(--line);
  color: var(--ink-2);
  white-space: nowrap;
}

.legado {
  background: var(--accent-soft);
  border-color: transparent;
  color: var(--accent);
}

.drive {
  background: var(--drive-soft);
  border-color: transparent;
  color: var(--drive);
}
</style>
