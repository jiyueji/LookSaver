<script setup lang="ts">
// 频道源：只管「登记哪些 Telegram 公开频道、什么时候去抓」。
//
// 抓到的网盘分享会直接进搜索索引，不需要在这里再维护一份清单；
// 所以这一页不提供手工导入和分享列表，避免和搜索页重复造两套入口。
import { computed, onMounted, ref } from 'vue'
import AppButton from '../components/AppButton.vue'
import AppDialog from '../components/AppDialog.vue'
import { confirm } from '../lib/confirm'
import {
  addTGChannel,
  deleteTGChannel,
  diagnoseTG,
  listTGChannels,
  syncAllTGChannels,
  syncTGChannel,
  updateTGChannel,
  type TGChannel
} from '../api/client'

type Kind = 'book' | 'video' | 'music' | 'mixed'

/** 频道分类：抓来的分享按它落到书架 / 影库 / 音仓，不会再「什么都当书」 */
const kindOptions: { key: Kind; label: string; hint: string }[] = [
  { key: 'book', label: '书籍', hint: '电子书、小说、漫画资源' },
  { key: 'video', label: '影视', hint: '电影、剧集、综艺' },
  { key: 'music', label: '音乐', hint: '歌曲、专辑、无损音乐' },
  { key: 'mixed', label: '综合', hint: '书影音混着发：按每条帖子的标题自己判断' }
]

const items = ref<TGChannel[]>([])
const channel = ref('')
const note = ref('')
const kind = ref<Kind>('book')
const loading = ref(true)
// 0 = 空闲；'all' = 全部同步中；数字 = 正在同步的那个频道 id
const busy = ref<number | 'all'>(0)
const notice = ref('')
const error = ref('')
/** 后端是否已配代理（含自动读取系统代理） */
const proxyOk = ref(true)
/** 抓的是不是真 t.me：指向镜像或本地假站时，代理不是必需项 */
const base = ref('')

/** 网络自检结果：只说结论，不铺一排技术细节 */
const diagnosing = ref(false)
const diag = ref('')

const needsProxy = computed(() => !proxyOk.value && base.value.includes('t.me'))

async function selfCheck() {
  if (diagnosing.value) return
  diagnosing.value = true
  diag.value = ''
  try {
    const r = await diagnoseTG()
    if (r.ok) {
      diag.value = `通（${r.viaProxy ? '经代理 ' + r.proxy : '直连'}，${r.latencyMs ?? 0}ms）`
    } else {
      diag.value = `不通：${r.hint || r.error || '未知原因'}`
    }
  } catch (e: any) {
    diag.value = e?.message || '自检失败'
  } finally {
    diagnosing.value = false
  }
}

/** 编辑弹窗：只改频道名 / 备注 / 分类，不动游标以外的抓取状态 */
const editing = ref<TGChannel | null>(null)
const editName = ref('')
const editNote = ref('')
const editKind = ref<Kind>('book')
const editBusy = ref(false)

function kindLabel(k?: string) {
  if (k === 'video') return '影视'
  if (k === 'music') return '音乐'
  if (k === 'mixed') return '综合'
  return '书籍'
}

function openEdit(c: TGChannel) {
  editing.value = c
  editName.value = c.channel
  editNote.value = c.note || ''
  editKind.value = (c.kind || 'book') as Kind
}

async function saveEdit() {
  const c = editing.value
  if (!c || editBusy.value) return
  editBusy.value = true
  error.value = ''
  notice.value = ''
  try {
    const r = await updateTGChannel(c.id, {
      channel: editName.value.trim(),
      note: editNote.value.trim(),
      kind: editKind.value
    })
    notice.value =
      `已保存 @${r.channel}（${kindLabel(r.kind)}）` +
      (r.retyped ? `，${r.retyped} 条已抓的分享改成同一分类` : '')
    editing.value = null
    await load()
  } catch (e: any) {
    error.value = e?.message || '保存失败'
  } finally {
    editBusy.value = false
  }
}

async function load() {
  loading.value = true
  try {
    const r = await listTGChannels()
    items.value = r.items || []
    proxyOk.value = !!r.proxyConfigured
    base.value = r.base || ''
  } catch (e: any) {
    error.value = e?.message || '读取频道列表失败'
  } finally {
    loading.value = false
  }
}

async function add() {
  if (!channel.value.trim()) {
    error.value = '先填频道名'
    return
  }
  error.value = ''
  notice.value = ''
  try {
    const c = await addTGChannel({
      channel: channel.value.trim(),
      note: note.value.trim(),
      kind: kind.value
    })
    channel.value = ''
    note.value = ''
    notice.value = `已登记 @${c.channel}（${kindLabel(c.kind)}）`
    await load()
  } catch (e: any) {
    error.value = e?.message || '登记失败'
  }
}

function report(r: { channel: string; pages: number; posts: number; found: number; imported: number }) {
  return `@${r.channel}：${r.pages} 页 / ${r.posts} 帖，发现 ${r.found} 条，入库 ${r.imported} 条`
}

async function syncOne(c: TGChannel, full = false) {
  busy.value = c.id
  error.value = ''
  notice.value = ''
  try {
    // 全量重抓固定翻 5 页：游标被老逻辑带偏过，要从最新往前多翻几页才捞得到
    const r = await syncTGChannel(c.id, full ? 5 : 2, full)
    notice.value = (full ? '全量重抓：' : '') + report(r)
    await load()
  } catch (e: any) {
    error.value = `@${c.channel} 同步失败：${e?.message || '未知错误'}`
    await load()
  } finally {
    busy.value = 0
  }
}

async function syncAll() {
  busy.value = 'all'
  error.value = ''
  notice.value = ''
  try {
    const r = await syncAllTGChannels()
    const bad = (r.items || []).filter((x) => x.errors?.length)
    notice.value = `全部同步完成，共入库 ${r.imported} 条${bad.length ? `，${bad.length} 个频道有问题` : ''}`
    if (bad.length) error.value = bad.map((x) => `@${x.channel}：${x.errors?.[0]}`).join('；')
    await load()
  } catch (e: any) {
    error.value = e?.message || '同步失败'
  } finally {
    busy.value = 0
  }
}

async function removeChannel(c: TGChannel) {
  const ok = await confirm({
    title: `不再抓 @${c.channel}？`,
    message: '已入库的分享不会被删除。',
    okText: '移除',
    danger: true
  })
  if (!ok) return
  try {
    await deleteTGChannel(c.id)
    notice.value = `已移除 @${c.channel}`
    await load()
  } catch (e: any) {
    error.value = e?.message || '移除失败'
  }
}

function fmtTime(ts?: number) {
  if (!ts) return ''
  const d = new Date(ts * 1000)
  const p = (n: number) => String(n).padStart(2, '0')
  return `${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`
}

/**
 * 行内只放一句短状态，完整原因放 title。
 * 频道失败时后端会把「t.me 上找不到这个频道（页面只有标准的「用 Telegram
 * 联系」提示）：名字多半写错了…」整段写进 lastStatus，直接铺在列表里
 * 会把一行撑成三行，还抢了「同步/全量重抓/删除」的位置。
 */
function statusText(s?: string) {
  if (!s || s === 'ok') return ''
  if (s.startsWith('ok: 部分页失败')) return '部分页失败'
  if (s.startsWith('error')) {
    if (s.includes('找不到')) return '找不到频道'
    if (s.includes('连不上')) return '连不上 t.me'
    if (s.includes('代理')) return '代理不可用'
    if (s.includes('写入')) return '写库失败'
    return '同步失败'
  }
  return ''
}

onMounted(load)
</script>

<template>
  <section class="head">
    <div>
      <h1>频道源</h1>
      <p class="muted">
        登记 Telegram 公开频道，抓到的网盘分享会直接进搜索索引，不用再手工维护清单。
      </p>
    </div>
    <AppButton size="sm" :disabled="loading" title="只重新读取频道列表，不会去抓内容" @click="load">
      重新读取
    </AppButton>
  </section>

  <p v-if="notice" class="notice">{{ notice }}</p>
  <p v-if="error" class="error">{{ error }}</p>

  <section class="card">
    <div class="card-head">
      <div>
        <h2 class="col-h">Telegram 频道 <span class="sub">自动进料</span></h2>
        <p class="hint tight">
          抓公开频道的网页预览（<code>t.me/s/频道名</code>）；私密群和邀请链接抓不到。
        </p>
      </div>
      <div class="head-acts">
        <AppButton size="sm" :disabled="diagnosing" @click="selfCheck">
          {{ diagnosing ? '自检中…' : '网络自检' }}
        </AppButton>
        <AppButton size="sm" :disabled="busy !== 0 || !items.length" @click="syncAll">
          {{ busy === 'all' ? '同步中…' : '全部同步' }}
        </AppButton>
      </div>
    </div>

    <p v-if="diag" class="warn-line" :class="{ ok: diag.startsWith('通') }">网络自检：{{ diag }}</p>
    <p v-else-if="needsProxy" class="warn-line">
      当前没有可用代理，直连 t.me 会超时。开代理后点「网络自检」确认，不用重启。
    </p>

    <div class="add">
      <input
        v-model="channel"
        placeholder="频道名：bookworm 或 https://t.me/s/bookworm"
        @keyup.enter="add"
      />
      <input v-model="note" placeholder="备注（可选）" @keyup.enter="add" />
      <label class="kind-pick">
        <span>分类</span>
        <select v-model="kind">
          <option v-for="k in kindOptions" :key="k.key" :value="k.key">{{ k.label }}</option>
        </select>
      </label>
      <AppButton variant="primary" size="sm" :disabled="busy !== 0" @click="add">登记</AppButton>
    </div>
    <p class="hint tight kind-hint">
      分类决定抓到的分享落在哪儿：书籍进书架、影视进影库、音乐进音仓。频道什么都发的选<strong>综合</strong>，
      会按每条标题自己判断，判不出来的归书籍。选错了可以随时点「编辑」改。
    </p>

    <p v-if="loading" class="empty">读取中…</p>
    <p v-else-if="!items.length" class="empty">还没登记频道。</p>
    <ul v-else class="rows">
      <li v-for="c in items" :key="c.id">
        <div class="r-main">
          <p class="r-title">
            @{{ c.channel }}
            <span class="r-kind" :class="c.kind">{{ kindLabel(c.kind) }}</span>
            <span v-if="c.note" class="r-note">{{ c.note }}</span>
          </p>
          <p class="r-sub">
            <span>{{ c.lastSyncAt ? '上次 ' + fmtTime(c.lastSyncAt) : '还没同步过' }}</span>
            <span v-if="c.lastFound">· 发现 {{ c.lastFound }} 条</span>
            <!-- 同步成功但一条没抽到，多半是这个频道本身没有网盘链接 -->
            <span
              v-else-if="c.lastStatus === 'ok'"
              class="st"
              title="同步成功了，但帖子里没有能识别的网盘链接"
            >
              没抽到链接</span
            >
            <!-- 行内只给一句短状态，完整原因悬停看 -->
            <span
              v-if="statusText(c.lastStatus)"
              class="st"
              :class="{ bad: c.lastStatus.startsWith('error') }"
              :title="c.lastStatus"
            >
              {{ statusText(c.lastStatus) }}</span
            >
          </p>
        </div>
        <div class="r-acts">
          <button class="link" type="button" :disabled="busy !== 0" title="改频道名、备注或分类" @click="openEdit(c)">
            编辑
          </button>
          <button class="link" type="button" :disabled="busy !== 0" @click="syncOne(c)">
            {{ busy === c.id ? '同步中…' : '同步' }}
          </button>
          <button
            class="link"
            type="button"
            :disabled="busy !== 0"
            title="忽略上次位置，从最新往回抓 5 页"
            @click="syncOne(c, true)"
          >
            {{ busy === c.id ? '同步中…' : '全量重抓' }}
          </button>
          <button class="link danger" type="button" @click="removeChannel(c)">删除</button>
        </div>
      </li>
    </ul>
  </section>

  <AppDialog
    v-if="editing"
    :title="`编辑 @${editing.channel}`"
    subtitle="改频道名会清空抓取位置，下一次同步从最新往前重新抓。"
    :width="440"
    :mask-close="false"
    @close="editing = null"
  >
    <div class="edit-form">
      <label class="ef">
        <span>频道名或链接</span>
        <input v-model="editName" placeholder="bookworm 或 https://t.me/s/bookworm" />
      </label>
      <label class="ef">
        <span>备注</span>
        <input v-model="editNote" placeholder="这个频道主要发什么" />
      </label>
      <div class="ef">
        <span>分类</span>
        <div class="kbtns">
          <button
            v-for="k in kindOptions"
            :key="k.key"
            type="button"
            class="kbtn"
            :class="{ active: editKind === k.key }"
            :title="k.hint"
            @click="editKind = k.key"
          >
            {{ k.label }}
          </button>
        </div>
      </div>
      <p class="ef-tip">
        改分类会把<strong>这个频道已经抓下来的分享</strong>一起改类型，不用重新抓一遍。
      </p>
    </div>
    <template #footer>
      <AppButton size="sm" @click="editing = null">取消</AppButton>
      <AppButton variant="primary" size="sm" :disabled="editBusy" @click="saveEdit">
        {{ editBusy ? '保存中…' : '保存' }}
      </AppButton>
    </template>
  </AppDialog>
</template>

<style scoped>
.head {
  display: flex;
  align-items: flex-end;
  justify-content: space-between;
  gap: var(--sp-4);
  margin-bottom: var(--sp-5);
}

h1 {
  font-family: var(--font-serif);
  font-size: var(--fz-h1);
  margin: 0 0 var(--sp-2);
}

.muted {
  color: var(--ink-3);
  font-size: var(--fz-body-s);
  margin: 0;
  max-width: 66ch;
  line-height: 1.7;
}

.notice {
  margin: 0 0 var(--sp-3);
  font-size: var(--fz-body-s);
  color: var(--accent);
}

.error {
  margin: 0 0 var(--sp-3);
  font-size: var(--fz-body-s);
  color: var(--warn);
  line-height: 1.7;
}

.card {
  border: 1px solid var(--line);
  border-radius: var(--r-8);
  background: var(--surface);
  padding: var(--sp-4);
}

.card-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: var(--sp-4);
  margin-bottom: var(--sp-3);
}

.head-acts {
  display: flex;
  gap: var(--sp-2);
  flex-shrink: 0;
}

.col-h {
  margin: 0 0 var(--sp-3);
  font-size: var(--fz-h3);
  font-family: var(--font-serif);
}

.sub {
  margin-left: var(--sp-2);
  font-family: inherit;
  font-size: var(--fz-caption);
  color: var(--ink-3);
  border: 1px solid var(--line);
  border-radius: 4px;
  padding: 1px 6px;
  vertical-align: middle;
}

.hint {
  margin: 0 0 var(--sp-3);
  font-size: var(--fz-caption);
  color: var(--ink-3);
  line-height: 1.7;
}

.hint.tight {
  margin-bottom: 0;
}

.hint code {
  background: var(--surface-2);
  padding: 1px 4px;
  border-radius: 3px;
}

.warn-line {
  margin: 0 0 var(--sp-3);
  padding: 8px 10px;
  font-size: var(--fz-caption);
  line-height: 1.7;
  color: var(--warn);
  background: var(--surface-2);
  border-left: 2px solid var(--warn);
  border-radius: 0 var(--r-6) var(--r-6) 0;
}

.warn-line.ok {
  color: var(--ok);
  border-left-color: var(--ok);
}

.warn-line code {
  background: var(--surface);
  padding: 1px 4px;
  border-radius: 3px;
}

.add {
  display: grid;
  grid-template-columns: 1.6fr 0.8fr auto auto;
  gap: var(--sp-2);
  margin-bottom: var(--sp-2);
  align-items: center;
}

.add input,
.kind-pick select {
  padding: 8px 10px;
  font-family: inherit;
  font-size: var(--fz-body-s);
  color: var(--ink);
  background: var(--surface-2);
  border: 1px solid var(--line);
  border-radius: var(--r-6);
}

.add input:focus,
.kind-pick select:focus {
  outline: none;
  border-color: var(--accent);
}

.kind-pick {
  display: flex;
  align-items: center;
  gap: 6px;
  font-size: var(--fz-caption);
  color: var(--ink-3);
  white-space: nowrap;
}

.kind-pick select {
  min-width: 82px;
}

.kind-hint {
  margin: 0 0 var(--sp-3);
}

.empty {
  margin: 0;
  padding: var(--sp-5) 0;
  text-align: center;
  color: var(--ink-3);
  font-size: var(--fz-body-s);
}

.rows {
  margin: 0;
  padding: 0;
  list-style: none;
}

.rows li {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: var(--sp-3);
  padding: var(--sp-3) 0;
  border-bottom: 1px dashed var(--line-2);
}

.rows li:last-child {
  border-bottom: 0;
}

.r-main {
  min-width: 0;
}

.r-title {
  margin: 0 0 3px;
  font-size: var(--fz-body-s);
  color: var(--ink);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.r-note {
  margin-left: var(--sp-2);
  font-size: var(--fz-caption);
  color: var(--ink-3);
}

/* 频道分类标签：四色区分，列表里一眼看出这个是发书、发片、发歌还是混着发 */
.r-kind {
  margin-left: 6px;
  padding: 0 6px;
  border-radius: 4px;
  font-size: 11px;
  vertical-align: 1px;
}

.r-kind.book {
  color: var(--accent);
  background: var(--accent-soft);
}

.r-kind.video {
  color: #3b6ea8;
  background: #eef4fb;
}

.r-kind.music {
  color: #8a5a3b;
  background: #fbf1e9;
}

/* 综合是「不确定」，用中性的灰紫，别和三种确定的分类抢眼 */
.r-kind.mixed {
  color: #5f5b7a;
  background: #f1f0f7;
}

/* ---------- 编辑弹窗 ---------- */

.edit-form .ef {
  display: block;
  margin-bottom: var(--sp-3);
}

.edit-form .ef > span {
  display: block;
  margin-bottom: 5px;
  font-size: var(--fz-caption);
  color: var(--ink-3);
}

.edit-form .ef > input {
  width: 100%;
  box-sizing: border-box;
  padding: 8px 10px;
  font-family: inherit;
  font-size: var(--fz-body-s);
  color: var(--ink);
  background: var(--surface-2);
  border: 1px solid var(--line);
  border-radius: var(--r-6);
}

.edit-form .ef > input:focus {
  outline: none;
  border-color: var(--accent);
}

.kbtns {
  display: flex;
  gap: 6px;
}

.kbtn {
  flex: 1;
  padding: 7px 10px;
  font-family: inherit;
  font-size: var(--fz-body-s);
  color: var(--ink-2);
  background: var(--surface-2);
  border: 1px solid var(--line);
  border-radius: var(--r-6);
  cursor: pointer;
}

.kbtn.active {
  color: var(--accent);
  border-color: var(--accent);
  background: var(--accent-soft);
}

.ef-tip {
  margin: 0;
  font-size: var(--fz-caption);
  color: var(--ink-3);
  line-height: 1.7;
}

.r-sub {
  margin: 0;
  display: flex;
  gap: var(--sp-2);
  align-items: center;
  font-size: var(--fz-caption);
  color: var(--ink-3);
  flex-wrap: wrap;
}

.st {
  padding: 0 6px;
  border-radius: 4px;
  background: var(--surface-2);
  max-width: 46ch;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.st.bad {
  color: var(--warn);
}

.r-acts {
  display: flex;
  gap: var(--sp-2);
  flex: 0 0 auto;
}

.link {
  border: 0;
  background: none;
  color: var(--accent);
  font-family: inherit;
  font-size: var(--fz-caption);
  cursor: pointer;
  padding: 0;
}

.link:disabled {
  opacity: 0.5;
  cursor: default;
}

.link.danger {
  color: var(--warn);
}

@media (max-width: 720px) {
  .add {
    grid-template-columns: 1fr;
  }
}
</style>