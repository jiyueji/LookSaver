<script lang="ts">
import type { MediaSourceHealth } from '../api/client'

// 两个 tab 之间来回切时组件会重建，检测结果放模块级缓存里，
// 回来时还是原样显示，但不会自动再打一次请求。
const healthCache: Record<string, MediaSourceHealth> = {}
</script>

<script setup lang="ts">
// 「来源」页的影视源 / 音乐源面板。
//
// 和书源最大的区别：这里没有解析规则，只有「接口地址」。
// 影视源是苹果CMS 采集接口（到 /api.php/provide/vod 的上一级），
// 音乐源是 NeteaseCloudMusicApi 兼容服务。仓库不带任何地址，用户自己填。
import { computed, onMounted, ref } from 'vue'
import AppButton from './AppButton.vue'
import RecommendSourcesModal from './RecommendSourcesModal.vue'
import SubscriptionsPanel from './SubscriptionsPanel.vue'
import { confirm } from '../lib/confirm'
import {
  listMediaSources,
  saveMediaSources,
  mediaSourcesHealth,
  resetMediaCooldown,
  detectMediaSource,
  importTVBoxSource,
  ApiError,
  type MediaSourceConfig,
  type MediaSourceCooldown,
  type MediaSourceDetect,
  type RecommendSourceItem,
  type TVBoxSite
} from '../api/client'

const props = defineProps<{ mode: 'tv' | 'music' }>()
const emit = defineEmits<{ changed: [] }>()

const all = ref<MediaSourceConfig[]>([])
const json = ref('')
const showImport = ref(false)
const showAdd = ref(false)
const busy = ref(false)
const msg = ref('')
const msgKind = ref<'ok' | 'warn' | 'err'>('ok')

const srcType = computed(() => (props.mode === 'tv' ? 'cms' : 'music'))
const rows = computed(() => all.value.filter((s) => s.type === srcType.value))

/* ---------- 体检：只在你点按钮时才跑，不自动打源站 ---------- */
const health = ref<Record<string, MediaSourceHealth>>({ ...healthCache })
const probed = ref(Object.keys(healthCache).length > 0)
const probing = ref(false)

function hkey(name: string, type: string) {
  return type + '|' + name
}

const okCount = computed(() => rows.value.filter((r) => health.value[hkey(r.name, r.type)]?.ok).length)

/* ---------- 冷却：搜索时连续失败两次的源会停一段时间 ---------- */
const cooldowns = ref<Record<string, MediaSourceCooldown>>({})

function coolingOf(r: MediaSourceConfig): MediaSourceCooldown | undefined {
  const c = cooldowns.value[hkey(r.name, r.type)]
  return c?.cooling ? c : undefined
}

/** 剩余时间说成人话：列表里就一格，太长会挤掉地址列 */
function fmtRemain(sec?: number) {
  const s = sec ?? 0
  if (s < 60) return '不到 1 分钟'
  if (s < 3600) return `${Math.ceil(s / 60)} 分钟`
  if (s < 86400) return `${Math.round(s / 3600)} 小时`
  return `${Math.round(s / 86400)} 天`
}

/** 立即重试：先清掉服务端的冷却记录，再单测这一条 */
async function retryCooldown(r: MediaSourceConfig) {
  const k = hkey(r.name, r.type)
  try {
    await resetMediaCooldown(r.name, r.type)
    delete cooldowns.value[k]
    cooldowns.value = { ...cooldowns.value }
  } catch {
    /* 清不掉也照样测一次：测通了后端自己会把记录清掉 */
  }
  await probeOne(r)
}

async function probe() {
  if (probing.value || !rows.value.length) return
  probing.value = true
  try {
    const r = await mediaSourcesHealth()
    const next: Record<string, MediaSourceHealth> = {}
    for (const h of r.sources ?? []) next[hkey(h.name, h.type)] = h
    health.value = next
    probed.value = true
    // 测通的源后端已经把冷却清了，这里同步一下，别还挂着黄点
    for (const h of r.sources ?? []) {
      if (h.ok) delete cooldowns.value[hkey(h.name, h.type)]
    }
    cooldowns.value = { ...cooldowns.value }
    for (const k of Object.keys(healthCache)) delete healthCache[k]
    Object.assign(healthCache, next)
  } catch {
    // 体检失败不打扰用户：列表照常能看能改，只是没有点
  } finally {
    probing.value = false
  }
}

/** 点的颜色：绿=可用，红=不可用，灰=没测/停用，黄=正在测 */
function dotClass(r: MediaSourceConfig) {
  if (!r.enabled) return 'off'
  const h = health.value[hkey(r.name, r.type)]
  if (probingOne.value === hkey(r.name, r.type)) return 'wait'
  if (h) return h.ok ? 'on' : 'bad'
  // 冷却中的源是「上一次就没通」，不是没测过，用黄色区分
  if (coolingOf(r)) return 'cool'
  return probing.value ? 'wait' : 'idle'
}

/** 状态列一句话：冷却 > 体检结果 > 未检测 */
function whyRow(r: MediaSourceConfig) {
  if (!r.enabled) return '已停用'
  const c = coolingOf(r)
  if (c) return `冷却中 · ${fmtRemain(c.remainSeconds)}后重试`
  return why(health.value[hkey(r.name, r.type)])
}

/** 只测这一条：24 条一起测要十几秒，单条一两秒就回来 */
const probingOne = ref('')

async function probeOne(r: MediaSourceConfig) {
  if (probingOne.value || probing.value) return
  probingOne.value = hkey(r.name, r.type)
  try {
    const res = await mediaSourcesHealth(r.name)
    for (const h of res.sources ?? []) {
      const k = hkey(h.name, h.type)
      health.value[k] = h
      healthCache[k] = h
      if (h.ok) {
        delete cooldowns.value[k]
        cooldowns.value = { ...cooldowns.value }
      }
    }
    probed.value = true
  } catch {
    /* 单条测失败跟全量一样处理：不弹窗，状态列保持「未检测」 */
  } finally {
    probingOne.value = ''
  }
}

/** 后端已经翻成人话了，这里只兜住「太长的原始报错」 */
function why(h?: MediaSourceHealth) {
  if (!h) return probing.value ? '检测中…' : '未检测'
  if (!h.ok) {
    const e = h.error || ''
    // 这条太长了，列表里放不下，摘成一句
    if (e.includes('LX Music')) return '不是接口地址（是 LX 脚本）'
    return e || '用不了'
  }
  return h.count ? `可用 · 搜到 ${h.count} 条` : '可用 · 但没搜到这条'
}

const form = ref({
  name: '',
  base: '',
  type: '' as '' | MediaSourceConfig['type'],
  referer: '',
  level: 'exhigh',
  token: '',
  user: '',
  password: ''
})
const detectUrl = ref('')
const detecting = ref(false)
const detected = ref<MediaSourceDetect | null>(null)

const typeLabel: Record<string, string> = {
  cms: '影视采集站',
  music: '音乐接口',
  subsonic: 'Navidrome / Subsonic',
  jellyfin: 'Jellyfin',
  emby: 'Emby',
  shares: '站内分享库'
}

/** 识别出的类型跟当前 tab 不一致：保存后要去另一个 tab 看，先说清楚 */
const crossTab = computed(() => !!form.value.type && form.value.type !== srcType.value)

/** 识别：真的会去访问那个地址，所以只在点按钮时跑 */
async function detect() {
  const url = detectUrl.value.trim()
  if (!url) {
    say('先把地址粘进来', 'warn')
    return
  }
  detecting.value = true
  detected.value = null
  tvbox.value = []
  say('正在展开配置…', 'warn')
  try {
    const r = await detectMediaSource(url, props.mode)
    detected.value = r
    if (r.base) form.value.base = r.base
    if (r.name) form.value.name = r.name
    if (r.type) form.value.type = r.type as MediaSourceConfig['type']
    if (r.user) form.value.user = r.user
    if (r.password) form.value.password = r.password
    // 粘的是 TVBox / 影视仓 配置：清单已经在这次识别里读好了，直接铺开让用户勾
    if (r.tvboxSites) fillTVBox(r.sites ?? [], '下面都是配置里的站点，默认全选；不想要的取消勾选再点加入。')
    say(r.detail, r.ok ? 'ok' : 'warn')
  } catch (e: any) {
    say(e instanceof ApiError ? e.message : '识别失败', 'err')
  } finally {
    detecting.value = false
  }
}

/* ---------- TVBox / 影视仓 配置导入 ---------- */
// 这类配置是一份站点清单（多仓还只有一层仓库链接），不能存成一条源。
// 读出来的每条站点都带勾选框，默认全选，用户自己剔掉不想要的再保存。
const tvbox = ref<TVBoxSite[] | null>(null)
const tvboxPicked = ref<Record<string, boolean>>({})
const tvboxBusy = ref(false)
const tvboxNote = ref('')

async function readTVBox(src: { url?: string; text?: string }) {
  tvboxBusy.value = true
  tvboxNote.value = ''
  say('正在展开配置里的站点…', 'warn')
  try {
    const r = await importTVBoxSource(src)
    const bits = [`读到 ${r.configs} 份配置，可用站点 ${r.sites.length} 条`]
    if (r.warehouses) bits.push(`其中 ${r.warehouses} 个是多仓入口`)
    if (r.skipped) bits.push(`跳过 ${r.skipped} 条（jar 源 / 外部播放器 / 重复）`)
    if (r.notes?.length) bits.push(`${r.notes.length} 个子仓没读开，已忽略`)
    fillTVBox(r.sites, bits.join('，'))
  } catch (e: any) {
    tvbox.value = null
    say(e instanceof ApiError ? e.message : '读取配置失败', 'err')
  } finally {
    tvboxBusy.value = false
  }
}

/** 把清单铺到界面上，默认全选 */
function fillTVBox(sites: TVBoxSite[], note: string) {
  tvbox.value = sites
  const pick: Record<string, boolean> = {}
  for (const s of sites) pick[s.base] = true
  tvboxPicked.value = pick
  tvboxNote.value = note
}

const tvboxCount = computed(
  () => (tvbox.value ?? []).filter((s) => tvboxPicked.value[s.base]).length
)

/** 名字撞了就加个后缀：影视源靠「类型+名字」当键，重名会互相覆盖 */
function uniqueName(base: string) {
  const used = new Set(all.value.filter((s) => s.type === 'cms').map((s) => s.name))
  if (!used.has(base)) return base
  for (let i = 2; i < 99; i++) {
    const n = `${base} ${i}`
    if (!used.has(n)) return n
  }
  return base + ' ' + Date.now()
}

async function addTVBox() {
  const picked = (tvbox.value ?? []).filter((s) => tvboxPicked.value[s.base])
  if (!picked.length) {
    say('一条都没勾选', 'warn')
    return
  }
  const have = new Set(all.value.filter((s) => s.type === 'cms').map((s) => s.base))
  const added: MediaSourceConfig[] = []
  for (const s of picked) {
    if (have.has(s.base)) continue
    have.add(s.base)
    added.push({
      name: uniqueName(s.from ? `${s.from.split(' / ').pop()} · ${s.name}` : s.name),
      type: 'cms',
      base: s.base,
      enabled: true
    })
  }
  if (!added.length) {
    say('勾选的站点配置里都已经有了', 'warn')
    return
  }
  await persist([...all.value, ...added], `从配置导入 ${added.length} 条影视源，保存后立刻生效`, true)
  tvbox.value = null
  tvboxPicked.value = {}
  resetForm()
  showAdd.value = false
}

function resetForm() {
  form.value = {
    name: '',
    base: '',
    type: '',
    referer: '',
    level: 'exhigh',
    token: '',
    user: '',
    password: ''
  }
  detectUrl.value = ''
  detected.value = null
}

function say(text: string, kind: 'ok' | 'warn' | 'err' = 'ok') {
  msg.value = text
  msgKind.value = kind
}

async function load() {
  try {
    const r = await listMediaSources()
    all.value = r.sources ?? []
    // 冷却中的源：搜索会跳过它们，列表里得挂黄点说清楚
    const cd: Record<string, MediaSourceCooldown> = {}
    for (const h of r.health ?? []) cd[hkey(h.name, h.type)] = h
    cooldowns.value = cd
  } catch (e: any) {
    say(e instanceof ApiError ? e.message : '读取源失败', 'err')
  }
}

/* ---------- 推荐源：从本机清单批量挑 ---------- */
const showRecommend = ref(false)

async function addRecommended(items: RecommendSourceItem[]) {
  if (!items.length) return
  const defaultType = props.mode === 'music' ? 'music' : 'cms'
  const target = (it: RecommendSourceItem) => it.type ?? defaultType
  const have = new Set(all.value.map((s) => `${s.type}|${s.base}`))
  const added: MediaSourceConfig[] = []
  for (const it of items) {
    const type = target(it)
    if (have.has(`${type}|${it.base}`)) continue
    have.add(`${type}|${it.base}`)
    added.push({ name: uniqueName(it.name), type, base: it.base, enabled: true })
  }
  showRecommend.value = false
  if (!added.length) {
    say('勾选的源都已经加过了', 'warn')
    return
  }
  const label = defaultType === 'music' ? '音乐源' : '影视源'
  await persist([...all.value, ...added], `从推荐清单加入 ${added.length} 条${label}，保存后立刻生效`, true)
}

/**
 * 保存并同步状态列。
 *
 * 体检结果「按源」缓存，不因为改配置就清空——新增/删除/停用一条，
 * 别的源已经测出来的绿点红点应该原样留着。之前是全清，删一条就全变成
 * 「未检测」，等于把用户刚等完的十几秒白费了。
 *
 * probeNew=true 时只测这次新加的那几条（第一次加入才自动测一次），
 * 其余情况一律等你点「检测可用性」。
 */
async function persist(next: MediaSourceConfig[], note: string, probeNew = false) {
  busy.value = true
  const before = new Set(all.value.map((s) => hkey(s.name, s.type)))
  try {
    await saveMediaSources(next)
    all.value = next
    say(note, 'ok')
    emit('changed')

    // 只保留还存在的源的状态
    const alive = new Set(next.map((s) => hkey(s.name, s.type)))
    const kept: Record<string, MediaSourceHealth> = {}
    for (const [k, v] of Object.entries(health.value)) {
      if (alive.has(k)) kept[k] = v
    }
    health.value = kept
    for (const k of Object.keys(healthCache)) delete healthCache[k]
    Object.assign(healthCache, kept)

    const fresh = next.filter((s) => s.enabled && !before.has(hkey(s.name, s.type)))
    if (probeNew && fresh.length) {
      // 一次请求测完新加的那几条，别一条一个来回
      const names = fresh.map((s) => s.name).join(',')
      try {
        const res = await mediaSourcesHealth(names)
        for (const h of res.sources ?? []) {
          const k = hkey(h.name, h.type)
          health.value[k] = h
          healthCache[k] = h
        }
      } catch {
        /* 自动测失败不打扰：你还能手动点 */
      }
    }
    probed.value = Object.keys(health.value).length > 0
  } catch (e: any) {
    say(e instanceof ApiError ? e.message : '保存失败', 'err')
  } finally {
    busy.value = false
  }
}

async function add() {
  const name = form.value.name.trim()
  const base = form.value.base.trim()
  const type = (form.value.type || srcType.value) as MediaSourceConfig['type']
  if (!name || !base) {
    say('名称和地址都要填（可以先粘地址点「识别」自动填）', 'warn')
    return
  }
  const item: MediaSourceConfig = { name, type, base, enabled: true }
  if (type === 'cms') {
    item.referer = form.value.referer.trim()
  } else if (type === 'music') {
    item.level = form.value.level
  } else if (type === 'subsonic') {
    item.user = form.value.user.trim()
    item.password = form.value.password
  } else if (type === 'jellyfin' || type === 'emby') {
    item.token = form.value.token.trim()
  }
  await persist([...all.value, item], `已加一条：${name}（${typeLabel[type] || type}，保存后立刻生效，不用重启）`, true)
  resetForm()
  showAdd.value = false
}

async function toggle(row: MediaSourceConfig) {
  const next = all.value.map((s) =>
    s.name === row.name && s.type === row.type ? { ...s, enabled: !s.enabled } : s
  )
  await persist(next, `${row.name} 已${row.enabled ? '停用' : '启用'}`)
}

async function remove(row: MediaSourceConfig) {
  const ok = await confirm({
    title: `删掉「${row.name}」？`,
    message: '这条地址会从配置里移除，其它源不受影响。',
    okText: '删除',
    danger: true
  })
  if (!ok) return
  const next = all.value.filter((s) => !(s.name === row.name && s.type === row.type))
  await persist(next, `已删除 ${row.name}`)
}

// 粘贴 JSON：支持 {"sources":[...]}、数组、单条对象
async function importJson() {
  const text = json.value.trim()
  if (!text) return
  let raw: any
  try {
    raw = JSON.parse(text)
  } catch {
    say('JSON 解析失败，检查一下有没有多余的逗号', 'err')
    return
  }
  let list: any[] = []
  // TVBox / 影视仓 的配置：{"sites":[...]} 或 多仓 {"urls":[...]}。
  // 这不是「一批源」，得先展开（多仓还要往下读一层），交给后端解析。
  if (raw && typeof raw === 'object' && !Array.isArray(raw) && (raw.sites || raw.urls)) {
    if (props.mode !== 'tv') {
      say('这是影视配置，要到「影视源」tab 导入', 'warn')
      return
    }
    await readTVBox({ text })
    // 清单在「加一条地址」那块里展示，把面板切过去
    showImport.value = false
    showAdd.value = true
    return
  }
  if (Array.isArray(raw)) list = raw
  else if (Array.isArray(raw?.sources)) list = raw.sources
  else if (raw && typeof raw === 'object') list = [raw]
  if (!list.length) {
    say('没解析出任何一条', 'warn')
    return
  }
  const added: MediaSourceConfig[] = []
  for (const r of list) {
    const base = String(r.base ?? r.url ?? r.api ?? '').trim()
    if (!base) continue
    const name = String(r.name ?? r.title ?? base).trim()
    added.push(
      props.mode === 'tv'
        ? { name, type: 'cms', base, referer: String(r.referer ?? '').trim(), enabled: r.enabled !== false }
        : { name, type: 'music', base, level: String(r.level ?? 'exhigh'), enabled: r.enabled !== false }
    )
  }
  // 同类型同名视为覆盖：导入清单要能「再导一次」而不重复
  const kept = all.value.filter(
    (s) => !(s.type === srcType.value && added.some((a) => a.name === s.name))
  )
  await persist([...kept, ...added], `导入 ${added.length} 条`, true)
  json.value = ''
  showImport.value = false
}

onMounted(load)
</script>

<template>
  <div class="panel">
    <!-- 订阅在最上面：它是「源会自己变多」的唯一途径，先让用户看见 -->
    <SubscriptionsPanel v-if="mode === 'tv'" @changed="load" />

    <div class="bar">
      <span class="chip ok">已启用 {{ rows.filter((r) => r.enabled).length }}</span>
      <span class="chip">共 {{ rows.length }} 条</span>
      <span v-if="rows.length && (probed || probing)" class="chip" :class="{ warn: probed && okCount < rows.length }">
        {{ probing ? '检测中…' : `可用 ${okCount}` }}
      </span>
      <div class="spacer" />
      <AppButton size="sm" :disabled="busy" @click="showRecommend = true">
        推荐源
      </AppButton>
      <AppButton size="sm" :disabled="busy || probing || !rows.length" @click="probe">
        {{ probing ? '检测中…' : probed ? '重新检测' : '检测可用性' }}
      </AppButton>
      <AppButton size="sm" :disabled="busy" @click="showImport = !showImport">粘贴 JSON</AppButton>
      <AppButton size="sm" variant="primary" :disabled="busy" @click="showAdd = !showAdd">
        加一条地址
      </AppButton>
    </div>

    <p v-if="msg" class="msg" :class="msgKind">{{ msg }}</p>

    <div v-if="showImport" class="form">
      <textarea
        v-model="json"
        rows="6"
        :placeholder="
          mode === 'tv'
            ? '[{ &quot;name&quot;: &quot;任意名字&quot;, &quot;type&quot;: &quot;cms&quot;, &quot;base&quot;: &quot;https://api.example.com&quot; }]'
            : '[{ &quot;name&quot;: &quot;我的接口&quot;, &quot;type&quot;: &quot;music&quot;, &quot;base&quot;: &quot;http://127.0.0.1:3000&quot;, &quot;level&quot;: &quot;exhigh&quot; }]'
        "
      />
      <div class="row">
        <AppButton size="sm" variant="primary" :disabled="busy" @click="importJson">导入</AppButton>
      </div>
    </div>

    <div v-if="showAdd" class="form">
      <!-- 主路径：只粘一个地址，剩下的靠识别 -->
      <div class="row">
        <input
          v-model="detectUrl"
          class="in wide"
          type="text"
          placeholder="粘一个地址，例如 https://api.example.com 或 https://账号:密码@音乐.example.com:4533"
          @keydown.enter="detect"
        />
        <AppButton size="sm" :disabled="detecting" @click="detect">
          {{ detecting ? '识别中…' : '识别' }}
        </AppButton>
      </div>

      <p v-if="detected || form.type" class="dline">
        <span v-if="form.type" class="chip ok">{{ typeLabel[form.type] || form.type }}</span>
        <span v-if="crossTab" class="chip warn">保存后出现在「{{ props.mode === 'tv' ? '音乐源' : '影视源' }}」tab</span>
        <span v-if="detected && !(tvbox && tvbox.length)" class="hint">{{ detected.detail }}</span>
      </p>

      <!-- 配置清单：一条条勾，默认全选 -->
      <div v-if="tvbox && tvbox.length" class="tvbox">
        <p class="tvnote">{{ tvboxNote }}</p>
        <ul class="tvlist">
          <li v-for="s in tvbox" :key="s.base">
            <label>
              <input v-model="tvboxPicked[s.base]" type="checkbox" />
              <span class="tvname">{{ s.name }}</span>
              <span v-if="s.from" class="tvfrom">{{ s.from }}</span>
              <span class="tvbase">{{ s.base }}</span>
            </label>
          </li>
        </ul>
        <div class="row">
          <AppButton size="sm" variant="primary" :disabled="busy || tvboxBusy || !tvboxCount" @click="addTVBox">
            {{ tvboxBusy ? '读取中…' : `加入选中的 ${tvboxCount} 条` }}
          </AppButton>
          <AppButton size="sm" :disabled="busy || tvboxBusy" @click="tvbox = null">取消</AppButton>
          <span class="hint">加入后点「检测可用性」确认能不能搜到。</span>
        </div>
      </div>

      <!-- 识别完再确认名字：留空就用域名，用户改一下更好认 -->
      <div v-if="!tvbox || !tvbox.length" class="row">
        <input v-model="form.name" class="in" type="text" placeholder="名称，例如「我的 Navidrome」" />
        <input v-model="form.base" class="in wide" type="text" placeholder="接口地址（识别后自动填）" />
      </div>

      <div v-if="!tvbox || !tvbox.length" class="row">
        <input
          v-if="form.type === 'cms'"
          v-model="form.referer"
          class="in wide"
          type="text"
          placeholder="Referer（可留空，采集站有时靠它挡盗链）"
        />
        <select v-else-if="form.type === 'music'" v-model="form.level" class="in">
          <option value="standard">标准音质</option>
          <option value="exhigh">较高音质</option>
          <option value="lossless">无损</option>
        </select>
        <template v-else-if="form.type === 'subsonic'">
          <input v-model="form.user" class="in" type="text" placeholder="用户名" />
          <input v-model="form.password" class="in" type="password" placeholder="密码" />
        </template>
        <input
          v-else-if="form.type === 'jellyfin' || form.type === 'emby'"
          v-model="form.token"
          class="in wide"
          type="text"
          placeholder="API Key（Jellyfin 后台 → 控制台 → API 密钥）"
        />
        <AppButton size="sm" variant="primary" :disabled="busy" @click="add">保存</AppButton>
      </div>
      <p class="hint">
        影视源填苹果 CMS 采集接口；音乐源填 https://music.163.com 或 NeteaseCloudMusicApi 兼容地址；自建库填 Navidrome / Jellyfin。
      </p>
    </div>

    <div v-if="rows.length" class="tblwrap">
    <table class="tbl">
      <!-- 固定列宽：地址列吃掉剩余宽度并截断。
           不用 fixed 的话，长地址会把状态列挤到只剩零头、行高被撑到两百多像素 -->
      <colgroup>
        <col class="c-on" />
        <col class="c-name" />
        <col class="c-st" />
        <col class="c-base" />
        <col class="c-type" />
        <col class="c-act" />
      </colgroup>
      <thead>
        <tr>
          <th>启用</th>
          <th>名称</th>
          <th>状态</th>
          <th>地址</th>
          <th>{{ mode === 'tv' ? '协议' : '音质' }}</th>
          <th />
        </tr>
      </thead>
      <tbody>
        <tr v-for="r in rows" :key="r.type + r.name">
          <td>
            <button class="switch" :class="{ on: r.enabled }" :disabled="busy" @click="toggle(r)" />
          </td>
          <td class="nm" :title="r.name">{{ r.name }}</td>
          <td class="st">
            <span class="dot" :class="dotClass(r)" />
            <span
              class="stx"
              :class="{
                bad: r.enabled && health[hkey(r.name, r.type)] && !health[hkey(r.name, r.type)]!.ok,
                cool: !!coolingOf(r),
                off: !r.enabled
              }"
              :title="coolingOf(r)?.lastError || health[hkey(r.name, r.type)]?.error || ''"
            >
              {{ whyRow(r) }}
            </span>
            <button
              v-if="r.enabled && coolingOf(r)"
              class="mini"
              type="button"
              :disabled="!!probingOne || probing"
              :title="`清掉冷却，立刻测这一条：${r.name}`"
              @click="retryCooldown(r)"
            >
              立即重试
            </button>
            <button
              v-else-if="r.enabled"
              class="mini"
              type="button"
              :disabled="!!probingOne || probing"
              :title="`只测这一条：${r.name}`"
              @click="probeOne(r)"
            >
              {{ probingOne === hkey(r.name, r.type) ? '测…' : '测这条' }}
            </button>
          </td>
          <td class="base" :title="r.base">{{ r.base }}</td>
          <td>
            <span class="chip">{{ mode === 'tv' ? '苹果CMS' : r.level || '标准' }}</span>
          </td>
          <td><button class="link" :disabled="busy" @click="remove(r)">删除</button></td>
        </tr>
      </tbody>
    </table>
    </div>

    <div v-else class="empty">
      <p>还没有{{ mode === 'tv' ? '影视源' : '音乐源' }}。</p>
      <p v-if="mode === 'tv'" class="hint">
        填一条苹果 CMS 采集接口（<code>http://站点/api.php/provide/vod</code>），只填站点根也认。
      </p>
      <p v-if="mode === 'tv'" class="hint">
        手里是 TVBox 配置地址或多仓 JSON？粘进「加一条地址」点「识别」，勾选后一次加完。
      </p>
      <p v-else class="hint">
        直接填 <code>https://music.163.com</code> 就能搜能听；要更高音质或登录态，再填 NeteaseCloudMusicApi 兼容接口的根地址。
      </p>
    </div>

    <RecommendSourcesModal
      v-if="showRecommend"
      :existing="all"
      :mode="props.mode"
      @close="showRecommend = false"
      @pick="addRecommended"
      @saved="load"
    />
  </div>
</template>

<style scoped>
.panel {
  margin-top: var(--sp-4);
}

.bar {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  flex-wrap: wrap;
  margin-bottom: var(--sp-3);
}

.spacer {
  flex: 1;
}

.chip {
  font-size: var(--fz-caption);
  padding: 3px 9px;
  border-radius: 999px;
  background: var(--surface-2);
  color: var(--ink-2);
  white-space: nowrap;
}

.chip.ok {
  background: var(--accent-soft);
  color: var(--accent);
}

.chip.warn {
  background: var(--warn-soft, #fdf1e3);
  color: var(--warn);
}

/* ---------- 状态列：绿点可用 / 红点不可用 / 灰点停用 ---------- */
.st {
  display: flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
}

/* 状态文字吃掉中间剩余宽度，超长截断（完整原因在 title 里） */
.stx {
  flex: 1 1 auto;
  min-width: 0;
}

.dot {
  width: 7px;
  height: 7px;
  border-radius: 50%;
  flex: none;
  background: var(--ink-3, #9a968e);
}

.dot.on {
  background: var(--accent);
}

.dot.bad {
  background: var(--danger, #b3261e);
}

.dot.off {
  background: var(--line);
}

.dot.idle {
  background: var(--ink-3, #9a968e);
  opacity: 0.45;
}

.dot.wait {
  background: var(--warn);
  animation: breathe 1.1s ease-in-out infinite;
}

/* 冷却中：黄点常亮不闪，跟「正在测」区分开 */
.dot.cool {
  background: var(--warn);
}

.stx.cool {
  color: var(--warn);
}

@keyframes breathe {
  50% {
    opacity: 0.25;
  }
}

.stx {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--ink-2);
  font-size: var(--fz-caption, 12px);
}

.stx.bad {
  color: var(--danger, #b3261e);
}

.stx.off {
  color: var(--ink-3, #9a968e);
}

/* 行内「测这条」：只在悬停时才明显，不抢状态列的主次 */
.mini {
  margin-left: auto;
  flex: none;
  border: 1px solid var(--line);
  border-radius: 999px;
  background: var(--surface);
  color: var(--ink-3);
  font-family: inherit;
  font-size: 11px;
  padding: 1px 8px;
  cursor: pointer;
  /* 平时就露出来一点：藏成 0 的话没人知道能单测 */
  opacity: 0.55;
}
tr:hover .mini {
  opacity: 1;
}
.mini:hover {
  border-color: var(--accent);
  color: var(--accent);
}
.mini:disabled {
  cursor: default;
  opacity: 0.6;
}

.dline {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  flex-wrap: wrap;
  margin: var(--sp-2) 0 0;
}

.msg {
  font-size: var(--fz-body-s);
  margin: 0 0 var(--sp-3);
  color: var(--ink-2);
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

.form {
  border: 1px solid var(--line);
  border-radius: var(--r-8);
  background: var(--surface);
  padding: var(--sp-4);
  margin-bottom: var(--sp-4);
}

.form textarea {
  width: 100%;
  box-sizing: border-box;
  font-family: ui-monospace, SFMono-Regular, Menlo, monospace;
  font-size: 12px;
  padding: var(--sp-3);
  border: 1px solid var(--line);
  border-radius: var(--r-6);
  background: var(--surface-2);
  color: var(--ink);
  resize: vertical;
}

.row {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  flex-wrap: wrap;
  margin-top: var(--sp-3);
}

.in {
  height: 34px;
  padding: 0 var(--sp-3);
  border: 1px solid var(--line);
  border-radius: var(--r-6);
  background: var(--surface);
  color: var(--ink);
  font-size: var(--fz-body-s);
}

.in.wide {
  flex: 1 1 320px;
}

.tbl {
  width: 100%;
  /* 固定布局 + colgroup：地址列吃掉剩余宽度并截断，
     否则长地址会把状态列挤没了、行高撑到两百多像素 */
  table-layout: fixed;
  border-collapse: collapse;
  background: var(--surface);
  border: 1px solid var(--line);
  border-radius: var(--r-8);
  overflow: hidden;
  font-size: var(--fz-body-s);
}

/* 窄屏放不下一整行时横向滚动，别把列挤成一列一个字 */
.tblwrap {
  overflow-x: auto;
  border-radius: var(--r-8);
}

/* 列宽走 CSS 而不是行内 style，窄屏才盖得住 */
.tbl .c-on {
  width: 52px;
}
.tbl .c-name {
  width: 190px;
}
.tbl .c-st {
  width: 230px;
}
.tbl .c-type {
  width: 104px;
}
.tbl .c-act {
  width: 62px;
}

/* 手机上地址列几乎没地方：直接藏掉（完整的在 title 里），
   省得一列只剩「h…」这种残字 */
@media (max-width: 760px) {
  .tbl {
    min-width: 0;
  }
  .tbl .c-base,
  .tbl th:nth-child(4),
  .tbl td:nth-child(4) {
    display: none;
  }
  .tbl .c-name {
    width: 150px;
  }
  .tbl .c-st {
    width: auto;
  }
  .tbl .c-type {
    width: 84px;
  }
}

.tbl th {
  text-align: left;
  font-weight: 500;
  color: var(--ink-3);
  font-size: var(--fz-caption);
  padding: 10px 12px;
  background: var(--surface-2);
  border-bottom: 1px solid var(--line);
}

.tbl td {
  padding: 10px 12px;
  border-bottom: 1px solid var(--line-2);
  color: var(--ink-2);
}

.nm {
  color: var(--ink);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.base {
  font-family: ui-monospace, SFMono-Regular, Menlo, monospace;
  font-size: 12px;
  color: var(--ink-2);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.switch {
  width: 34px;
  height: 20px;
  border-radius: 999px;
  border: 1px solid var(--line);
  background: var(--surface-2);
  position: relative;
  cursor: pointer;
}

.switch.on {
  background: var(--accent);
  border-color: var(--accent);
}

.switch::after {
  content: '';
  position: absolute;
  top: 2px;
  left: 2px;
  width: 14px;
  height: 14px;
  border-radius: 50%;
  background: #fff;
  transition: left 0.15s;
}

.switch.on::after {
  left: 17px;
}

.link {
  border: 0;
  background: transparent;
  color: var(--ink-3);
  font-size: var(--fz-caption);
  cursor: pointer;
  padding: 0;
}

.link:hover {
  color: var(--warn);
}

.empty {
  border: 1px dashed var(--line);
  border-radius: var(--r-8);
  padding: var(--sp-8);
  text-align: center;
  color: var(--ink-2);
}

.empty p {
  margin: 0 0 var(--sp-2);
  font-size: var(--fz-body-s);
}

.hint {
  color: var(--ink-3);
  font-size: var(--fz-caption);
}

/* ---------- TVBox 配置清单 ---------- */
.tvbox {
  margin-top: var(--sp-3);
  border: 1px solid var(--line);
  border-radius: var(--r-6);
  background: var(--surface-2);
  padding: var(--sp-3);
}

.tvnote {
  margin: 0 0 var(--sp-2);
  font-size: var(--fz-caption);
  color: var(--ink-2);
}

.tvlist {
  list-style: none;
  margin: 0;
  padding: 0;
  max-height: 260px;
  overflow: auto;
}

.tvlist li + li {
  border-top: 1px solid var(--line-2);
}

.tvlist label {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 6px 2px;
  cursor: pointer;
  font-size: var(--fz-body-s);
}

.tvname {
  color: var(--ink);
  flex: none;
  max-width: 34%;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.tvfrom {
  flex: none;
  font-size: 11px;
  color: var(--ink-3);
  border: 1px solid var(--line);
  border-radius: 999px;
  padding: 0 6px;
}

.tvbase {
  margin-left: auto;
  font-family: ui-monospace, SFMono-Regular, Menlo, monospace;
  font-size: 11px;
  color: var(--ink-3);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
</style>
