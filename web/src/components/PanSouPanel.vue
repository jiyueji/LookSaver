<script setup lang="ts">
// 「来源」页的盘搜（PanSou）面板。
//
// 盘搜本身不是采集站，也不是书源规则：它是一个网盘搜索聚合接口，
// 给它一个关键词，它回一批「夸克 / 百度 / 阿里 / 115」的分享链接。
// 所以这里没有规则、没有分类，只有一条内置地址和一个开关。
import { computed, onMounted, ref } from 'vue'
import AppButton from './AppButton.vue'
import { confirm } from '../lib/confirm'
import {
  listMediaSources,
  saveMediaSources,
  mediaSourcesHealth,
  ApiError,
  type MediaSourceConfig
} from '../api/client'

const emit = defineEmits<{ changed: [] }>()

// 内置实例。用户可以在下面几行里改成自建地址（自建实例少被限流）。
const BUILTIN = 'https://so.252035.xyz'
const BUILTIN_NAME = 'PanSou'

const all = ref<MediaSourceConfig[]>([])
const busy = ref(false)
const msg = ref('')
const msgKind = ref<'ok' | 'warn' | 'err'>('ok')

const rows = computed(() => all.value.filter((s) => s.type === 'pansou'))
const on = computed(() => rows.value.some((r) => r.enabled))

// 检测结果：name → 一句话
const health = ref<Record<string, { ok: boolean; text: string }>>({})
const probing = ref('')

function say(text: string, kind: 'ok' | 'warn' | 'err' = 'ok') {
  msg.value = text
  msgKind.value = kind
}

async function load() {
  try {
    const r = await listMediaSources()
    all.value = r.sources ?? []
  } catch (e) {
    say(e instanceof ApiError ? e.message : '读取来源失败', 'err')
  }
}

/** 写回整份清单：别的类型的源原样带回去，只动 pansou 那几条 */
async function persist(next: MediaSourceConfig[], okText: string) {
  busy.value = true
  try {
    await saveMediaSources(next)
    all.value = next
    say(okText, 'ok')
    emit('changed')
  } catch (e) {
    say(e instanceof ApiError ? e.message : '保存失败', 'err')
  } finally {
    busy.value = false
  }
}

/** 开关：还没有这条就当场建一条（地址用界面上填的） */
async function toggle() {
  if (busy.value) return
  const cur = rows.value[0]
  if (!cur) {
    const item: MediaSourceConfig = { name: BUILTIN_NAME, type: 'pansou', base: BUILTIN, enabled: true }
    await persist([...all.value, item], '盘搜已开启，搜索时会一起查网盘')
    return
  }
  const next = all.value.map((s) => (s === cur ? { ...s, enabled: !s.enabled } : s))
  await persist(next, cur.enabled ? '盘搜已关闭，搜索不再查网盘' : '盘搜已开启')
}

/** 改地址：直接写进配置，回车或点保存都行 */
async function saveBase(r: MediaSourceConfig, base: string) {
  const v = base.trim().replace(/\/+$/, '')
  if (!v) {
    say('地址不能为空', 'warn')
    return
  }
  if (!/^https?:\/\//i.test(v)) {
    say('地址要以 http:// 或 https:// 开头', 'warn')
    return
  }
  if (v === r.base) return
  const next = all.value.map((s) => (s === r ? { ...s, base: v } : s))
  await persist(next, '地址已保存')
}

/** 检测：让后端真去搜一个词，看能不能拿到链接 */
async function probe(r: MediaSourceConfig) {
  if (probing.value) return
  probing.value = r.name
  try {
    const { sources } = await mediaSourcesHealth(r.name)
    const h = sources?.find((s) => s.name === r.name && s.type === 'pansou')
    if (!h) {
      health.value = { ...health.value, [r.name]: { ok: false, text: '没拿到检测结果' } }
    } else if (h.ok) {
      health.value = { ...health.value, [r.name]: { ok: true, text: `可用 · ${h.count} 条结果 · ${h.elapsedMs}ms` } }
    } else {
      health.value = { ...health.value, [r.name]: { ok: false, text: h.error || '连不上' } }
    }
  } catch (e) {
    health.value = { ...health.value, [r.name]: { ok: false, text: e instanceof ApiError ? e.message : '检测失败' } }
  } finally {
    probing.value = ''
  }
}

/** 删掉自建的那条，回到「没配」状态 */
async function remove(r: MediaSourceConfig) {
  const ok = await confirm({
    title: '删掉这条盘搜？',
    message: `${r.name}（${r.base}）删掉后，搜索不会再查这个实例。`,
    okText: '删除',
    danger: true
  })
  if (!ok) return
  await persist(all.value.filter((s) => s !== r), '已删除')
}

onMounted(load)
</script>

<template>
  <div class="panel">
    <div class="hero" :class="{ on }">
      <div class="hd">
        <div class="tt">
          <h2>PanSou 盘搜</h2>
          <span class="chip" :class="on ? 'ok' : ''">{{ on ? '已开启' : '已关闭' }}</span>
        </div>
        <button class="switch" :class="{ on }" :disabled="busy" :title="on ? '关闭' : '开启'" @click="toggle" />
      </div>
      <p class="note">
        开启后，找书 / 找片会多搜一路网盘：结果按标题并进已有的卡，能转存的直接转存，
        不能的复制链接和提取码。
      </p>
      <p class="note dim">公开实例会限流，慢了就换成自建地址。</p>
    </div>

    <p v-if="msg" class="msg" :class="msgKind">{{ msg }}</p>

    <div v-if="rows.length" class="list">
      <div v-for="r in rows" :key="r.name" class="item">
        <div class="iline">
          <span class="dot" :class="r.enabled ? 'on' : 'off'" />
          <span class="nm">{{ r.name }}</span>
          <span v-if="r.base.replace(/\/+$/, '') === BUILTIN" class="chip">内置</span>
          <span v-else class="chip">自建</span>
          <span v-if="health[r.name]" class="hx" :class="{ bad: !health[r.name].ok }">{{ health[r.name].text }}</span>
          <div class="sp" />
          <AppButton size="sm" :disabled="!!probing || busy" @click="probe(r)">
            {{ probing === r.name ? '检测中…' : '检测' }}
          </AppButton>
          <button class="link" :disabled="busy" @click="remove(r)">删除</button>
        </div>
        <div class="iline">
          <input
            class="in"
            type="text"
            :value="r.base"
            placeholder="https://so.252035.xyz"
            @keydown.enter="saveBase(r, ($event.target as HTMLInputElement).value)"
            @blur="saveBase(r, ($event.target as HTMLInputElement).value)"
          />
        </div>
      </div>
    </div>

    <div v-else class="empty">
      <p>还没有配盘搜。点上面的开关就会内置一条 <b>{{ BUILTIN }}</b>。</p>
    </div>
  </div>
</template>

<style scoped>
.panel {
  display: flex;
  flex-direction: column;
  gap: 14px;
}

.hero {
  border: 1px solid var(--line);
  border-radius: 14px;
  padding: 16px 18px;
  background: var(--surface);
}

.hero.on {
  border-color: color-mix(in srgb, var(--accent) 45%, var(--line));
  box-shadow: 0 0 0 3px color-mix(in srgb, var(--accent) 8%, transparent);
}

.hd {
  display: flex;
  align-items: center;
  gap: 12px;
}

.tt {
  display: flex;
  align-items: center;
  gap: 10px;
}

.tt h2 {
  margin: 0;
  font-size: 16px;
  font-weight: 600;
  color: var(--ink);
}

.note {
  margin: 10px 0 0;
  font-size: 13px;
  line-height: 1.7;
  color: var(--ink-2);
}

.note.dim {
  margin-top: 4px;
  color: var(--ink-3);
  font-size: 12px;
}

.switch {
  margin-left: auto;
  width: 42px;
  height: 24px;
  border-radius: 999px;
  border: 1px solid var(--line);
  background: var(--bg);
  position: relative;
  cursor: pointer;
  transition: background 0.18s, border-color 0.18s;
  flex: none;
}

.switch::after {
  content: '';
  position: absolute;
  top: 2px;
  left: 2px;
  width: 18px;
  height: 18px;
  border-radius: 50%;
  background: var(--ink-3, #9a968e);
  transition: transform 0.18s, background 0.18s;
}

.switch.on {
  background: color-mix(in srgb, var(--accent) 18%, transparent);
  border-color: var(--accent);
}

.switch.on::after {
  transform: translateX(18px);
  background: var(--accent);
}

.msg {
  margin: 0;
  font-size: 13px;
}

.msg.ok {
  color: var(--accent);
}
.msg.warn {
  color: var(--warn);
}
.msg.err {
  color: var(--danger, #b3261e);
}

.list {
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.item {
  border: 1px solid var(--line);
  border-radius: 12px;
  padding: 12px 14px;
  background: var(--surface);
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.iline {
  display: flex;
  align-items: center;
  gap: 10px;
  min-width: 0;
}

.dot {
  width: 8px;
  height: 8px;
  border-radius: 50%;
  background: var(--line);
  flex: none;
}

.dot.on {
  background: var(--accent);
}

.nm {
  font-size: 13px;
  font-weight: 600;
  color: var(--ink);
  white-space: nowrap;
}

.hx {
  font-size: 12px;
  color: var(--ink-3);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.hx.bad {
  color: var(--danger, #b3261e);
}

.sp {
  flex: 1;
}

.chip {
  font-size: 11px;
  padding: 1px 8px;
  border-radius: 999px;
  border: 1px solid var(--line);
  color: var(--ink-3);
  flex: none;
}

.chip.ok {
  border-color: color-mix(in srgb, var(--accent) 40%, var(--line));
  color: var(--accent);
}

.in {
  flex: 1;
  min-width: 0;
  font-family: inherit;
  font-size: 12px;
  padding: 7px 10px;
  border: 1px solid var(--line);
  border-radius: 8px;
  background: var(--bg);
  color: var(--ink);
}

.in:focus {
  outline: none;
  border-color: var(--accent);
}

.link {
  border: none;
  background: none;
  color: var(--ink-3);
  font-family: inherit;
  font-size: 12px;
  cursor: pointer;
  padding: 2px 4px;
}

.link:hover {
  color: var(--danger, #b3261e);
}

.empty {
  border: 1px dashed var(--line);
  border-radius: 12px;
  padding: 18px;
  color: var(--ink-3);
  font-size: 13px;
}

.empty p {
  margin: 0;
}
</style>
