<script setup lang="ts">
// 源订阅：把「别人的采集站清单」当一个会自己更新的源。
//
// 为什么值得做：采集站换域名极频繁，手填一次两周全红。订阅一个远程清单，
// 服务端每小时对一次（各自按 1/3/7/14/30 天的间隔），新增的自动补进来。
// 三条规矩写在界面上，别让人猜：只增不删、连续失败 3 次暂停、删订阅不删源。
import { onMounted, ref } from 'vue'
import AppButton from './AppButton.vue'
import {
  listSubscriptions,
  createSubscription,
  patchSubscription,
  deleteSubscription,
  refreshSubscription,
  type MediaSubscription
} from '../api/client'
import { toastError, toastInfo, toastSuccess } from '../lib/toast'

const emit = defineEmits<{ changed: [] }>()

const items = ref<MediaSubscription[]>([])
const intervals = ref<number[]>([1, 3, 7, 14, 30])
const loading = ref(false)
const open = ref(false)
/** 正在刷新 / 新建的订阅 id，用来把按钮变成「刷新中…」 */
const busyId = ref('')

const form = ref({ name: '', url: '', intervalDays: 7 })

async function load() {
  loading.value = true
  try {
    const r = await listSubscriptions()
    items.value = r.items || []
    if (r.intervals?.length) intervals.value = r.intervals
  } catch (e: any) {
    // 普通用户打开来源页不该被这条红字打扰：订阅本来就只给管理员看
    if (!String(e?.message || '').includes('管理员')) toastError(e?.message || '读不到订阅')
  } finally {
    loading.value = false
  }
}

async function add() {
  const url = form.value.url.trim()
  if (!url) {
    toastInfo('先填一个清单地址')
    return
  }
  busyId.value = 'new'
  try {
    const r = await createSubscription({
      name: form.value.name.trim(),
      url,
      intervalDays: form.value.intervalDays
    })
    if (r.warning) {
      toastInfo(`订阅已保存，但这次没拉到站点：${r.warning}`)
    } else {
      toastSuccess(`已订阅，同步到 ${r.item?.count ?? 0} 个站点`)
    }
    form.value = { name: '', url: '', intervalDays: 7 }
    await load()
    emit('changed')
  } catch (e: any) {
    toastError(e?.message || '订阅失败')
  } finally {
    busyId.value = ''
  }
}

async function refresh(s: MediaSubscription) {
  busyId.value = s.id
  try {
    const r = await refreshSubscription(s.id)
    if (r.ok) toastSuccess(`${s.name}：同步到 ${r.item?.count ?? 0} 个站点`)
    else toastError(r.error || '这次没拉到站点')
    await load()
    emit('changed')
  } catch (e: any) {
    toastError(e?.message || '刷新失败')
  } finally {
    busyId.value = ''
  }
}

async function toggle(s: MediaSubscription) {
  try {
    // 暂停状态下点一下 = 继续（顺带清零失败次数）
    await patchSubscription(s.id, s.paused ? { resume: true } : { enabled: !s.enabled })
    await load()
  } catch (e: any) {
    toastError(e?.message || '改不了状态')
  }
}

async function changeInterval(s: MediaSubscription, days: number) {
  try {
    await patchSubscription(s.id, { intervalDays: days })
    await load()
  } catch (e: any) {
    toastError(e?.message || '改不了间隔')
  }
}

async function remove(s: MediaSubscription) {
  try {
    await deleteSubscription(s.id)
    toastInfo(`已取消订阅「${s.name}」，已经同步进来的源保留着`)
    await load()
  } catch (e: any) {
    toastError(e?.message || '删不掉')
  }
}

function when(ts: number) {
  if (!ts) return '还没跑过'
  const d = new Date(ts * 1000)
  const pad = (n: number) => String(n).padStart(2, '0')
  return `${d.getMonth() + 1}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`
}

function stateOf(s: MediaSubscription) {
  if (s.paused) return { cls: 'bad', text: '已暂停' }
  if (!s.enabled) return { cls: 'off', text: '已停用' }
  if (s.fails > 0) return { cls: 'warn', text: `失败 ${s.fails} 次` }
  if (!s.lastOK) return { cls: 'idle', text: '还没成功过' }
  return { cls: 'ok', text: '正常' }
}

onMounted(load)
</script>

<template>
  <div class="subs">
    <button type="button" class="sub-head" @click="open = !open">
      <span class="caret" :class="{ open }">▸</span>
      <span class="sub-title">订阅</span>
      <span class="chip">{{ items.length }} 份</span>
      <span v-if="items.some((s) => s.paused)" class="chip bad">有暂停</span>
      <span class="hint">远程清单，只增不删</span>
    </button>

    <div v-if="open" class="sub-body">
      <ul v-if="items.length" class="sub-list">
        <li v-for="s in items" :key="s.id" class="sub-row">
          <div class="sr-main">
            <p class="sr-name">
              {{ s.name }}
              <span class="st" :class="stateOf(s).cls">{{ stateOf(s).text }}</span>
            </p>
            <p class="sr-url" :title="s.url">{{ s.url }}</p>
            <p class="sr-meta">
              <span>上次：{{ when(s.lastRun) }}</span>
              <span v-if="s.count">清单 {{ s.count }} 站</span>
              <span v-if="s.lastError" class="err" :title="s.lastError">{{ s.lastError }}</span>
            </p>
          </div>
          <div class="sr-acts">
            <select
              class="iv"
              :value="s.intervalDays"
              title="刷新间隔"
              @change="changeInterval(s, Number(($event.target as HTMLSelectElement).value))"
            >
              <option v-for="d in intervals" :key="d" :value="d">每 {{ d }} 天</option>
            </select>
            <AppButton size="sm" :disabled="busyId === s.id" @click="refresh(s)">
              {{ busyId === s.id ? '同步中…' : '立即同步' }}
            </AppButton>
            <AppButton size="sm" @click="toggle(s)">
              {{ s.paused ? '继续' : s.enabled ? '停用' : '启用' }}
            </AppButton>
            <button type="button" class="del" @click="remove(s)">取消</button>
          </div>
        </li>
      </ul>
      <p v-else-if="!loading" class="empty hint">还没有订阅。填一个清单地址（TVBox 配置或一份源 JSON 都行）。</p>

      <div class="add">
        <input v-model="form.url" class="in grow" type="text" placeholder="清单地址，例如 https://example.com/tvbox.json" />
        <input v-model="form.name" class="in" type="text" placeholder="名字（可留空）" />
        <select v-model.number="form.intervalDays" class="iv">
          <option v-for="d in intervals" :key="d" :value="d">每 {{ d }} 天</option>
        </select>
        <AppButton size="sm" variant="primary" :disabled="busyId === 'new'" @click="add">
          {{ busyId === 'new' ? '订阅中…' : '订阅' }}
        </AppButton>
      </div>
      <p class="hint tiny">
        只往「影视源」里加站点，不删已有的；取消订阅也不会删同步进来的源。
      </p>
    </div>
  </div>
</template>

<style scoped>
.subs {
  border-bottom: 1px solid var(--line);
  padding-bottom: var(--sp-3);
  margin-bottom: var(--sp-3);
}

.sub-head {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  width: 100%;
  padding: 6px 0;
  border: 0;
  background: transparent;
  color: inherit;
  cursor: pointer;
  text-align: left;
  flex-wrap: wrap;
}

.caret {
  display: inline-block;
  font-size: 10px;
  color: var(--ink-3);
  transition: transform 0.15s ease;
}

.caret.open {
  transform: rotate(90deg);
}

.sub-title {
  font-weight: 600;
  font-size: var(--fz-body-s);
}

.chip {
  font-size: var(--fz-caption);
  border: 1px solid var(--line);
  border-radius: var(--r-6);
  padding: 0 6px;
  color: var(--ink-2);
}

.chip.bad {
  color: #a4402f;
  border-color: rgba(164, 64, 47, 0.35);
  background: rgba(164, 64, 47, 0.1);
}

.hint {
  font-size: var(--fz-caption);
  color: var(--ink-3);
}

.tiny {
  margin: 6px 0 0;
}

.sub-body {
  margin-top: var(--sp-2);
}

.sub-list {
  list-style: none;
  margin: 0 0 var(--sp-3);
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.sub-row {
  display: flex;
  align-items: center;
  gap: var(--sp-3);
  padding: 8px 10px;
  border: 1px solid var(--line);
  border-radius: var(--r-8);
  background: var(--surface);
  flex-wrap: wrap;
}

.sr-main {
  min-width: 0;
  flex: 1 1 260px;
}

.sr-name {
  margin: 0;
  font-size: var(--fz-body-s);
  font-weight: 600;
  display: flex;
  gap: 8px;
  align-items: center;
}

.st {
  font-weight: 400;
  font-size: var(--fz-caption);
  border-radius: var(--r-6);
  padding: 0 6px;
  border: 1px solid transparent;
}

.st.ok {
  color: #1f6b4a;
  background: rgba(47, 107, 95, 0.12);
}

.st.warn {
  color: #7a5d0f;
  background: rgba(201, 162, 39, 0.16);
}

.st.bad {
  color: #a4402f;
  background: rgba(164, 64, 47, 0.12);
}

.st.off,
.st.idle {
  color: var(--ink-3);
  background: var(--surface-2);
}

.sr-url {
  margin: 2px 0 0;
  font-size: var(--fz-caption);
  color: var(--ink-3);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.sr-meta {
  margin: 2px 0 0;
  display: flex;
  gap: 10px;
  flex-wrap: wrap;
  font-size: var(--fz-caption);
  color: var(--ink-3);
}

.sr-meta .err {
  color: #a4402f;
  max-width: 38em;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.sr-acts {
  display: flex;
  gap: 6px;
  align-items: center;
  flex-wrap: wrap;
}

.iv {
  padding: 4px 6px;
  border: 1px solid var(--line);
  border-radius: var(--r-6);
  background: var(--bg, #fff);
  color: inherit;
  font: inherit;
  font-size: var(--fz-caption);
}

.del {
  border: 0;
  background: transparent;
  color: var(--ink-3);
  font-size: var(--fz-caption);
  cursor: pointer;
  text-decoration: underline;
}

.del:hover {
  color: #a4402f;
}

.add {
  display: flex;
  gap: 6px;
  flex-wrap: wrap;
  align-items: center;
}

.in {
  padding: 6px 8px;
  border: 1px solid var(--line);
  border-radius: var(--r-6);
  background: var(--bg, #fff);
  color: inherit;
  font: inherit;
  font-size: var(--fz-body-s);
  width: 180px;
}

.in.grow {
  flex: 1 1 260px;
}
</style>