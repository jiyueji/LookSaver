<script setup lang="ts">
// Ctrl/⌘+K 命令面板：跳页 + 搜当前输入 + 切配色。
// 顶栏十来个入口在窄窗口会横滑，有了它就不用去翻。
import { computed, nextTick, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { getUser } from '../api/client'
import { theme, toggleTheme } from '../lib/theme'

const props = defineProps<{ open: boolean }>()
const emit = defineEmits<{ close: [] }>()

const router = useRouter()
const q = ref('')
const active = ref(0)
const inputEl = ref<HTMLInputElement | null>(null)

type Cmd = {
  id: string
  label: string
  hint?: string
  group: string
  run: () => void
}

const navCmds = computed<Cmd[]>(() => {
  const admin = getUser()?.role === 'admin'
  const all: Array<[string, string, string]> = [
    ['/', '搜索', '书 / 影视 / 音乐一起搜'],
    ['/discover', '发现', '豆瓣口碑榜'],
    ['/shelf', '书架', '在追的书和读到哪'],
    ['/library', '影库', '收进来的影视'],
    ['/music', '音仓', '歌单与在线听'],
    ['/live', '直播', '频道与节目单'],
    ['/tasks', '任务', '下载 / 转存进度'],
    ['/drives', '网盘', '绑定的网盘账号'],
    ['/shares', '频道源', 'TG 频道抓取'],
    ['/sources', '来源', '书源 / 影视源'],
    ['/settings', '设置', '导出与偏好']
  ]
  return all
    .filter(([p]) => admin || !['/shares', '/sources', '/settings'].includes(p))
    .map(([path, label, hint]) => ({
      id: `nav:${path}`,
      label,
      hint,
      group: '去往',
      run: () => router.push(path)
    }))
})

const items = computed<Cmd[]>(() => {
  const kw = q.value.trim().toLowerCase()
  const base = navCmds.value.filter((c) => !kw || c.label.toLowerCase().includes(kw) || (c.hint ?? '').toLowerCase().includes(kw))
  const out = [...base]
  if (kw) {
    out.unshift({
      id: 'search',
      label: `搜索「${q.value.trim()}」`,
      hint: '回车直接搜书 / 影视 / 音乐',
      group: '动作',
      run: () => router.push({ path: '/', query: { q: q.value.trim() } })
    })
  }
  out.push({
    id: 'theme',
    label: theme.value === 'dark' ? '切到浅色' : '切到深色',
    hint: '夜间看片不刺眼',
    group: '动作',
    run: toggleTheme
  })
  return out
})

watch(
  () => props.open,
  (v) => {
    if (!v) return
    q.value = ''
    active.value = 0
    void nextTick(() => inputEl.value?.focus())
  }
)

watch(q, () => (active.value = 0))

function move(d: number) {
  const n = items.value.length
  if (!n) return
  active.value = (active.value + d + n) % n
}

function pick(i = active.value) {
  const cmd = items.value[i]
  if (!cmd) return
  emit('close')
  cmd.run()
}

function onKey(e: KeyboardEvent) {
  if (e.key === 'Escape') {
    emit('close')
    return
  }
  if (e.key === 'ArrowDown') {
    e.preventDefault()
    move(1)
  } else if (e.key === 'ArrowUp') {
    e.preventDefault()
    move(-1)
  } else if (e.key === 'Enter') {
    e.preventDefault()
    pick()
  }
}
</script>

<template>
  <Teleport to="body">
    <div v-if="props.open" class="mask" @click.self="emit('close')">
      <div class="palette" role="dialog" aria-modal="true" aria-label="快速跳转">
        <div class="field">
          <svg viewBox="0 0 24 24" aria-hidden="true" class="ico">
            <circle cx="11" cy="11" r="6.2" fill="none" stroke="currentColor" stroke-width="1.8" />
            <path d="M15.6 15.6L20 20" stroke="currentColor" stroke-width="1.8" fill="none" />
          </svg>
          <input
            ref="inputEl"
            v-model="q"
            type="text"
            placeholder="跳转到页面，或直接搜点什么"
            autocomplete="off"
            spellcheck="false"
            @keydown="onKey"
          />
          <kbd>esc</kbd>
        </div>

        <ul class="list" role="listbox">
          <li v-for="(c, i) in items" :key="c.id" role="option" :aria-selected="i === active">
            <button type="button" :class="{ on: i === active }" @mouseenter="active = i" @click="pick(i)">
              <span class="lb">{{ c.label }}</span>
              <span v-if="c.hint" class="hint">{{ c.hint }}</span>
              <span class="grp">{{ c.group }}</span>
            </button>
          </li>
        </ul>

        <footer class="ft">
          <span><kbd>↑</kbd><kbd>↓</kbd> 选择</span>
          <span><kbd>↵</kbd> 打开</span>
        </footer>
      </div>
    </div>
  </Teleport>
</template>

<style scoped>
.mask {
  position: fixed;
  inset: 0;
  z-index: 95;
  display: flex;
  justify-content: center;
  padding: 12vh var(--sp-4) var(--sp-4);
  background: rgb(16 20 18 / 46%);
  backdrop-filter: blur(3px);
}

.palette {
  width: min(560px, 100%);
  max-height: 68vh;
  display: flex;
  flex-direction: column;
  background: var(--surface);
  border: 1px solid var(--line);
  border-radius: var(--r-12);
  box-shadow: 0 30px 70px rgb(0 0 0 / 30%);
  overflow: hidden;
}

.field {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  padding: 12px var(--sp-4);
  border-bottom: 1px solid var(--line);
}

.field .ico {
  width: 17px;
  height: 17px;
  color: var(--ink-3);
  flex: none;
}

.field input {
  flex: 1;
  min-width: 0;
  border: 0;
  background: transparent;
  color: var(--ink);
  font-size: var(--fz-body);
  outline: none;
  padding: 4px 0;
}

kbd {
  padding: 1px 5px;
  border: 1px solid var(--line);
  border-radius: 4px;
  background: var(--surface-2);
  color: var(--ink-3);
  font-family: inherit;
  font-size: 10.5px;
  line-height: 1.6;
}

.list {
  margin: 0;
  padding: 6px;
  list-style: none;
  overflow-y: auto;
}

.list button {
  width: 100%;
  display: flex;
  align-items: baseline;
  gap: var(--sp-2);
  padding: 8px 10px;
  border: 0;
  border-radius: var(--r-6);
  background: transparent;
  color: var(--ink);
  font-size: var(--fz-body);
  text-align: left;
  cursor: pointer;
}

.list button.on {
  background: var(--accent-soft);
  color: var(--ink);
}

.lb {
  font-weight: 500;
}

.hint {
  flex: 1;
  min-width: 0;
  color: var(--ink-3);
  font-size: var(--fz-caption);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.grp {
  flex: none;
  color: var(--ink-3);
  font-size: 10.5px;
  letter-spacing: 0.06em;
}

.ft {
  display: flex;
  gap: var(--sp-4);
  padding: 8px var(--sp-4);
  border-top: 1px solid var(--line);
  color: var(--ink-3);
  font-size: 11px;
}

.ft kbd {
  margin-right: 3px;
}
</style>
