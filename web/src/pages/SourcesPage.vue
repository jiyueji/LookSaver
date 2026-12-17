<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useRoute } from 'vue-router'
import AppButton from '../components/AppButton.vue'
import MediaSourcesPanel from '../components/MediaSourcesPanel.vue'
import PanSouPanel from '../components/PanSouPanel.vue'
import {
  sourceCheck,
  sourceDebug,
  sourceDelete,
  sourceImport,
  sourceList,
  sourceProbe,
  sourceStats,
  sourceToggle,
  listMediaSources,
  ApiError,
  type DebugTrace,
  type SourceRow,
  type SourceStats
} from '../api/client'
import { confirm } from '../lib/confirm'

const rows = ref<SourceRow[]>([])
// 三期：来源分四类。书源是规则，影视源 / 音乐源 是接口地址（见 MediaSourcesPanel），
// 盘搜是一个网盘搜索接口（见 PanSouPanel）
const tab = ref<'book' | 'tv' | 'music' | 'pansou'>('book')
// 支持 ?tab=tv / ?tab=music / ?tab=pansou 直达：搜索页「没结果」那句提示会链到这儿
{
  const want = String(useRoute().query.tab || '')
  if (want === 'tv' || want === 'music' || want === 'book' || want === 'pansou') tab.value = want
  // 老书签/口径里的 media 指「影音」，落到影视源上
  else if (want === 'media') tab.value = 'tv'
}
const stats = ref<SourceStats | null>(null)
const total = ref(0)
// 影视源 / 音乐源的条数：tab 上跟书源一样显示数字
const tvCount = ref(0)
const musicCount = ref(0)
const pansouOn = ref(false)
const page = ref(1)
const size = 50

const query = ref('')
const tier = ref<'all' | 'l1' | 'l2_js' | 'needs_js' | 'incomplete'>('all')
const loading = ref(false)
const probing = ref(false)
const checking = ref(false)
const busy = ref(false)

// 规则体检：比“站点通不通”更进一步，验证“能否真的搜出书”
const checkKeyword = ref('诡秘之主')
const checkRemaining = ref(0)
const debugRow = ref<SourceRow | null>(null)
const debugTrace = ref<DebugTrace | null>(null)
const debugLoading = ref(false)

const fileInput = ref<HTMLInputElement | null>(null)
const urlInput = ref('')
const message = ref('')
const messageKind = ref<'ok' | 'warn' | 'err'>('ok')
const remaining = ref(0)

// 等级名字要让人能判断「这个源能不能用」，L1/L2 这种内部编号没人看得懂
const tierLabel: Record<string, string> = {
  l1: '纯规则',
  l2_js: '规则+脚本',
  needs_js: '依赖动态页',
  incomplete: '配置不全',
  unknown: '未知'
}

const tierHint: Record<string, string> = {
  l1: '只用 CSS 选择器/正则就能抓，最稳',
  l2_js: '规则之外还要跑一小段 JS，能抓但有失败风险',
  needs_js: '老式 JS 源，通常要浏览器环境才能工作，多半抓不到',
  incomplete: '缺少搜索或目录规则，搜不到也读不了',
  unknown: '还没探测过'
}

const statusLabel: Record<string, string> = {
  unprobed: '未探测',
  ok: '可达',
  blocked: '被拦',
  notfound: '404',
  limited: '限流',
  http_error: '异常',
  timeout: '超时',
  unreachable: '不通'
}

const l1Count = computed(() => stats.value?.byTier?.l1 ?? 0)
const jsCount = computed(() => (stats.value?.byTier?.l2_js ?? 0) + (stats.value?.byTier?.needs_js ?? 0))
const incompleteCount = computed(() => stats.value?.byTier?.incomplete ?? 0)
const unreachableCount = computed(() => {
  const s = stats.value?.byStatus
  if (!s) return 0
  return (s.unreachable ?? 0) + (s.timeout ?? 0)
})

async function refresh() {
  loading.value = true
  try {
    const [list, st] = await Promise.all([
      sourceList({ q: query.value, tier: tier.value, page: page.value, size }),
      sourceStats()
    ])
    rows.value = list.items ?? []
    total.value = list.total
    stats.value = st
  } catch (e) {
    say(e instanceof ApiError ? e.message : '读取书源失败', 'err')
  } finally {
    loading.value = false
  }
}

function say(text: string, kind: 'ok' | 'warn' | 'err' = 'ok') {
  message.value = text
  messageKind.value = kind
}

async function runImport(payload: File | { url?: string; data?: string }) {
  busy.value = true
  say('正在解析并写入…')
  try {
    const r = await sourceImport(payload)
    const parts = [`解析 ${r.received} 条`, `新增 ${r.inserted}`, `更新 ${r.updated}`]
    if (r.skipped) parts.push(`跳过 ${r.skipped}（重名或字段缺失）`)
    if (r.invalid?.length) parts.push(`无效 ${r.invalid.length}${r.truncated ? '+' : ''}`)
    say(`${parts.join('，')}，用时 ${r.elapsedMs}ms`, r.skipped || r.invalid?.length ? 'warn' : 'ok')
    page.value = 1
    await refresh()
  } catch (e) {
    say(e instanceof ApiError ? e.message : '导入失败', 'err')
  } finally {
    busy.value = false
    if (fileInput.value) fileInput.value.value = ''
  }
}

function onFile(ev: Event) {
  const input = ev.target as HTMLInputElement
  const file = input.files?.[0]
  if (file) runImport(file)
}

function importUrl() {
  const v = urlInput.value.trim()
  if (!v) {
    say('先填一个 JSON 地址', 'warn')
    return
  }
  // 允许直接贴 JSON 文本，也允许贴地址
  if (v.startsWith('{') || v.startsWith('[')) runImport({ data: v })
  else runImport({ url: v })
}

async function probe() {
  probing.value = true
  say('正在探测站点可达性…')
  try {
    const r = await sourceProbe(200)
    remaining.value = r.remaining
    const ok = r.stats.byStatus?.ok ?? 0
    // 和规则体检一样把「本批多少条、还剩多少」说清楚，
    // 否则用户不知道再点一次是重复劳动还是继续往后走。
    const tail = remaining.value ? `，还剩 ${remaining.value} 条没探测` : '，全部探完'
    say(
      `本次探测 ${r.probed} 条，用时 ${(r.elapsedMs / 1000).toFixed(1)}s，累计可达 ${ok}${tail}`,
      'ok'
    )
    await refresh()
  } catch (e) {
    say(e instanceof ApiError ? e.message : '探测失败', 'err')
  } finally {
    probing.value = false
  }
}

async function checkRules() {
  checking.value = true
  say(`正在用「${checkKeyword.value}」体检规则…`)
  try {
    const r = await sourceCheck({ keyword: checkKeyword.value, limit: 8 })
    checkRemaining.value = r.remaining
    const empty = r.items.filter((it) => it.state === 'empty').length
    const fail = r.items.filter((it) => it.state === 'fail').length
    const tail = checkRemaining.value ? `，还剩 ${checkRemaining.value} 条 L1 源待体检` : '，L1 源已全部体检'
    say(
      `体检 ${r.checked} 条：${r.ok} 条能搜出书，${empty} 条结果为空，${fail} 条请求失败，用时 ${(
        r.elapsedMs / 1000
      ).toFixed(1)}s${tail}`,
      r.ok ? 'ok' : 'warn'
    )
    await refresh()
    // 后端体检跑的是 L1 + L2_JS 两类，这里少算 l2_js 会一直显示「还有 N 条待测」但其实已经测完了
    checkRemaining.value = Math.max(
      0,
      l1Count.value + jsCount.value - (stats.value?.ruleTested ?? 0)
    )
  } catch (e) {
    say(e instanceof ApiError ? e.message : '规则体检失败', 'err')
  } finally {
    checking.value = false
  }
}

async function debug(row: SourceRow) {
  debugRow.value = row
  debugTrace.value = null
  debugLoading.value = true
  try {
    debugTrace.value = await sourceDebug(row.id, checkKeyword.value || '诡秘之主')
  } catch (e) {
    say(e instanceof ApiError ? e.message : '调试失败', 'err')
    debugRow.value = null
  } finally {
    debugLoading.value = false
  }
}

function closeDebug() {
  debugRow.value = null
  debugTrace.value = null
}

const stageLabel: Record<string, string> = {
  ok: '规则可用',
  empty: '结果为空',
  parse_miss: '规则失配',
  http_error: '站点报错',
  request_error: '请求失败',
  parse_error: '书源解析失败'
}

async function toggle(row: SourceRow) {
  try {
    const r = await sourceToggle(row.id, !row.enabled)
    row.enabled = r.enabled
    stats.value = await sourceStats()
  } catch (e) {
    say(e instanceof ApiError ? e.message : '更新失败', 'err')
  }
}

async function remove(row: SourceRow) {
  const ok = await confirm({
    title: `删除书源「${row.name}」？`,
    message: '这条书源会从配置里移除，已入库的书不受影响。',
    okText: '删除',
    danger: true
  })
  if (!ok) return
  try {
    await sourceDelete(row.id)
    rows.value = rows.value.filter((r) => r.id !== row.id)
    total.value = Math.max(0, total.value - 1)
    stats.value = await sourceStats()
  } catch (e) {
    say(e instanceof ApiError ? e.message : '删除失败', 'err')
  }
}

function setTier(t: typeof tier.value) {
  tier.value = t
  page.value = 1
  refresh()
}

function search() {
  page.value = 1
  refresh()
}

const pageCount = computed(() => Math.max(1, Math.ceil(total.value / size)))

function go(delta: number) {
  const next = page.value + delta
  if (next < 1 || next > pageCount.value) return
  page.value = next
  refresh()
}

// 支持 /sources?debug=<id> 直接打开某条源的调试面板，方便把链接甩给作者排查
async function openFromQuery() {
  const id = Number(new URLSearchParams(location.search).get('debug'))
  if (!id) return
  const row = rows.value.find((r) => r.id === id)
  if (row) {
    await debug(row)
    return
  }
  debugRow.value = { id, name: `书源 #${id}`, url: '' } as SourceRow
  debugLoading.value = true
  try {
    debugTrace.value = await sourceDebug(id, checkKeyword.value || '诡秘之主')
  } catch {
    /* 打不开就保持空面板 */
  } finally {
    debugLoading.value = false
  }
}

onMounted(async () => {
  await refresh()
  void loadMediaCounts()
  await openFromQuery()
})

// 影视源 / 音乐源的条数走同一个配置文件，读一次分两半
async function loadMediaCounts() {
  try {
    const r = await listMediaSources()
    const list = r.sources ?? []
    tvCount.value = list.filter((s) => s.type === 'cms').length
    musicCount.value = list.filter((s) => s.type === 'music').length
    pansouOn.value = list.some((s) => s.type === 'pansou' && s.enabled)
  } catch {
    // 数不出来就不显示数字，不影响页面
  }
}
</script>

<template>
  <section class="page">
    <header class="head">
      <div>
        <p class="eyebrow">SOURCES</p>
        <h1>来源</h1>
        <p class="lead">
          {{
            tab === 'book'
              ? 'Legado 书源解析规则'
              : tab === 'tv'
                ? '苹果 CMS 采集接口'
                : tab === 'music'
                  ? '网易云 / NeteaseCloudMusicApi 接口'
                  : 'PanSou 网盘搜索接口'
          }}
        </p>
      </div>
    </header>

    <div class="only-tabs">
      <button :class="{ on: tab === 'book' }" @click="tab = 'book'">
        书源 <b>{{ total }}</b>
      </button>
      <button :class="{ on: tab === 'tv' }" @click="tab = 'tv'">
        影视源 <b>{{ tvCount }}</b>
      </button>
      <button :class="{ on: tab === 'music' }" @click="tab = 'music'">
        音乐源 <b>{{ musicCount }}</b>
      </button>
      <button :class="{ on: tab === 'pansou' }" @click="tab = 'pansou'">
        盘搜
        <span class="dot" :class="pansouOn ? 'ok' : 'off'" :title="pansouOn ? '已开启' : '未开启'" />
      </button>
    </div>

    <PanSouPanel v-if="tab === 'pansou'" @changed="loadMediaCounts" />
    <MediaSourcesPanel
      v-else-if="tab === 'tv' || tab === 'music'"
      :mode="tab === 'music' ? 'music' : 'tv'"
      @changed="loadMediaCounts"
    />

    <template v-if="tab === 'book'">
    <div class="import">
      <div class="import-row">
        <input ref="fileInput" type="file" accept=".json,application/json" hidden @change="onFile" />
        <AppButton :disabled="busy" @click="fileInput?.click()">选择 JSON 文件</AppButton>
        <span class="or">或</span>
        <input
          v-model="urlInput"
          class="url"
          type="text"
          placeholder="https://example.com/sources.json，也可以直接粘贴 JSON 文本"
          @keyup.enter="importUrl"
        />
        <AppButton variant="primary" :disabled="busy" @click="importUrl">导入</AppButton>
      </div>
      <p class="hint">支持 Legado 书源 JSON，上限 64MB。</p>
      <p v-if="message" class="msg" :class="messageKind">{{ message }}</p>
    </div>

    <div class="stats" v-if="stats">
      <div class="cell">
        <span class="k">书源总数</span>
        <span class="v num">{{ stats.total }}</span>
        <span class="s">启用 {{ stats.enabled }}</span>
      </div>
      <div class="cell">
        <span class="k">L1 纯规则</span>
        <span class="v num">{{ l1Count }}</span>
        <span class="s">只吃选择器，最快</span>
      </div>
      <div class="cell">
        <span class="k">JS 可跑</span>
        <span class="v num">{{ jsCount }}</span>
        <span class="s">@js / &lt;js&gt; 会执行</span>
      </div>
      <div class="cell">
        <span class="k">缺规则</span>
        <span class="v num">{{ incompleteCount }}</span>
        <span class="s">四段不齐</span>
      </div>
      <div class="cell">
        <span class="k">不可达</span>
        <span class="v num">{{ unreachableCount }}</span>
        <span class="s">已探测 {{ stats.probed }}</span>
      </div>
      <div class="cell">
        <span class="k">实测能搜到书</span>
        <span class="v num">{{ stats.ruleTested ? stats.usable : '—' }}</span>
        <span class="s">{{ stats.ruleTested ? `已体检 ${stats.ruleTested} 条` : '还没体检，先点「开始体检」' }}</span>
      </div>
    </div>

    <div class="toolbar">
      <input
        v-model="query"
        class="search"
        type="search"
        placeholder="搜书名、站点名或域名"
        @keyup.enter="search"
      />
      <div class="tabs">
        <button :class="{ on: tier === 'all' }" @click="setTier('all')">全部</button>
        <button :class="{ on: tier === 'l1' }" @click="setTier('l1')" title="只用规则就能抓，最稳">纯规则</button>
        <button :class="{ on: tier === 'l2_js' }" @click="setTier('l2_js')" title="规则外还要跑一小段 JS">规则+脚本</button>
        <button :class="{ on: tier === 'needs_js' }" @click="setTier('needs_js')" title="老式 JS 源，多半抓不到">依赖动态页</button>
        <button :class="{ on: tier === 'incomplete' }" @click="setTier('incomplete')" title="缺搜索或目录规则">配置不全</button>
      </div>
      <AppButton size="sm" :disabled="probing" @click="probe">
        {{ probing ? '探测中…' : remaining ? `继续探测（剩 ${remaining}）` : '探测站点可达性' }}
      </AppButton>
    </div>

    <div class="checkbar">
      <span class="k">规则体检</span>
      <input
        v-model="checkKeyword"
        class="kw"
        type="text"
        placeholder="用哪个书名试"
        @keyup.enter="checkRules"
      />
      <AppButton size="sm" variant="primary" :disabled="checking" @click="checkRules">
        {{ checking ? '体检中…' : checkRemaining ? `继续体检（剩 ${checkRemaining}）` : '开始体检' }}
      </AppButton>
      <span class="tip">用关键词跑一遍搜索，验证能不能搜出书。每批 8 条。</span>
    </div>

    <div v-if="loading && !rows.length" class="empty">读取中…</div>

    <div v-else-if="!rows.length" class="empty">
      <h2>还没有书源</h2>
      <p>导入一份 Legado 书源 JSON 开始。</p>
    </div>

    <table v-else class="table">
      <thead>
        <tr>
          <th class="c-name">名称</th>
          <th class="c-host">站点</th>
          <th class="c-tier">等级</th>
          <th class="c-rule">规则</th>
          <th class="c-probe">可达</th>
          <th class="c-switch">启用</th>
          <th class="c-act"></th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="row in rows" :key="row.id">
          <td class="c-name">
            <span class="name">{{ row.name }}</span>
            <span v-if="row.group" class="group">{{ row.group }}</span>
          </td>
          <td class="c-host">
            <span class="host">{{ row.url.replace(/^https?:\/\//, '').replace(/\/$/, '') }}</span>
          </td>
          <td class="c-tier">
            <span class="tag" :class="row.tier" :title="tierHint[row.tier] || ''">{{ tierLabel[row.tier] || row.tier }}</span>
          </td>
          <td class="c-rule">
            <button
              class="rule"
              :class="row.ruleStatus || 'untested'"
              :title="row.ruleError || (row.ruleStatus ? `体检关键词：${row.ruleKeyword}` : '点「调试」看单源详情')"
              @click="debug(row)"
            >
              <template v-if="row.ruleStatus === 'ok'">{{ row.ruleHits }} 本</template>
              <template v-else-if="row.ruleStatus === 'empty'">0 本</template>
              <template v-else-if="row.ruleStatus === 'fail'">失败</template>
              <template v-else>未测</template>
            </button>
          </td>
          <td class="c-probe">
            <span class="probe" :class="row.probeStatus">
              {{ statusLabel[row.probeStatus] || row.probeStatus }}
              <em v-if="row.probeLatencyMs" class="num">{{ row.probeLatencyMs }}ms</em>
              <!-- 单次探测只是一个点，一次抖动就会被判成挂了；这周里有过失败的，
                   把 7 天成功率一起摊出来，用户才知道是「偶发」还是「一直挂」 -->
              <em
                v-if="row.probe7dTotal >= 2 && row.probe7dOk < row.probe7dTotal"
                class="num"
                :title="`近 7 天探测 ${row.probe7dOk} / ${row.probe7dTotal} 次可达`"
              >
                7天 {{ row.probe7dOk }}/{{ row.probe7dTotal }}
              </em>
            </span>
          </td>
          <td class="c-switch">
            <button class="switch" :class="{ on: row.enabled }" role="switch" :aria-checked="row.enabled" @click="toggle(row)">
              <i />
            </button>
          </td>
          <td class="c-act">
            <button class="dbg" title="单源调试" @click="debug(row)">调试</button>
            <button class="del" title="删除" @click="remove(row)">删除</button>
          </td>
        </tr>
      </tbody>
    </table>

    <div v-if="debugRow" class="drawer">
      <header class="drawer-head">
        <div>
          <strong>{{ debugTrace?.name || debugRow.name }}</strong>
          <span class="dw-url">{{ debugRow.url.replace(/^https?:\/\//, '').replace(/\/$/, '') }}</span>
        </div>
        <button class="close" @click="closeDebug">收起</button>
      </header>

      <div v-if="debugLoading" class="empty">正在用「{{ checkKeyword }}」请求该源…</div>

      <template v-else-if="debugTrace">
        <div class="trace">
          <span class="badge" :class="debugTrace.stage">{{ stageLabel[debugTrace.stage] || debugTrace.stage }}</span>
          <span class="meta num">{{ debugTrace.method }} {{ debugTrace.status || '—' }}</span>
          <span class="meta num">{{ (debugTrace.bodyBytes / 1024).toFixed(0) }}KB</span>
          <span class="meta num">{{ debugTrace.elapsedMs }}ms</span>
          <span class="meta">bookList 命中 {{ debugTrace.itemCount }} 个节点 · 解析出 {{ debugTrace.books.length }} 本</span>
        </div>

        <p v-if="debugTrace.error" class="err-line">{{ debugTrace.error }}</p>

        <div class="kv">
          <span class="k">请求地址</span>
          <code class="v">{{ debugTrace.requestUrl }}</code>
        </div>

        <div v-if="debugTrace.books.length" class="books">
          <div v-for="(b, i) in debugTrace.books.slice(0, 12)" :key="i" class="brow">
            <span class="bname">{{ b.name }}</span>
            <span class="bauthor">{{ b.author || '无作者' }}</span>
          </div>
          <p v-if="debugTrace.books.length > 12" class="more">
            只看前 12 本，共 {{ debugTrace.books.length }} 本
          </p>
        </div>

        <details class="raw">
          <summary>响应原文预览（前 6000 字节）</summary>
          <pre>{{ debugTrace.bodyPreview }}</pre>
        </details>
      </template>
    </div>

    <div v-if="pageCount > 1" class="pager">
      <AppButton size="sm" :disabled="page <= 1" @click="go(-1)">上一页</AppButton>
      <span class="num">{{ page }} / {{ pageCount }}</span>
      <AppButton size="sm" :disabled="page >= pageCount" @click="go(1)">下一页</AppButton>
    </div>
    </template>
  </section>
</template>

<style scoped>
.head {
  display: flex;
  align-items: flex-end;
  justify-content: space-between;
  gap: var(--sp-8);
  padding-bottom: var(--sp-5);
  border-bottom: 1px solid var(--line);
}

.eyebrow {
  margin: 0 0 var(--sp-1);
  font-size: 11px;
  letter-spacing: 0.2em;
  color: var(--ink-3);
}

h1 {
  margin: 0;
  font-family: var(--font-serif);
  font-size: var(--fz-h1);
  font-weight: 600;
}

.lead {
  margin: 6px 0 0;
  font-size: var(--fz-body-s);
  color: var(--ink-3);
  line-height: 1.6;
}

.import {
  margin-top: var(--sp-6);
  padding: var(--sp-5);
  background: var(--surface);
  border: 1px solid var(--line);
  border-radius: var(--r-8);
}

.import-row {
  display: flex;
  align-items: center;
  gap: var(--sp-3);
}

.or {
  font-size: var(--fz-caption);
  color: var(--ink-3);
}

.url {
  flex: 1;
  height: 36px;
  padding: 0 var(--sp-3);
  border: 1px solid var(--line);
  border-radius: var(--r-6);
  background: var(--surface-2);
  font-size: var(--fz-body-s);
  color: var(--ink);
}

.url:focus {
  border-color: var(--accent);
  outline: none;
  background: var(--surface);
}

.hint {
  margin: var(--sp-3) 0 0;
  font-size: var(--fz-caption);
  color: var(--ink-3);
}

.msg {
  margin: var(--sp-2) 0 0;
  font-size: var(--fz-body-s);
}

.msg.ok {
  color: var(--ok);
}

.msg.warn {
  color: var(--warn);
}

.msg.err {
  color: var(--warn);
}

.stats {
  display: grid;
  grid-template-columns: repeat(6, minmax(0, 1fr));
  gap: 1px;
  margin-top: var(--sp-5);
  background: var(--line);
  border: 1px solid var(--line);
  border-radius: var(--r-8);
  overflow: hidden;
}

.cell {
  background: var(--surface);
  padding: var(--sp-4);
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.k {
  font-size: var(--fz-caption);
  color: var(--ink-3);
}

.v {
  font-family: var(--font-serif);
  font-size: 26px;
  line-height: 1.2;
}

.s {
  font-size: 11px;
  color: var(--ink-3);
}

.toolbar {
  display: flex;
  align-items: center;
  gap: var(--sp-3);
  margin: var(--sp-6) 0 var(--sp-3);
}

.search {
  width: 260px;
  height: 34px;
  padding: 0 var(--sp-3);
  border: 1px solid var(--line);
  border-radius: var(--r-6);
  background: var(--surface);
  font-size: var(--fz-body-s);
}

.search:focus {
  border-color: var(--accent);
  outline: none;
}

.tabs {
  display: flex;
  gap: var(--sp-1);
  margin-right: auto;
}

.tabs button {
  border: 1px solid transparent;
  background: transparent;
  color: var(--ink-3);
  font-size: var(--fz-body-s);
  padding: 5px 10px;
  border-radius: var(--r-6);
  cursor: pointer;
}

.tabs button:hover {
  color: var(--ink);
}

.tabs button.on {
  background: var(--accent-soft);
  color: var(--accent);
}

.table {
  width: 100%;
  border-collapse: collapse;
  table-layout: fixed;
  background: var(--surface);
  border: 1px solid var(--line);
  border-radius: var(--r-8);
  overflow: hidden;
}

.table th {
  text-align: left;
  font-weight: 400;
  font-size: var(--fz-caption);
  color: var(--ink-3);
  letter-spacing: 0.06em;
  padding: var(--sp-3) var(--sp-4);
  border-bottom: 1px solid var(--line);
  background: var(--surface-2);
}

.table td {
  padding: var(--sp-3) var(--sp-4);
  border-bottom: 1px solid var(--line-2);
  font-size: var(--fz-body-s);
  vertical-align: middle;
}

.table tr:last-child td {
  border-bottom: 0;
}

.c-name {
  width: 30%;
}

.c-host {
  width: 24%;
}

.c-tier {
  width: 96px;
}

.c-rule {
  width: 84px;
}

.c-probe {
  width: 104px;
}

.c-switch {
  width: 70px;
}

.c-act {
  width: 104px;
  text-align: right;
  white-space: nowrap;
}

.dbg,
.del {
  border: 0;
  background: transparent;
  color: var(--ink-3);
  font-size: 12px;
  cursor: pointer;
  padding: 2px 4px;
}

.dbg:hover {
  color: var(--accent);
}

/* 规则体检条 */
.checkbar {
  display: flex;
  align-items: center;
  gap: var(--sp-3);
  margin: 0 0 var(--sp-4);
  padding: var(--sp-3) var(--sp-4);
  border: 1px solid var(--line);
  border-radius: var(--r-8);
  background: var(--surface-2);
}

.checkbar .k {
  font-size: var(--fz-caption);
  color: var(--ink-3);
  letter-spacing: 0.06em;
}

.checkbar .kw {
  width: 150px;
  height: 30px;
  padding: 0 var(--sp-2);
  border: 1px solid var(--line);
  border-radius: var(--r-6);
  background: var(--surface);
  font-size: var(--fz-body-s);
}

.checkbar .kw:focus {
  border-color: var(--accent);
  outline: none;
}

.checkbar .tip {
  font-size: 12px;
  color: var(--ink-3);
  margin-left: auto;
}

.rule {
  border: 0;
  background: transparent;
  font-size: 12px;
  cursor: pointer;
  padding: 0;
  color: var(--ink-3);
}

.rule.ok {
  color: var(--ok);
}

.rule.empty {
  color: var(--ink-2);
}

.rule.fail {
  color: var(--warn);
}

.rule:hover {
  text-decoration: underline;
}

/* 单源调试抽屉 */
.drawer {
  margin-top: var(--sp-5);
  border: 1px solid var(--line);
  border-radius: var(--r-8);
  background: var(--surface);
  padding: var(--sp-4);
}

.drawer-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding-bottom: var(--sp-3);
  border-bottom: 1px solid var(--line-2);
}

.dw-url {
  margin-left: var(--sp-3);
  font-size: 12px;
  color: var(--ink-3);
}

.close {
  border: 0;
  background: transparent;
  color: var(--ink-3);
  font-size: 12px;
  cursor: pointer;
}

.trace {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: var(--sp-3);
  margin: var(--sp-3) 0;
}

.badge {
  padding: 2px 8px;
  border-radius: 3px;
  font-size: 11.5px;
  background: var(--surface-2);
  color: var(--ink-2);
  border: 1px solid var(--line);
}

.badge.ok {
  background: var(--accent-soft);
  color: var(--accent);
  border-color: transparent;
}

.badge.fail,
.badge.http_error,
.badge.request_error,
.badge.parse_error {
  background: var(--warn-soft);
  color: var(--warn);
  border-color: transparent;
}

.trace .meta {
  font-size: 12px;
  color: var(--ink-3);
}

.err-line {
  font-size: 12.5px;
  color: var(--warn);
  margin: 0 0 var(--sp-3);
}

.kv {
  display: flex;
  gap: var(--sp-3);
  font-size: 12px;
  margin-bottom: var(--sp-3);
}

.kv .k {
  color: var(--ink-3);
  flex: none;
}

.kv .v {
  color: var(--ink-2);
  word-break: break-all;
  font-family: var(--font-mono, ui-monospace, monospace);
  font-size: 12px;
  line-height: 1.6;
}

.books {
  border: 1px solid var(--line-2);
  border-radius: var(--r-6);
  overflow: hidden;
  margin-bottom: var(--sp-3);
}

.brow {
  display: flex;
  gap: var(--sp-3);
  padding: 6px var(--sp-3);
  font-size: 12.5px;
  border-bottom: 1px solid var(--line-2);
}

.brow:last-child {
  border-bottom: 0;
}

.bname {
  color: var(--ink);
}

.bauthor {
  color: var(--ink-3);
  margin-left: auto;
}

.more {
  padding: 6px var(--sp-3);
  margin: 0;
  font-size: 12px;
  color: var(--ink-3);
}

.raw summary {
  font-size: 12px;
  color: var(--ink-3);
  cursor: pointer;
}

.raw pre {
  margin: var(--sp-2) 0 0;
  padding: var(--sp-3);
  max-height: 320px;
  overflow: auto;
  background: var(--surface-2);
  border-radius: var(--r-6);
  font-size: 11.5px;
  line-height: 1.6;
  color: var(--ink-2);
  white-space: pre-wrap;
  word-break: break-all;
}

.name {
  display: block;
  color: var(--ink);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.group {
  display: block;
  font-size: 11px;
  color: var(--ink-3);
  margin-top: 2px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.host {
  color: var(--ink-2);
  font-family: var(--font-sans);
  display: block;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.tag {
  display: inline-block;
  padding: 1px 7px;
  border-radius: 3px;
  font-size: 11.5px;
  background: var(--surface-2);
  border: 1px solid var(--line);
  color: var(--ink-2);
}

.tag.l1 {
  background: var(--accent-soft);
  border-color: transparent;
  color: var(--accent);
}

.tag.l2_js {
  background: var(--info-soft, var(--accent-soft));
  border-color: transparent;
  color: var(--info, var(--accent));
}

.tag.needs_js {
  background: var(--warn-soft);
  border-color: transparent;
  color: var(--warn);
}

.probe {
  color: var(--ink-3);
}

.probe.ok {
  color: var(--ok);
}

.probe.timeout,
.probe.unreachable,
.probe.blocked {
  color: var(--warn);
}

.probe em {
  font-style: normal;
  margin-left: 6px;
  color: var(--ink-3);
  font-size: 11px;
}

.switch {
  width: 34px;
  height: 19px;
  border-radius: 999px;
  border: 1px solid var(--line);
  background: var(--surface-2);
  position: relative;
  cursor: pointer;
  padding: 0;
}

.switch i {
  position: absolute;
  top: 2px;
  left: 2px;
  width: 13px;
  height: 13px;
  border-radius: 50%;
  background: var(--ink-3);
  transition: transform 120ms ease, background 120ms ease;
}

.switch.on {
  background: var(--accent-soft);
  border-color: var(--accent);
}

.switch.on i {
  transform: translateX(15px);
  background: var(--accent);
}

.del {
  border: 0;
  background: none;
  color: var(--ink-3);
  font-size: var(--fz-caption);
  cursor: pointer;
  padding: 2px 4px;
}

.del:hover {
  color: var(--warn);
}

.empty {
  padding: var(--sp-10) var(--sp-6);
  text-align: center;
  border: 1px dashed var(--line);
  border-radius: var(--r-8);
  color: var(--ink-3);
}

.empty h2 {
  margin: 0 0 var(--sp-2);
  font-family: var(--font-serif);
  font-size: var(--fz-h2);
  color: var(--ink);
  font-weight: 600;
}

.empty p {
  margin: 0;
  font-size: var(--fz-body-s);
}

.pager {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: var(--sp-4);
  margin-top: var(--sp-5);
  font-size: var(--fz-body-s);
  color: var(--ink-3);
}
/* 来源的三类 tab：书源 / 影视源 / 音乐源 */
.only-tabs {
  display: flex;
  gap: 4px;
  border-bottom: 1px solid var(--line);
  margin-bottom: var(--sp-4);
}

.only-tabs button {
  padding: 8px 14px;
  font-size: var(--fz-body);
  color: var(--ink-2);
  background: transparent;
  border: 0;
  border-bottom: 2px solid transparent;
  margin-bottom: -1px;
  cursor: pointer;
}

.only-tabs button b {
  font-size: var(--fz-caption);
  font-weight: 500;
  color: var(--ink-3);
  margin-left: 4px;
}

.only-tabs button.on {
  color: var(--ink);
  font-weight: 600;
  border-bottom-color: var(--accent);
}

.only-tabs button.on b {
  color: var(--accent);
}

/* 盘搜开没开用点表示，别把「开/关」塞进页签名 */
.dot {
  display: inline-block;
  width: 6px;
  height: 6px;
  margin-left: 2px;
  border-radius: 50%;
  vertical-align: middle;
}

.dot.ok {
  background: var(--ok, #2f8f5b);
}

.dot.off {
  background: var(--ink-3);
  opacity: 0.5;
}</style>
