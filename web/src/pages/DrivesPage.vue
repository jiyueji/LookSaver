<script setup lang="ts">
import { computed, nextTick, onMounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import AppButton from '../components/AppButton.vue'
import DirPicker from '../components/DirPicker.vue'
import { useJobPolling } from '../composables/useJobPolling'
import { cleanPath } from '../utils/drivePath'
import { driveLabel, platformOf, TRANSFERABLE } from '../utils/shareLink'
import { toastError, toastSuccess } from '../lib/toast'
import { confirm } from '../lib/confirm'
import {
  bindDrive,
  checkDrive,
  createTransfer,
  deleteDrive,
  fetchTransfer,
  listDrives,
  previewTransfer,
  type DriveAccount,
  type ShareItem,
  type TransferJob
} from '../api/client'

const router = useRouter()
const drives = ref<DriveAccount[]>([])
const mock = ref(false)
const loading = ref(true)
const error = ref('')
const notice = ref('')

const bindType = ref('quark')
const bindCookie = ref('')

// 绑定表单的文案跟着网盘类型走：贴错了 cookie 会得到一个很莫名的「Cookie 失效」
const bindName = computed(() => ({ quark: '夸克网盘', baidu: '百度网盘', '115': '115 网盘', mock: '模拟盘' }[bindType.value] ?? '网盘'))
const bindHost = computed(() => ({ quark: 'pan.quark.cn', baidu: 'pan.baidu.com', '115': '115.com', mock: '本地' }[bindType.value] ?? ''))
const cookieHint = computed(() => {
  switch (bindType.value) {
    case 'baidu':
      return '从 pan.baidu.com 的请求头里复制，至少要有 BDUSS 和 STOKEN'
    case '115':
      return '从 115.com 的请求头里复制，至少要有 UID、CID、SEID、KID'
    case 'mock':
      return '随便填个字符串就行'
    default:
      return '从浏览器 F12 → Network → 任意请求的 Cookie 头里整段复制'
  }
})
const binding = ref(false)
const bindError = ref('')
const bindNotice = ref('')
const bindMsgEl = ref<HTMLElement | null>(null)

// 「用这个」要记住：刷新一次就跳回第一个账号，用户会以为自己的选择没生效
const driveId = ref<number | null>(Number(localStorage.getItem('bs.driveId') || 0) || null)
const shareUrl = ref('')
const passcode = ref('')
const toDir = ref('')
const transferring = ref(false)
const job = ref<TransferJob | null>(null)
const preview = ref<{ title: string; total: number; items: ShareItem[] } | null>(null)
const picked = ref<string[]>([])
const previewing = ref(false)
const poller = useJobPolling(async () => {
  if (!job.value) return 'stop'
  try {
    const j = await fetchTransfer(job.value.jobId)
    job.value = j
    return j.status === 'done' || j.status === 'failed' ? 'done' : 'continue'
  } catch {
    error.value = '查询转存进度失败，请去任务页看结果'
    return 'stop'
  }
}, 1200)

const current = computed(() => drives.value.find((d) => d.id === driveId.value) || drives.value[0] || null)
const usable = computed(() => drives.value.filter((d) => d.status !== 'expired'))

async function load() {
  loading.value = true
  try {
    const r = await listDrives()
    drives.value = r.items || []
    mock.value = !!r.mock
    // 上次用的账号可能已经解绑：只有它还在列表里才沿用
    if (!driveId.value || !drives.value.some((d) => d.id === driveId.value)) {
      driveId.value = drives.value.length ? drives.value[0].id : null
    }
    error.value = ''
  } catch (e: any) {
    error.value = e?.message || '读取网盘账号失败'
  } finally {
    loading.value = false
  }
}

async function bind() {
  binding.value = true
  bindError.value = ''
  bindNotice.value = ''
  if (!bindCookie.value.trim() && !mock.value) {
    // 不要用 disabled 把按钮变成「点了没反应」，直接说清楚缺什么
    binding.value = false
    bindError.value = '先把夸克 Cookie 粘到上面的框里'
    await nextTick()
    bindMsgEl.value?.scrollIntoView({ block: 'center', behavior: 'smooth' })
    return
  }
  try {
    const r = await bindDrive(bindType.value, bindCookie.value.trim())
    bindCookie.value = ''
    bindNotice.value =
      `已绑定「${r.nickname || r.member || r.id}」，容量 ${size(r.quotaUsed)} / ${size(r.quotaTotal)}` +
      (mock.value ? '（模拟盘模式，未真连）' : '')
    await load()
  } catch (e: any) {
    // 失败原因必须显示在按钮下面：之前只写页面顶端，
    // 用户滚到绑定表单时根本看不到，感觉就是「点了没反应」
    bindError.value = e?.message || '绑定失败'
    await nextTick()
    bindMsgEl.value?.scrollIntoView({ block: 'center', behavior: 'smooth' })
  } finally {
    binding.value = false
  }
}

async function recheck(d: DriveAccount) {
  error.value = ''
  notice.value = ''
  try {
    const r = await checkDrive(d.id)
    notice.value = `体检通过：${r.nickname || '已连接'}，已用 ${size(r.quotaUsed)} / ${size(r.quotaTotal)}`
    toastSuccess(notice.value)
    await load()
  } catch (e: any) {
    error.value = e?.message || '体检失败'
    // 接口层的 toast 已经弹了，这里再兜一次：万一错误不是从 request() 出来的
    toastError(error.value)
    await load()
  }
}

async function unbind(d: DriveAccount) {
  const ok = await confirm({
    title: `解绑「${d.nickname || d.type}」？`,
    message: '本机保存的 Cookie 会被删掉，网盘里的文件不受影响。',
    okText: '解绑',
    danger: true
  })
  if (!ok) return
  try {
    await deleteDrive(d.id)
    notice.value = '已解绑'
    driveId.value = null
    await load()
  } catch (e: any) {
    error.value = e?.message || '解绑失败'
  }
}

/** 手输链接也得先看清楚：认不出平台的、还没接驱动的（阿里云盘）、链接和账号不同平台的，
 * 都在这里挡住并说人话，别把注定失败的请求丢给后端换一个 400。 */
function shareProblem(): string {
  const url = shareUrl.value.trim()
  if (!url) return '粘贴一条分享链接'
  const p = platformOf(url)
  if (!p) return '这个链接认不出是哪个网盘，支持夸克 / 百度 / 115 的分享链接'
  if (!TRANSFERABLE.includes(p)) {
    return `${driveLabel(p)}还没接转存，这条链接暂时存不了；换成夸克 / 百度 / 115 的链接`
  }
  const d = current.value
  if (d && d.type !== p) {
    return `这是${driveLabel(p)}的分享，要选一个${driveLabel(p)}账号才能存（当前用着${driveLabel(d.type)}）`
  }
  return ''
}

async function doPreview() {
  const d = current.value
  const problem = shareProblem()
  if (!d) {
    error.value = '先绑定账号并粘贴分享链接'
    return
  }
  if (problem) {
    error.value = problem
    return
  }
  previewing.value = true
  error.value = ''
  notice.value = ''
  try {
    const r = await previewTransfer({
      driveId: d.id,
      shareUrl: shareUrl.value.trim(),
      passcode: passcode.value.trim()
    })
    preview.value = r
    picked.value = r.items.map((i) => i.fid)
    notice.value = `解析到「${r.title || '未命名分享'}」，共 ${r.items.length} 个条目`
  } catch (e: any) {
    preview.value = null
    error.value = e?.message || '解析分享失败'
  } finally {
    previewing.value = false
  }
}

function togglePick(fid: string) {
  picked.value = picked.value.includes(fid)
    ? picked.value.filter((x) => x !== fid)
    : [...picked.value, fid]
}

function allPicked() {
  return !!preview.value && picked.value.length === preview.value.items.length
}

function toggleAll() {
  if (!preview.value) return
  picked.value = allPicked() ? [] : preview.value.items.map((i) => i.fid)
}

async function transfer() {
  const d = current.value
  if (!d) {
    error.value = '先绑定一个网盘账号'
    return
  }
  const problem = shareProblem()
  if (problem) {
    error.value = problem
    return
  }
  if (d.status === 'expired') {
    error.value = '这个账号的 Cookie 已失效，先「重新体检」或重新绑定'
    return
  }
  if (preview.value && picked.value.length === 0) {
    error.value = '至少要勾一个条目'
    return
  }
  transferring.value = true
  error.value = ''
  notice.value = ''
  job.value = null
  try {
    const r = await createTransfer({
      driveId: d.id,
      shareUrl: shareUrl.value.trim(),
      passcode: passcode.value.trim(),
      toDir: cleanPath(toDir.value),
      fids: preview.value ? picked.value : []
    })
    job.value = { jobId: r.jobId, status: 'queued', progress: 0 }
    poller.start()
  } catch (e: any) {
    error.value = e?.message || '转存失败'
  } finally {
    transferring.value = false
  }
}

function size(n?: number) {
  if (!n) return '—'
  if (n < 1 << 30) return `${(n / (1 << 20)).toFixed(0)} MB`
  return `${(n / (1 << 30)).toFixed(1)} GB`
}

function usedPct(d: DriveAccount) {
  if (!d.quotaTotal) return 0
  return Math.min(100, Math.round((d.quotaUsed / d.quotaTotal) * 100))
}

function ago(ts?: number) {
  if (!ts) return '未校验'
  const diff = Math.floor(Date.now() / 1000) - ts
  if (diff < 60) return '刚刚'
  if (diff < 3600) return `${Math.floor(diff / 60)} 分钟前`
  if (diff < 86400) return `${Math.floor(diff / 3600)} 小时前`
  return `${Math.floor(diff / 86400)} 天前`
}

watch(driveId, (v) => {
  try {
    localStorage.setItem('bs.driveId', v ? String(v) : '')
  } catch {
    /* ignore */
  }
})
onMounted(() => void load())
</script>

<template>
  <section class="head">
    <div>
      <h1>网盘</h1>
      <p class="muted">
        转存夸克 / 百度 / 115 的分享到自己账号。
      </p>
    </div>
    <AppButton size="sm" :disabled="loading" @click="load">刷新</AppButton>
  </section>

  <p v-if="mock" class="banner">
    当前是<strong>模拟盘模式</strong>（LOOKSAVER_DRIVE_MOCK=1）：不会真的连夸克，文件写到
    <code>data/mockdrive/</code>，用来验证整条链路。
  </p>

  <p v-if="notice" class="notice">{{ notice }}</p>
  <p v-if="error && !drives.length" class="error">{{ error }}</p>


  <div class="grid">
    <section class="col">
      <h2 class="col-h">已绑定</h2>

      <div v-if="loading" class="card sk" />

      <div v-else-if="!drives.length" class="empty">
        <p>还没有绑定网盘。在下面「绑定新账号」里粘一个夸克 Cookie 就能开始。</p>
      </div>

      <article v-for="d in drives" v-else :key="d.id" class="card" :class="{ on: current?.id === d.id }">
        <header class="d-head">
          <div>
            <h3 class="d-name">{{ d.nickname || driveLabel(d.type) + '账号' }}</h3>
            <p class="d-sub">
              <span class="tag">{{ driveLabel(d.type) }}</span>
              <span :class="['dot', d.status]">{{ d.status === 'ok' ? '正常' : '已失效' }}</span>
              <span class="ago">{{ ago(d.checkedAt) }}</span>
            </p>
          </div>
          <button class="pick" type="button" @click="driveId = d.id">
            {{ current?.id === d.id ? '当前使用' : '用这个' }}
          </button>
        </header>

        <div class="quota">
          <div class="q-bar"><i :style="{ width: usedPct(d) + '%' }" /></div>
          <p class="q-text">{{ size(d.quotaUsed) }} / {{ size(d.quotaTotal) }}</p>
        </div>

        <div class="d-acts">
          <AppButton size="sm" @click="recheck(d)">重新体检</AppButton>
          <button class="link danger" type="button" @click="unbind(d)">解绑</button>
        </div>
      </article>
    </section>

    <section class="col">
      <h2 class="col-h">转存一条分享</h2>

      <div class="card">
        <label class="field">
          <span class="lbl">分享链接</span>
          <input v-model="shareUrl" type="text" placeholder="https://pan.quark.cn/s/xxxxxxxx" />
        </label>

        <label class="field">
          <span class="lbl">提取码（没有就留空）</span>
          <input v-model="passcode" type="text" placeholder="4 位提取码" maxlength="8" />
        </label>

        <!-- 目录不能是一个写死 LookSaver 的裸输入框：用户得能看见网盘里真实有什么，再点着选 -->
        <div class="field">
          <span class="lbl">存到哪个目录</span>
          <DirPicker v-model="toDir" :drive-id="current?.id" />
        </div>

        <p class="hint">
          当前使用：<b>{{ current ? (current.nickname || driveLabel(current.type)) : '未选择' }}</b>
          <template v-if="!usable.length">（先绑定一个可用的账号）</template>
        </p>

        <div class="acts-line">
          <AppButton size="sm" :disabled="previewing" @click="doPreview">
            {{ previewing ? '解析中…' : '预览内容' }}
          </AppButton>
          <AppButton variant="primary" :disabled="transferring" @click="transfer">
            {{ transferring ? '提交中…' : preview ? `转存选中（${picked.length}）` : '开始转存' }}
          </AppButton>
        </div>

        <p v-if="error" class="error inline">{{ error }}</p>

        <div v-if="preview" class="pv">
          <div class="pv-head">
            <button class="link" type="button" @click="toggleAll">
              {{ allPicked() ? '取消全选' : '全选' }}
            </button>
            <span class="pv-title">{{ preview.title || '未命名分享' }} · {{ preview.items.length }} 项</span>
          </div>
          <ul class="pv-list">
            <li v-for="it in preview.items" :key="it.fid">
              <label>
                <input
                  type="checkbox"
                  :checked="picked.includes(it.fid)"
                  @change="togglePick(it.fid)"
                />
                <span class="pv-name">{{ it.name }}</span>
                <span class="pv-size">{{ it.dir ? '文件夹' : size(it.size) }}</span>
              </label>
            </li>
          </ul>
        </div>

        <div v-if="job" class="job">
          <div class="j-bar"><i :style="{ width: Math.max(6, job.progress) + '%' }" /></div>
          <p class="j-status">
            <template v-if="job.status === 'queued'">排队中…</template>
            <template v-else-if="job.status === 'running'">正在转存 {{ job.progress }}%</template>
            <template v-else-if="job.status === 'done'">
              转存完成：{{ job.result?.files || 0 }} 个文件 → {{ job.result?.toDir || toDir }}
            </template>
            <template v-else>失败：{{ job.error }}</template>
          </p>
          <ul v-if="job.status === 'done' && job.result?.names?.length" class="j-files">
            <li v-for="(n, i) in job.result.names" :key="i">{{ n }}</li>
          </ul>
          <button v-if="job.status === 'done' || job.status === 'failed'" class="link" type="button" @click="router.push('/tasks')">
            去任务中心看记录
          </button>
        </div>
      </div>

      <h2 class="col-h">绑定新账号</h2>
      <div class="card">
        <div class="row2">
          <div class="field">
            <span class="lbl">类型</span>
            <div class="types">
              <button
                v-for="t in [
                  { v: 'quark', n: '夸克' },
                  { v: 'baidu', n: '百度' },
                  { v: '115', n: '115' },
                  ...(mock ? [{ v: 'mock', n: '模拟盘' }] : [])
                ]"
                :key="t.v"
                type="button"
                class="type"
                :class="{ on: bindType === t.v }"
                @click="bindType = t.v"
              >
                {{ t.n }}
              </button>
            </div>
          </div>
        </div>
        <label class="field">
          <span class="lbl">Cookie</span>
          <textarea
            v-model="bindCookie"
            rows="4"
            :placeholder="cookieHint"
          />
        </label>
        <details class="how">
          <summary>怎么拿到 {{ bindName }} Cookie</summary>
          <ol>
            <li>电脑浏览器打开 <code>{{ bindHost }}</code> 并登录</li>
            <li>F12 打开开发者工具 → Network，随便点一个请求</li>
            <li>右侧 Request Headers 里找 <code>Cookie</code>，整行复制</li>
            <li>粘到上面，点「验证并绑定」——会先真连一次，通了才保存</li>
          </ol>
          <p class="hint" v-if="bindType === 'baidu'">百度至少要带 <code>BDUSS</code> 和 <code>STOKEN</code>。</p>
          <p class="hint" v-if="bindType === '115'">115 至少要带 <code>UID</code>、<code>CID</code>、<code>SEID</code>、<code>KID</code>。</p>
        </details>
        <AppButton :disabled="binding" @click="bind">
          {{ binding ? `验证中…（连${bindName}大概要几秒）` : '验证并绑定' }}
        </AppButton>

        <div ref="bindMsgEl">
          <p v-if="bindError" class="error">{{ bindError }}</p>
          <p v-if="bindNotice" class="notice">{{ bindNotice }}</p>
          <p v-if="binding" class="hint">验证中…</p>
        </div>
      </div>
    </section>
  </div>
</template>

<style scoped>
.head {
  display: flex;
  align-items: flex-end;
  justify-content: space-between;
  gap: var(--sp-4);
  margin-bottom: var(--sp-6);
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

.banner {
  margin: 0 0 var(--sp-4);
  padding: var(--sp-3);
  background: var(--accent-soft);
  border: 1px solid var(--accent);
  border-radius: var(--r-6);
  font-size: var(--fz-body-s);
  color: var(--ink-2);
}

.banner code,
.how code {
  font-family: var(--font-mono, monospace);
  font-size: 12px;
  background: var(--surface-2);
  padding: 1px 4px;
  border-radius: 3px;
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
}

.error.inline {
  margin: var(--sp-3) 0 0;
}

.grid {
  display: grid;
  grid-template-columns: minmax(0, 1fr) minmax(0, 1.15fr);
  gap: var(--sp-6);
  align-items: start;
}

@media (max-width: 900px) {
  .grid {
    grid-template-columns: 1fr;
  }
}

.col-h {
  font-family: var(--font-serif);
  font-size: var(--fz-h3);
  margin: 0 0 var(--sp-3);
}

.col {
  min-width: 0;
}

.card {
  padding: var(--sp-4);
  background: var(--surface);
  border: 1px solid var(--line);
  border-radius: var(--r-8);
  margin-bottom: var(--sp-3);
}

.card.on {
  border-color: var(--accent);
}

.card.sk {
  height: 120px;
  background: var(--surface-2);
  border-style: dashed;
}

.empty {
  padding: var(--sp-6);
  border: 1px dashed var(--line-2);
  border-radius: var(--r-8);
  color: var(--ink-3);
  font-size: var(--fz-body-s);
}

.empty p {
  margin: 0;
}

.d-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: var(--sp-3);
}

.d-name {
  font-family: var(--font-serif);
  font-size: var(--fz-h3);
  margin: 0 0 4px;
}

.d-sub {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  margin: 0;
  font-size: var(--fz-caption);
  color: var(--ink-3);
}

.tag {
  border: 1px solid var(--line-2);
  border-radius: 3px;
  padding: 0 4px;
  letter-spacing: 0.04em;
}

.dot.ok {
  color: var(--accent);
}

.dot.expired {
  color: var(--warn);
}

.pick {
  border: 1px solid var(--line);
  background: var(--surface-2);
  color: var(--ink-2);
  font-size: var(--fz-caption);
  padding: 3px 8px;
  border-radius: var(--r-6);
  cursor: pointer;
  white-space: nowrap;
}

.quota {
  margin: var(--sp-3) 0 var(--sp-2);
}

.q-bar {
  height: 4px;
  background: var(--line-2);
  border-radius: 2px;
  overflow: hidden;
}

.q-bar i {
  display: block;
  height: 100%;
  background: var(--accent);
}

.q-text {
  margin: 4px 0 0;
  font-size: var(--fz-caption);
  color: var(--ink-3);
}

.d-acts {
  display: flex;
  align-items: center;
  gap: var(--sp-3);
  margin-top: var(--sp-2);
}

.field {
  display: block;
  margin-bottom: var(--sp-3);
}

.lbl {
  display: block;
  font-size: var(--fz-caption);
  color: var(--ink-3);
  margin-bottom: 4px;
}

/* 只作用于表单控件：早先写成裸 input 选择器，把预览列表里的
   checkbox 也撑成 width:100%，文件名被挤成 0 宽直接看不见 */
.field input,
.field input[type='text'],
textarea,
select {
  width: 100%;
  box-sizing: border-box;
  background: var(--surface-2);
  border: 1px solid var(--line);
  border-radius: var(--r-6);
  color: var(--ink);
  font-size: var(--fz-body-s);
  padding: 8px 10px;
  font-family: inherit;
}

.field input:focus,
textarea:focus,
select:focus {
  outline: none;
  border-color: var(--accent);
}

/* 网盘类型只有三四项，用一排选项比原生下拉更直观，也跟站内其它选择器一致 */
.types {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}

.type {
  padding: 6px 14px;
  border: 1px solid var(--line);
  border-radius: 999px;
  background: var(--surface-2);
  color: var(--ink-2);
  font-family: inherit;
  font-size: var(--fz-body-s);
  cursor: pointer;
}

.type:hover {
  border-color: var(--accent);
  color: var(--accent);
}

.type.on {
  border-color: var(--accent);
  background: var(--accent-soft);
  color: var(--accent);
}

.pv-list input[type='checkbox'] {
  width: 14px;
  height: 14px;
  flex: 0 0 auto;
  margin: 0;
  accent-color: var(--accent);
}

textarea {
  resize: vertical;
  line-height: 1.6;
}

.row2 {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: var(--sp-3);
}

.hint {
  font-size: var(--fz-caption);
  color: var(--ink-3);
  margin: 0 0 var(--sp-3);
}

.job {
  margin-top: var(--sp-4);
  padding-top: var(--sp-3);
  border-top: 1px dashed var(--line-2);
}

.acts-line {
  display: flex;
  gap: var(--sp-2);
  flex-wrap: wrap;
  align-items: center;
}

.pv {
  margin-top: var(--sp-3);
  border: 1px solid var(--line-2);
  border-radius: var(--r-6);
  overflow: hidden;
}

.pv-head {
  display: flex;
  align-items: center;
  gap: var(--sp-3);
  padding: 6px 10px;
  background: var(--surface-2);
  font-size: var(--fz-caption);
  color: var(--ink-3);
}

.pv-title {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.pv-list {
  margin: 0;
  padding: 6px 10px 8px;
  list-style: none;
  max-height: 190px;
  overflow-y: auto;
}

.pv-list li label {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  padding: 3px 0;
  font-size: var(--fz-caption);
  color: var(--ink-2);
  cursor: pointer;
}

.pv-name {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.pv-size {
  color: var(--ink-3);
  white-space: nowrap;
}

.j-bar {
  height: 4px;
  background: var(--line-2);
  border-radius: 2px;
  overflow: hidden;
}

.j-bar i {
  display: block;
  height: 100%;
  background: var(--accent);
  transition: width 300ms ease;
}

.j-status {
  font-size: var(--fz-body-s);
  color: var(--ink-2);
  margin: var(--sp-2) 0 0;
  line-height: 1.7;
}

.j-files {
  margin: var(--sp-2) 0 0;
  padding-left: var(--sp-4);
  font-size: var(--fz-caption);
  color: var(--ink-3);
  line-height: 1.9;
}

.how {
  margin: 0 0 var(--sp-3);
  font-size: var(--fz-caption);
  color: var(--ink-3);
}

.how summary {
  cursor: pointer;
}

.how ol {
  margin: var(--sp-2) 0 0;
  padding-left: var(--sp-4);
  line-height: 1.9;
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
  color: var(--ink);
}

.link.danger:hover {
  color: var(--warn);
}
</style>
