<script setup lang="ts">
// 搜索中的占位：一个呼吸的圆环 + 三颗跳动的点 + 骨架行。
//
// 搜索一次要等 4~8 秒（书源并发 + 影音源超时），这段时间页面上什么都不长
// 会让人以为没反应、以为坏了。这里给一块会动的东西：动 = 还在跑。
withDefaults(
  defineProps<{
    /** 主文案，例如「正在搜书」「正在搜索影视和音乐」 */
    label: string
    /** 右侧的计数，例如「已响应 3 / 24」 */
    note?: string
    /** 骨架行数 */
    rows?: number
    /** 竖版封面（书）还是横一点的海报（影视） */
    poster?: 'tall' | 'wide'
  }>(),
  { rows: 2, poster: 'tall', note: '' }
)
</script>

<template>
  <div class="loading">
    <div class="head">
      <span class="ring">
        <svg viewBox="0 0 26 26" aria-hidden="true">
          <circle class="bg" cx="13" cy="13" r="10" />
          <circle class="fg" cx="13" cy="13" r="10" />
        </svg>
      </span>
      <span class="lb">{{ label }}</span>
      <span class="dots" aria-hidden="true"><i /><i /><i /></span>
      <span v-if="note" class="note num">{{ note }}</span>
    </div>

    <div v-for="i in rows" :key="i" class="sk">
      <div class="ph shimmer" :class="poster" />
      <div class="lines">
        <div class="ln w40 shimmer" />
        <div class="ln w70 shimmer" />
        <div v-if="i % 2" class="ln w55 shimmer" />
      </div>
    </div>
  </div>
</template>

<style scoped>
.loading {
  position: relative;
  overflow: hidden;
  display: flex;
  flex-direction: column;
  gap: 14px;
  padding: 16px;
  background: var(--surface);
  border: 1px solid var(--line);
  border-radius: var(--r-12);
}

/* 顶部一条来回跑的光，像进度条但没有具体百分比 */
.loading::after {
  content: '';
  position: absolute;
  inset: 0 0 auto 0;
  height: 2px;
  background: linear-gradient(90deg, transparent, var(--accent), transparent);
  animation: slide 1.6s linear infinite;
}

.head {
  display: flex;
  align-items: center;
  gap: 10px;
  font-size: var(--fz-body-s);
  color: var(--ink-2);
}

.ring {
  width: 26px;
  height: 26px;
  flex: none;
}

.ring svg {
  width: 26px;
  height: 26px;
  animation: spin 1.1s linear infinite;
}

.ring circle {
  fill: none;
  stroke-width: 2.4;
}

.ring .bg {
  stroke: var(--accent-soft);
}

.ring .fg {
  stroke: var(--accent);
  stroke-linecap: round;
  stroke-dasharray: 28 60;
}

.dots {
  display: inline-flex;
  gap: 3px;
}

.dots i {
  width: 4px;
  height: 4px;
  border-radius: 50%;
  background: var(--accent);
  opacity: 0.35;
  animation: bob 1.1s infinite;
}

.dots i:nth-child(2) {
  animation-delay: 0.16s;
}

.dots i:nth-child(3) {
  animation-delay: 0.32s;
}

.note {
  margin-left: auto;
  font-size: 12px;
  color: var(--ink-3);
}

.sk {
  display: flex;
  gap: 14px;
  align-items: flex-start;
}

.ph {
  flex: none;
  border-radius: var(--r-6);
}

.ph.tall {
  width: 62px;
  height: 84px;
}

.ph.wide {
  width: 92px;
  height: 62px;
}

.lines {
  flex: 1;
  max-width: 520px;
  display: flex;
  flex-direction: column;
  gap: 9px;
  padding-top: 6px;
}

.ln {
  height: 10px;
  border-radius: 5px;
}

.w40 {
  width: 40%;
}

.w55 {
  width: 55%;
}

.w70 {
  width: 70%;
}

.shimmer {
  background: linear-gradient(100deg, var(--surface-2) 20%, var(--line-2) 40%, var(--surface-2) 60%);
  background-size: 300% 100%;
  animation: sh 1.4s ease-in-out infinite;
}

@keyframes spin {
  to {
    transform: rotate(360deg);
  }
}

@keyframes bob {
  0%,
  100% {
    opacity: 0.25;
    transform: translateY(0);
  }
  50% {
    opacity: 1;
    transform: translateY(-3px);
  }
}

@keyframes slide {
  from {
    transform: translateX(-100%);
  }
  to {
    transform: translateX(100%);
  }
}

@keyframes sh {
  from {
    background-position: 100% 0;
  }
  to {
    background-position: 0 0;
  }
}

/* 系统开了「减少动态」就安静下来，别晃 */
@media (prefers-reduced-motion: reduce) {
  .ring svg,
  .dots i,
  .shimmer,
  .loading::after {
    animation: none;
  }
}
</style>