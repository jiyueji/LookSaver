<script setup lang="ts">
// 一串网盘分享链接：盘名 + 链接 + 提取码 + 复制按钮。
//
// 为什么单独成组件：没绑网盘、或绑的账号都存不了这条分享时，
// 转存弹窗要退化成「把链接抄给用户自己保存」。这个列表在两个分支里
// 都得出现，复制逻辑也只该有一份。
import { computed, ref } from 'vue'
import { toastError, toastSuccess } from '../lib/toast'
import { canTransfer, driveLabel, platformOf, shareCopyText } from '../utils/shareLink'

const props = defineProps<{
  offers: { driveType?: string; url: string; passcode?: string; source?: string }[]
}>()

const rows = computed(() =>
  (props.offers || [])
    .filter((o) => !!o.url)
    .map((o) => {
      const drive = o.driveType || platformOf(o.url) || 'other'
      return {
        url: o.url,
        code: (o.passcode || '').trim(),
        drive,
        label: driveLabel(drive),
        transferable: canTransfer(o.url),
        source: (o.source || '').trim()
      }
    })
)

const copying = ref('')

async function copyOne(url: string, code: string, label: string) {
  const text = shareCopyText(url, code)
  if (!text) return
  copying.value = url
  try {
    await navigator.clipboard.writeText(text)
    toastSuccess(code ? `已复制${label}链接和提取码` : `已复制${label}链接`)
  } catch {
    toastError('复制失败，手动选中链接吧：' + text)
  } finally {
    copying.value = ''
  }
}
</script>

<template>
  <ul class="links">
    <li v-for="o in rows" :key="o.url">
      <div class="top">
        <b class="drive">{{ o.label }}</b>
        <span v-if="o.code" class="code">提取码 <code>{{ o.code }}</code></span>
        <span v-if="o.transferable" class="ok">可一键转存</span>
        <span v-else class="manual">需自己保存</span>
        <span v-if="o.source" class="src">{{ o.source }}</span>
      </div>
      <p class="url" :title="o.url">{{ o.url }}</p>
      <div class="acts">
        <button class="btn" type="button" :disabled="copying === o.url" @click="copyOne(o.url, o.code, o.label)">
          {{ copying === o.url ? '复制中…' : o.code ? '复制链接和提取码' : '复制链接' }}
        </button>
        <a class="btn ghost" :href="o.url" target="_blank" rel="noreferrer">打开</a>
      </div>
    </li>
  </ul>
</template>

<style scoped>
.links {
  margin: 0;
  padding: 0;
  list-style: none;
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.links li {
  padding: 9px 11px;
  border: 1px solid var(--line-2);
  border-radius: var(--r-6);
  background: var(--surface-2);
}

.top {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
  font-size: var(--fz-caption);
}

.drive {
  font-size: var(--fz-body-s);
  color: var(--ink);
}

.code {
  color: var(--ink-3);
}

.code code {
  padding: 0 5px;
  border-radius: 4px;
  background: var(--surface);
  color: var(--ink-2);
  letter-spacing: 0.08em;
}

.ok {
  color: var(--accent);
}

.manual {
  color: var(--ink-3);
}

.src {
  margin-left: auto;
  color: #5b4a86;
}

.url {
  margin: 4px 0 7px;
  font-family: var(--font-mono, ui-monospace, monospace);
  font-size: 11.5px;
  color: var(--ink-2);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.acts {
  display: flex;
  gap: 6px;
}

.btn {
  padding: 5px 10px;
  font-family: inherit;
  font-size: var(--fz-caption);
  color: #fff;
  background: var(--accent);
  border: 1px solid var(--accent);
  border-radius: 6px;
  cursor: pointer;
}

.btn:disabled {
  opacity: 0.6;
  cursor: default;
}

.btn.ghost {
  color: var(--ink-2);
  background: var(--surface);
  border-color: var(--line);
  text-decoration: none;
  line-height: 1.5;
}
</style>