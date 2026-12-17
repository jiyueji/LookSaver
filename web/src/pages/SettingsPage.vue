<script setup lang="ts">
// 设置页：邀请码 + 账号管理。
//
// 以前邀请码只有 API（得拿 curl 调），改密码只有 CLI（得爬上服务器敲命令）。
// 家里几个人共用一台机器时，这两件事都该在网页上能做完，所以合成一个「设置」页：
// 同一个权限（管理员）、同一类操作（谁能进这个站）。
import { computed, onMounted, ref } from 'vue'
import { useRoute } from 'vue-router'
import AppButton from '../components/AppButton.vue'
import { confirm } from '../lib/confirm'
import {
  configExportSummary,
  createInvites,
  deleteInvite,
  deleteUser,
  downloadConfigExport,
  getUser,
  listInvites,
  listUsers,
  resetUserPassword,
  scrapeBatch,
  scrapeConfig,
  saveScrapeConfig,
  updateUser,
  type ConfigExportItem,
  type InviteItem,
  type ScrapeConfig,
  type UserItem
} from '../api/client'

const isAdmin = computed(() => getUser()?.role === 'admin')
const route = useRoute()
// 影音源已经挪到「来源」页的三个 tab 里；这里只留跟人和配置有关的事
type TabKey = 'invite' | 'user' | 'scrape' | 'export'
const tab = ref<TabKey>('invite')
{
  const want = String(route.query.tab || '')
  if (want === 'invite' || want === 'user' || want === 'scrape' || want === 'export') tab.value = want
}
const error = ref('')
const notice = ref('')

/* ---------- 邀请码 ---------- */

const invites = ref<InviteItem[]>([])
const unused = ref(0)
const invLoading = ref(true)
const invCount = ref(3)
const invHours = ref(72)
const creating = ref(false)

async function loadInvites() {
  invLoading.value = true
  try {
    const r = await listInvites()
    invites.value = r.items || []
    unused.value = r.unused || 0
  } catch (e: any) {
    error.value = e?.message || '读取邀请码失败'
  } finally {
    invLoading.value = false
  }
}

async function makeInvites() {
  creating.value = true
  error.value = ''
  notice.value = ''
  try {
    const r = await createInvites(invCount.value, invHours.value)
    notice.value = `生成 ${r.items.length} 个邀请码，${invHours.value} 小时内有效`
    await loadInvites()
  } catch (e: any) {
    error.value = e?.message || '生成失败'
  } finally {
    creating.value = false
  }
}

async function dropInvite(it: InviteItem) {
  const ok = await confirm({
    title: '作废这个邀请码？',
    message: '没被用掉的话会立刻失效。',
    okText: '作废',
    danger: true
  })
  if (!ok) return
  try {
    await deleteInvite(it.id)
    notice.value = '已作废'
    await loadInvites()
  } catch (e: any) {
    error.value = e?.message || '作废失败'
  }
}

function copyCode(code: string) {
  void navigator.clipboard?.writeText(code)
  notice.value = '邀请码已复制'
}

function fmtTime(ts?: number) {
  if (!ts) return ''
  const d = new Date(ts * 1000)
  const p = (n: number) => String(n).padStart(2, '0')
  return `${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`
}

/* ---------- 账号 ---------- */

const users = ref<UserItem[]>([])
const userLoading = ref(true)
const busyId = ref(0)
const meId = computed(() => getUser()?.id || 0)
const resetFor = ref(0)
const resetPwd = ref('')
// 配额上限（0 = 不限），从用户接口一并带回来，不另开接口
const quotaLimits = ref<{ dailyExport: number; dailyTransfer: number }>({ dailyExport: 0, dailyTransfer: 0 })

function quotaNote(u: UserItem): string {
  const lim = quotaLimits.value
  if (!lim.dailyExport && !lim.dailyTransfer) return ''
  const ex = u.usage?.exports ?? 0
  const tr = u.usage?.transfers ?? 0
  const parts: string[] = []
  if (lim.dailyExport) parts.push(`导出 ${ex}/${lim.dailyExport}`)
  if (lim.dailyTransfer) parts.push(`转存 ${tr}/${lim.dailyTransfer}`)
  return `上限 ${parts.join('、')}`
}

async function loadUsers() {
  userLoading.value = true
  try {
    const r = await listUsers()
    users.value = r.items || []
    if (r.limits) quotaLimits.value = r.limits
  } catch (e: any) {
    error.value = e?.message || '读取账号失败'
  } finally {
    userLoading.value = false
  }
}

async function setRole(u: UserItem, role: string) {
  busyId.value = u.id
  error.value = ''
  notice.value = ''
  try {
    await updateUser(u.id, { role })
    notice.value = `${u.username} 的角色已改为 ${role === 'admin' ? '管理员' : '普通用户'}`
    await loadUsers()
  } catch (e: any) {
    error.value = e?.message || '修改失败'
    await loadUsers()
  } finally {
    busyId.value = 0
  }
}

async function toggleStatus(u: UserItem) {
  const next = u.status === 'active' ? 'disabled' : 'active'
  if (next === 'disabled') {
    const ok = await confirm({
      title: `停用 ${u.username}？`,
      message: '他现在登录不了，书架和任务都还在。',
      okText: '停用',
      danger: true
    })
    if (!ok) return
  }
  busyId.value = u.id
  error.value = ''
  notice.value = ''
  try {
    await updateUser(u.id, { status: next })
    notice.value = next === 'disabled' ? `已停用 ${u.username}` : `已恢复 ${u.username}`
    await loadUsers()
  } catch (e: any) {
    error.value = e?.message || '修改失败'
  } finally {
    busyId.value = 0
  }
}

async function saveReset(u: UserItem) {
  if (resetPwd.value.length < 8) {
    error.value = '新密码至少 8 位'
    return
  }
  busyId.value = u.id
  error.value = ''
  notice.value = ''
  try {
    await resetUserPassword(u.id, resetPwd.value)
    notice.value = `已重置 ${u.username} 的密码，他需要重新登录`
    resetFor.value = 0
    resetPwd.value = ''
  } catch (e: any) {
    error.value = e?.message || '重置失败'
  } finally {
    busyId.value = 0
  }
}

async function removeUser(u: UserItem) {
  const ok = await confirm({
    title: `删掉账号 ${u.username}？`,
    message: '删了就不能再登录，数据不会一起清。',
    okText: '删除',
    danger: true
  })
  if (!ok) return
  busyId.value = u.id
  error.value = ''
  notice.value = ''
  try {
    await deleteUser(u.id)
    notice.value = `已删除 ${u.username}`
    await loadUsers()
  } catch (e: any) {
    error.value = e?.message || '删除失败'
  } finally {
    busyId.value = 0
  }
}

/* ---------- 刮削（TMDB） ---------- */
// 只认用户自己的 key：默认关闭，填了才能用；key 存本机 data/scrape.json，接口只回末四位
const sc = ref<ScrapeConfig | null>(null)
const scKey = ref('')
const scLang = ref('zh-CN')
const scBase = ref('')
const scDiscover = ref<'douban' | 'tmdb' | 'off'>('douban')
const scEnabled = ref(false)
const scBusy = ref(false)
const scBatchBusy = ref(false)
const scResult = ref('')

async function loadScrape() {
  try {
    const c = await scrapeConfig()
    sc.value = c
    scEnabled.value = c.enabled
    scLang.value = c.lang || 'zh-CN'
    scBase.value = c.base || ''
    scDiscover.value = c.discoverSource || 'douban'
  } catch (e: any) {
    error.value = e?.message || '读取刮削配置失败'
  }
}

async function saveScrape(clear = false) {
  scBusy.value = true
  error.value = ''
  notice.value = ''
  try {
    const r = await saveScrapeConfig({
      enabled: scEnabled.value,
      key: clear ? '' : scKey.value.trim(),
      lang: scLang.value,
      base: scBase.value.trim(),
      discoverSource: scDiscover.value,
      clearKey: clear
    })
    scKey.value = ''
    notice.value = clear
      ? 'TMDB key 已清除，刮削已停止'
      : r.ready
        ? `已保存，刮削可用（key 末四位 ${r.keyTail || '—'}）`
        : '已保存，但还没启用'
    await loadScrape()
  } catch (e: any) {
    error.value = e?.message || '保存失败'
  } finally {
    scBusy.value = false
  }
}

async function runBatch(redo = false) {
  scBatchBusy.value = true
  scResult.value = ''
  try {
    const r = await scrapeBatch({ limit: 20, redo })
    const bad = r.results.filter((x) => !x.ok)
    scResult.value =
      `处理 ${r.total} 条：成功 ${r.done} 条` +
      (bad.length ? `，${bad.length} 条没定下来（${bad.slice(0, 3).map((b) => b.title).join('、')}${bad.length > 3 ? '…' : ''}）` : '')
  } catch (e: any) {
    scResult.value = e?.message || '批量刮削失败'
  } finally {
    scBatchBusy.value = false
  }
}

/* ---------- 导出（配置备份） ---------- */
// 导的是你自己配的东西：书源规则、影视源、音乐源、电报频道。
// 文件名带条数和日期，拿到别的机器上直接能再从「来源」页导入。
const expItems = ref<ConfigExportItem[]>([])
const expLoading = ref(true)
const expBusy = ref('')
const expPath = ref('')

async function loadExport() {
  expLoading.value = true
  try {
    const r = await configExportSummary()
    expItems.value = r.items || []
    expPath.value = r.path || ''
  } catch (e: any) {
    error.value = e?.message || '读取导出清单失败'
  } finally {
    expLoading.value = false
  }
}

async function doExport(it: ConfigExportItem) {
  if (expBusy.value) return
  expBusy.value = it.key
  error.value = ''
  notice.value = ''
  try {
    await downloadConfigExport(it.key, it.fileName)
    notice.value = `已导出 ${it.fileName}`
  } catch (e: any) {
    error.value = e?.message || '导出失败'
  } finally {
    expBusy.value = ''
  }
}

onMounted(() => {
  if (!isAdmin.value) return
  void loadInvites()
  void loadUsers()
  void loadScrape()
  void loadExport()
})
</script>

<template>
  <section class="head">
    <div>
      <h1>设置</h1>
    </div>
  </section>

  <p v-if="!isAdmin" class="notice warn">这一页只有管理员能打开。</p>

  <template v-else>
    <p v-if="notice" class="notice">{{ notice }}</p>
    <p v-if="error" class="error">{{ error }}</p>

    <div class="tabs">
      <button :class="{ on: tab === 'invite' }" type="button" @click="tab = 'invite'">
        邀请码 <span class="num">{{ unused }}</span> 个未用
      </button>
      <button :class="{ on: tab === 'user' }" type="button" @click="tab = 'user'">
        账号 <span class="num">{{ users.length }}</span>
      </button>
      <!-- 页签名只写「是什么」，状态用小圆点表示，别把「关」字塞进标题里 -->
      <button :class="{ on: tab === 'scrape' }" type="button" @click="tab = 'scrape'">
        刮削
        <span class="dot" :class="sc?.ready ? 'ok' : 'off'" :title="sc?.ready ? '已开启' : '未开启'" />
      </button>
      <button :class="{ on: tab === 'export' }" type="button" @click="tab = 'export'">
        导出 <span class="num">{{ expItems.length }}</span>
      </button>
    </div>

    <!-- 邀请码 -->
    <section v-if="tab === 'invite'" class="card">
      <h2 class="col-h">生成邀请码</h2>
      <p class="hint">每个码只能用一次。</p>
      <div class="gen">
        <label>数量 <input v-model.number="invCount" type="number" min="1" max="50" /></label>
        <label>有效期（小时） <input v-model.number="invHours" type="number" min="1" max="720" /></label>
        <AppButton variant="primary" size="sm" :disabled="creating" @click="makeInvites">
          {{ creating ? '生成中…' : '生成' }}
        </AppButton>
      </div>

      <div v-if="invLoading" class="sk" />
      <p v-else-if="!invites.length" class="empty">还没有邀请码。</p>
      <ul v-else class="rows">
        <li v-for="it in invites" :key="it.id">
          <div class="r-main">
            <p class="r-title code">{{ it.code }}</p>
            <p class="r-sub">
              <span v-if="it.usedBy" class="tag used">已被使用</span>
              <span v-else class="tag">未使用</span>
              <span v-if="it.expiresAt">到期 {{ fmtTime(it.expiresAt) }}</span>
              <span v-else>长期有效</span>
            </p>
          </div>
          <div class="r-acts">
            <button class="link" type="button" @click="copyCode(it.code)">复制</button>
            <button class="link danger" type="button" @click="dropInvite(it)">作废</button>
          </div>
        </li>
      </ul>
    </section>

    <!-- 账号 -->
    <section v-else-if="tab === 'user'" class="card">
      <h2 class="col-h">账号</h2>
      <p class="hint">停用后不能登录，数据保留。</p>

      <div v-if="userLoading" class="sk" />
      <ul v-else class="rows">
        <li v-for="u in users" :key="u.id">
          <div class="r-main">
            <p class="r-title">
              {{ u.username }}
              <span v-if="u.id === meId" class="tag me">我</span>
              <span v-if="u.status === 'disabled'" class="tag off">已停用</span>
            </p>
            <p class="r-sub">
              <select
                class="role"
                :value="u.role"
                :disabled="busyId === u.id || u.id === meId"
                @change="setRole(u, ($event.target as HTMLSelectElement).value)"
              >
                <option value="admin">管理员</option>
                <option value="user">普通用户</option>
              </select>
              <span>创建于 {{ fmtTime(u.createdAt) }}</span>
              <span v-if="u.usage" class="num usage">
                今日 {{ u.usage.exports }} 导出 / {{ u.usage.transfers }} 转存
                <template v-if="quotaNote(u)"> · {{ quotaNote(u) }}</template>
              </span>
            </p>

            <div v-if="resetFor === u.id" class="reset">
              <input v-model="resetPwd" type="password" placeholder="新密码，至少 8 位" @keyup.enter="saveReset(u)" />
              <AppButton size="sm" :disabled="busyId === u.id" @click="saveReset(u)">保存</AppButton>
              <button class="link" type="button" @click="resetFor = 0">取消</button>
            </div>
          </div>

          <div class="r-acts">
            <button class="link" type="button" :disabled="busyId === u.id" @click="resetFor = u.id">改密</button>
            <button
              class="link"
              type="button"
              :disabled="busyId === u.id || u.id === meId"
              :title="u.id === meId ? '不能停用自己' : ''"
              @click="toggleStatus(u)"
            >
              {{ u.status === 'active' ? '停用' : '恢复' }}
            </button>
            <button
              class="link danger"
              type="button"
              :disabled="busyId === u.id || u.id === meId"
              :title="u.id === meId ? '不能删除自己' : ''"
              @click="removeUser(u)"
            >
              删除
            </button>
          </div>
        </li>
      </ul>
    </section>

    <!-- 刮削：接 TMDB 取海报和简介。默认关闭，没 key 就一个字都不发出去 -->
    <section v-else-if="tab === 'scrape'" class="card">
      <h2 class="col-h">刮削（TMDB）</h2>
      <p class="hint">
        没填 key 就保持关闭。key 免费申请：<code>themoviedb.org</code> → 设置 → API → 「API 密钥（v3 auth）」。
        只存在本机 <code>data/scrape.json</code>，接口只回末四位。
      </p>

      <div class="sc-form">
        <label class="sc-row">
          <span class="sc-k">发现页数据源</span>
          <select v-model="scDiscover" class="sc-in short">
            <option value="douban">豆瓣</option>
            <option value="tmdb">TMDB（需要上面的 key）</option>
            <option value="off">关闭发现页</option>
          </select>
        </label>

        <label class="sc-row">
          <span class="sc-k">启用刮削</span>
          <input v-model="scEnabled" type="checkbox" />
        </label>

        <label class="sc-row">
          <span class="sc-k">API Key</span>
          <input
            v-model="scKey"
            type="password"
            class="sc-in"
            :placeholder="sc?.hasKey ? `已保存（末四位 ${sc.keyTail || '****'}），留空表示不改` : '粘贴 v3 auth 的 API Key'"
          />
        </label>

        <label class="sc-row">
          <span class="sc-k">简介语言</span>
          <input v-model="scLang" class="sc-in short" placeholder="zh-CN" />
        </label>

        <label class="sc-row">
          <span class="sc-k">接口地址</span>
          <input v-model="scBase" class="sc-in" placeholder="留空用官方 api.themoviedb.org（可填反代）" />
        </label>
      </div>

      <div class="sc-acts">
        <AppButton variant="primary" size="sm" :disabled="scBusy" @click="saveScrape(false)">
          {{ scBusy ? '保存中…' : '保存' }}
        </AppButton>
        <AppButton size="sm" :disabled="scBusy || !sc?.hasKey" @click="saveScrape(true)">清除 key</AppButton>
        <AppButton
          size="sm"
          :disabled="!sc?.ready || scBatchBusy"
          :title="sc?.ready ? '' : '先填 key 并启用'"
          @click="runBatch(false)"
        >
          {{ scBatchBusy ? '正在刮…' : '补齐待刮削（20 条）' }}
        </AppButton>
      </div>

      <p v-if="scResult" class="notice">{{ scResult }}</p>
      <p class="hint tight" v-if="sc?.path" :title="sc.path">配置写在：{{ sc.path }}</p>
      <p class="hint">
        只处理还没刮到的条目，手动匹配过的不会被覆盖。
      </p>
    </section>

    <!-- 导出：把配置带去别的机器 / 备份 -->
    <section v-else class="card">
      <h2 class="col-h">导出配置</h2>
      <p class="hint">
        文件名带条数和日期。书源能在「来源」页导回；频道导出带分类，重建时不用再一个个改。
      </p>

      <p v-if="expLoading" class="hint">正在统计…</p>
      <ul v-else class="exp">
        <li v-for="it in expItems" :key="it.key">
          <div class="exp-main">
            <p class="exp-title">
              {{ it.label }}
              <span class="exp-cnt">{{ it.count }} {{ it.unit }}</span>
            </p>
            <p class="exp-file">{{ it.fileName }}</p>
            <p v-if="it.note" class="exp-note">{{ it.note }}</p>
          </div>
          <AppButton
            size="sm"
            :variant="it.key === 'all' ? 'primary' : 'secondary'"
            :disabled="!!expBusy || (it.key !== 'all' && !it.count)"
            @click="doExport(it)"
          >
            {{ expBusy === it.key ? '导出中…' : '导出' }}
          </AppButton>
        </li>
      </ul>

      <p v-if="expPath" class="hint tight" :title="expPath">影视源 / 音乐源存在：{{ expPath }}</p>
      <p class="hint tight">
        影视源、音乐源里的 Key 和密码会一并导出，分享前自行处理。
      </p>
    </section>

  </template>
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

.notice,
.error {
  margin: 0 0 var(--sp-3);
  font-size: var(--fz-body-s);
}

.notice.warn {
  color: var(--warn);
}

.tabs {
  display: flex;
  gap: var(--sp-2);
  margin-bottom: var(--sp-4);
}

.tabs button {
  padding: 6px 14px;
  border: 1px solid var(--line);
  border-radius: 999px;
  background: var(--surface);
  color: var(--ink-2);
  font-size: var(--fz-body-s);
  cursor: pointer;
}

.tabs button.on {
  border-color: var(--accent);
  color: var(--accent);
  background: var(--surface);
}

/* 刮削开关状态：一个小圆点，比在页签名里堆「已开/关」干净 */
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
}

.card {
  background: var(--surface);
  border: 1px solid var(--line);
  border-radius: var(--r-8);
  padding: var(--sp-4) var(--sp-5);
}

.col-h {
  font-family: var(--font-serif);
  font-size: var(--fz-h3);
  margin: 0 0 var(--sp-2);
}

.hint {
  color: var(--ink-3);
  font-size: var(--fz-caption);
  line-height: 1.7;
  margin: 0 0 var(--sp-3);
}

.gen {
  display: flex;
  align-items: flex-end;
  gap: var(--sp-3);
  flex-wrap: wrap;
  margin-bottom: var(--sp-4);
}

.gen label {
  display: flex;
  flex-direction: column;
  gap: 4px;
  font-size: var(--fz-caption);
  color: var(--ink-3);
}

.gen input {
  width: 110px;
  height: 30px;
  padding: 0 var(--sp-2);
  border: 1px solid var(--line);
  border-radius: var(--r-6);
  background: var(--surface);
  color: var(--ink);
  font-size: var(--fz-body-s);
}

.rows {
  list-style: none;
  margin: 0;
  padding: 0;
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
}

.r-title.code {
  font-family: var(--font-mono, monospace);
  letter-spacing: 0.06em;
}

.r-sub {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--sp-2);
  margin: 0;
  font-size: var(--fz-caption);
  color: var(--ink-3);
}

.tag {
  padding: 1px 6px;
  border-radius: var(--r-6);
  background: var(--surface-2);
  color: var(--ink-2);
  font-size: var(--fz-caption);
}

.tag.used,
.tag.off {
  color: var(--warn);
}

.tag.me {
  color: var(--accent);
}

.role {
  height: 26px;
  padding: 0 4px;
  border: 1px solid var(--line);
  border-radius: var(--r-6);
  background: var(--surface);
  color: var(--ink);
  font-size: var(--fz-caption);
}

.r-acts {
  display: flex;
  align-items: center;
  gap: var(--sp-3);
  flex: 0 0 auto;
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
  color: var(--accent);
}

.link.danger:hover {
  color: var(--warn);
}

.link:disabled {
  opacity: 0.4;
  cursor: not-allowed;
}

.reset {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  margin-top: var(--sp-2);
}

.reset input {
  flex: 1 1 180px;
  max-width: 240px;
  height: 30px;
  padding: 0 var(--sp-2);
  border: 1px solid var(--line);
  border-radius: var(--r-6);
  background: var(--surface);
  color: var(--ink);
  font-size: var(--fz-body-s);
}

.sk {
  height: 120px;
  border-radius: var(--r-6);
  background: var(--surface-2);
  border: 1px dashed var(--line);
}

.empty {
  color: var(--ink-3);
  font-size: var(--fz-body-s);
  margin: var(--sp-4) 0 0;
}

/* 刮削表单 */
.sc-form {
  display: flex;
  flex-direction: column;
  gap: 10px;
  margin-top: var(--sp-4);
}

.sc-row {
  display: flex;
  align-items: center;
  gap: 12px;
}

.sc-k {
  width: 84px;
  flex: none;
  font-size: var(--fz-body-s);
  color: var(--ink-2);
}

.sc-in {
  flex: 1;
  height: 32px;
  padding: 0 10px;
  border: 1px solid var(--line);
  border-radius: var(--r-6);
  background: var(--surface);
  font-size: var(--fz-body-s);
  color: var(--ink);
}

.sc-in.short {
  flex: none;
  width: 140px;
}

/* 下拉的选项文字比输入框长，140px 装不下「豆瓣（默认，不用 key）」 */
select.sc-in.short {
  width: 220px;
}

.sc-acts {
  display: flex;
  align-items: center;
  gap: var(--sp-3);
  margin-top: var(--sp-4);
  flex-wrap: wrap;
}

/* 导出列表 */
.exp {
  list-style: none;
  margin: var(--sp-3) 0 0;
  padding: 0;
}

.exp li {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: var(--sp-4);
  padding: var(--sp-3) 0;
  border-bottom: 1px dashed var(--line-2);
}

.exp li:last-child {
  border-bottom: 0;
}

.exp-main {
  min-width: 0;
}

.exp-title {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  margin: 0 0 4px;
  font-size: var(--fz-body-s);
  color: var(--ink);
}

.exp-cnt {
  padding: 1px 7px;
  border-radius: 999px;
  background: var(--surface-2);
  color: var(--accent);
  font-size: var(--fz-caption);
}

.exp-file {
  margin: 0;
  color: var(--ink-2);
  font-size: var(--fz-caption);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.exp-note {
  margin: 4px 0 0;
  color: var(--ink-3);
  font-size: var(--fz-caption);
  line-height: 1.6;
}
</style>