<script setup lang="ts">
// 统一的空态：三个「库」页（书架 / 影库 / 音仓）原来各写了一套 h2 + p，
// 字号、间距、按钮位置都不一样。文案由页面给，样式留在这里。
defineProps<{
  title: string
  desc?: string
}>()
</script>

<template>
  <section class="empty">
    <span class="mark" aria-hidden="true">◇</span>
    <h2>{{ title }}</h2>
    <p v-if="desc">{{ desc }}</p>
    <div v-if="$slots.default" class="acts">
      <slot />
    </div>
  </section>
</template>

<style scoped>
.empty {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 6px;
  padding: var(--sp-14) var(--sp-4);
  text-align: center;
  border: 1px dashed var(--line);
  border-radius: var(--r-12);
  background: var(--surface-2);
}

.mark {
  font-size: 22px;
  color: var(--ink-3);
  line-height: 1;
  margin-bottom: 2px;
}

h2 {
  margin: 0;
  font-family: var(--font-serif);
  font-size: var(--fz-h3);
  font-weight: 500;
  color: var(--ink);
}

p {
  margin: 0;
  max-width: 420px;
  color: var(--ink-3);
  font-size: var(--fz-body-s);
  line-height: 1.7;
}

.acts {
  margin-top: var(--sp-3);
  display: flex;
  gap: var(--sp-2);
}
</style>
