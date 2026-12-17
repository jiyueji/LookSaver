<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import AppButton from '../components/AppButton.vue'
import DirPicker from '../components/DirPicker.vue'
import {
  deleteJob,
  downloadExport,
  fetchJobs,
  listDrives,
  retryJob,
  uploadExport,
  type DriveAccount,
  type JobRow
} from '../api/client'
import { driveLabel } from '../utils/shareLink'
import { confirm } from '../lib/confirm'

const router = useRouter()
const items = ref<JobRow[]>([])
const loading = ref(true)
const error = ref('')
const notice = ref('')
const busyId = ref<number | null>(null)
const filter = ref<'all' | 'running' | 'done' | 'failed'>('all')
const openTitles = ref<number[]>([])

// 「存网盘」的小面板：只展开一行，不弹全局对话框——任务中心本来就是逐条处理的地方
const drives = ref<DriveAccount[]>([])
const uploadFor = ref<number | null>(null)
const uploadDrive = ref(0)
const uploadDir = ref('LookSaver')
const uploading = ref(false)
// 「没绑网盘」是这一行的事，不是整页的错误：不能把任务列表整个换掉
const uploadErr = ref('')

let timer: number | undefined

const counts = computed(() => {
  const c = { all: items.value.length, running: 0, done: 0, failed: 0 }
  for (const j of items.value) {
    if (j.status === 'done') c.done++
    else if (j.status === 'failed') c.failed++
    else c.running++
  }
  return c
})

const shown = computed(() => {
  if (filter.value === 'all') return items.value
  if (filter.value === 'running') {
    return items.value.filter((j) => j.status === 'queued' || j.status === 'running')
  }
  return items.value.filter((j) => j.status === filter.value)
})

const hasRunning = computed(() => items.value.some((j) => j.status === 'queued' || j.status === 'running'))

async function load(silent = false) {
  if (!silent) loading.value = true
  try {
    const r = await fetchJobs(50)
    items.value = r.items || []
    // 轮询不清错误：刚报出来的「上传失败：Cookie 已失效」不该被下一轮静默刷新抹掉
    if (!silent) error.value = ''
  } catch (e: any) {
    error.value = e?.message || '任务读取失败'
  } finally {
    loading.value = false
  }
  // 有任务在跑才 2 秒一拉，全跑完就停：轮询本身也是要占一个并发位的
  if (hasRunning.value) {
    if (!timer) timer = window.setInterval(() => void load(true), 2000)
  } else if (timer) {
    window.clearInterval(timer)
    timer = undefined
  }
}

async function remove(j: JobRow) {
  if (j.status === 'running' || j.status === 'queued') {
    error.value = '任务还在跑，先等它结束再删'
    return
  }
  // 删除会把服务器上导出的文件一起删掉，这是不可恢复的，必须问一次。
  // 已经下载到本地或转存进网盘的文件不受影响。
  const hasFile = !!(j.fileName || j.format)
  const ok = await confirm({
    title: `删除任务 #${j.jobId}？`,
    message: hasFile
      ? `服务器上这份「${j.fileName || '导出文件'}」会一并删除（已下载到本地/已转存网盘的不受影响）。`
      : '删除后这条记录不再保留。',
    okText: '删除',
    danger: true
  })
  if (!ok) return
  busyId.value = j.jobId
  notice.value = ''
  try {
    await deleteJob(j.jobId)
    items.value = items.value.filter((x) => x.jobId !== j.jobId)
    notice.value = `已删除任务 #${j.jobId}${hasFile ? ' 及其文件' : ''}`
  } catch (e: any) {
    error.value = e?.message || '删除失败'
  } finally {
    busyId.value = null
  }
}

// again 交给后端按 payload 重建同类任务：导出、转存都能重试，
// 上传任务后端会回 400 并说明去导出任务那一行点「存网盘」。
async function again(j: JobRow) {
  busyId.value = j.jobId
  error.value = ''
  notice.value = ''
  try {
    const r = await retryJob(j.jobId)
    const label =
    j.type === 'transfer' ? '转存' : j.type === 'upload' ? '上传' : j.type === 'mediadl' ? '下载' : '导出'
    notice.value = `已重新发起${label} #${r.jobId}`
    await load(true)
  } catch (e: any) {
    error.value = e?.message || `重新发起失败`
  } finally {
    busyId.value = null
  }
}

function save(j: JobRow) {
  const name = j.fileName || `job_${j.jobId}.${j.format || 'txt'}`
  if (j.type === 'mediadl') {
    // 影音文件动辄几百兆，不能先读成 blob 再存：走签名地址让浏览器自己流式下载
    if (!j.downloadUrl) return
    const a = document.createElement('a')
    a.href = j.downloadUrl
    a.download = name
    document.body.appendChild(a)
    a.click()
    a.remove()
  } else {
    void downloadExport(j.jobId, name)
  }
  notice.value = `已开始下载「${name}」。`
}

// openUpload 先拉一次网盘账号。账号不可用时**也把面板展开**：
// 点了按钮就跳去别的页面，会让人以为自己点错了；留在原地说明原因、给一个「去绑定」的入口，
// 才叫「按钮有反应」。
async function openUpload(j: JobRow) {
  error.value = ''
  notice.value = ''
  uploadErr.value = ''
  uploadDir.value = j.toDir || ''
  uploadFor.value = j.jobId
  try {
    drives.value = (await listDrives()).items || []
  } catch (e: any) {
    uploadErr.value = e?.message || '网盘账号读取失败'
    uploadDrive.value = 0
    return
  }
  // 不把 expired 的账号从下拉里藏掉：后端上传前会自愈式复核一次 Cookie，
  // 多数「过期」只是本机判断过头。藏了账号，用户会以为自己没绑过。
  uploadDrive.value = drives.value.length ? drives.value[0].id : 0
}

async function submitUpload(j: JobRow) {
  if (!uploadDrive.value) return
  uploading.value = true
  notice.value = ''
  try {
    const r = await uploadExport(j.jobId, uploadDrive.value, uploadDir.value)
    notice.value = `已开始上传「${r.fileName}」（${size(r.fileSize)}）→ ${r.dir || '网盘主目录'}，进度在下面这条任务里`
    uploadFor.value = null
    await load(true)
    // 上传是后台任务，但「一开始就失败」（Cookie 失效之类）不该拖到用户下次刷新才发现：
    // 跟一次，5 秒内没结果就交给列表自己轮询。
    void watchUpload(r.jobId)
  } catch (e: any) {
    error.value = e?.message || '上传发起失败'
  } finally {
    uploading.value = false
  }
}

async function watchUpload(jobId: number) {
  await new Promise((r) => setTimeout(r, 2500))
  try {
    const list = await fetchJobs(50)
    const row = (list.items || []).find((x) => x.jobId === jobId)
    if (!row) return
    items.value = list.items
    if (row.status === 'failed') {
      notice.value = ''
      error.value = `「${row.title || row.fileName || '导出件'}」上传失败：${row.error || '未知原因'}`
    }
  } catch {
    // 列表本身有轮询，这里失败不影响什么
  }
}

function toggleTitles(jobId: number) {
  openTitles.value = openTitles.value.includes(jobId)
    ? openTitles.value.filter((x) => x !== jobId)
    : [...openTitles.value, jobId]
}

function size(n?: number) {
  if (!n) return '—'
  if (n < 1024) return `${n} B`
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(0)} KB`
  return `${(n / 1024 / 1024).toFixed(1)} MB`
}

function when(ts?: number) {
  if (!ts) return ''
  const d = new Date(ts * 1000)
  const pad = (v: number) => String(v).padStart(2, '0')
  return `${d.getMonth() + 1}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`
}

/** 任务行没有名字时的兜底：按类型说清楚「这是什么任务」，别一律写成「已删除的书」 */
function fallbackTitle(j: JobRow) {
  if (j.type === 'transfer') return '（未命名分享）'
  if (j.type === 'upload') return '（导出件上传）'
  if (j.type === 'mediadl') return '（影音下载）'
  return '（已删除的书）'
}

/** 网盘侧的错误（Cookie 失效之类）得用户自己去「网盘」页处理，给个直达入口 */
function needsRebind(j: JobRow) {
  return j.status === 'failed' && /cookie|失效|登录|授权|限流/i.test(j.error || '')
}

/**
 * 早期失败记录把上游的整段 XML 存进了 error，直接展示是一屏标签。
 * 这里就地提炼成「Code（Message 首句）」，新任务本来就只有一句人话，命中不到就原样返回。
 */
function prettyError(s: string) {
  const code = /<Code>([^<]+)<\/Code>/i.exec(s)
  if (!code) return s
  const msg = /<Message>([^<]+)<\/Message>/i.exec(s)?.[1] ?? ''
  const brief = msg.split(/\.\s*(Check|Please)/)[0].trim()
  return `夸克拒绝了这次请求：${code[1]}${brief ? `（${brief}）` : ''}`
}

function statusText(j: JobRow) {
  if (j.status === 'done') return j.type === 'upload' && j.quick ? '已秒传' : '已完成'
  if (j.status === 'failed') return '失败'
  if (j.status === 'running') {
    if (j.type === 'upload') return `上传中 ${j.progress}%`
    if (j.type === 'transfer') return `转存中 ${j.progress}%`
    if (j.type === 'mediadl') return `下载中 ${j.progress}%`
    return `导出中 ${j.progress}%`
  }
  return '排队中'
}

onMounted(() => void load())
onBeforeUnmount(() => {
  if (timer) window.clearInterval(timer)
})
</script>

<template>
  <section class="head">
    <div>
      <h1>任务中心</h1>
      <p class="muted">
        后台抓章、拼文件，关掉页面不中断。
      </p>
    </div>
    <AppButton size="sm" :disabled="loading" @click="load()">刷新</AppButton>
  </section>

  <div class="tabs">
    <button
      v-for="t in (['all', 'running', 'done', 'failed'] as const)"
      :key="t"
      class="tab"
      :class="{ on: filter === t }"
      type="button"
      @click="filter = t"
    >
      {{ { all: '全部', running: '进行中', done: '已完成', failed: '失败' }[t] }}
      <span class="num">{{ counts[t] }}</span>
    </button>
  </div>

  <p v-if="notice" class="notice">{{ notice }}</p>

  <section v-if="error" class="state">
    <p>{{ error }}</p>
    <AppButton size="sm" @click="load()">重试</AppButton>
  </section>

  <section v-else-if="loading" class="list">
    <div v-for="i in 3" :key="i" class="row sk" />
  </section>

  <section v-else-if="!shown.length" class="state empty">
    <h2>{{ filter === 'all' ? '还没有任务' : '这个分类下暂时没有任务' }}</h2>
    <p>在阅读页点「导出」，选 TXT 或 EPUB，任务就会出现在这里。</p>
    <AppButton size="sm" @click="router.push('/')">去找书</AppButton>
  </section>

  <section v-else class="list">
    <article v-for="j in shown" :key="j.jobId" class="row">
      <div class="line1">
        <h3 class="title">
          {{ j.title || j.shareTitle || (j.names && j.names[0]) || j.fileName || fallbackTitle(j) }}
          <span class="fmt">{{
            j.type === 'transfer'
              ? '转存'
              : j.type === 'upload'
                ? '上传'
                : j.type === 'mediadl'
                  ? '影音'
                  : (j.format || '').toUpperCase()
          }}</span>
        </h3>
        <span class="st" :class="j.status">{{ statusText(j) }}</span>
      </div>

      <div class="bar" v-if="j.status === 'running' || j.status === 'queued'">
        <i :style="{ width: Math.max(4, j.progress) + '%' }" />
      </div>

      <p v-if="j.type === 'transfer' || j.type === 'upload'" class="stats">
        <span>网盘 <b>{{ j.driveType || 'quark' }}</b></span>
        <span>文件 <b class="num">{{ j.files || 0 }}</b></span>
        <span v-if="j.toDir">目录 <b>{{ j.toDir }}</b></span>
        <span v-if="j.fileSize">大小 <b class="num">{{ size(j.fileSize) }}</b></span>
        <span v-if="j.quick" class="hot">秒传（没真的上传字节）</span>
        <span v-if="j.elapsedMs">耗时 <b class="num">{{ (j.elapsedMs / 1000).toFixed(1) }}s</b></span>
      </p>

      <p v-else-if="j.type === 'mediadl'" class="stats">
        <span>类型 <b>影音</b></span>
        <span v-if="j.fileSize">文件 <b class="num">{{ size(j.fileSize) }}</b></span>
        <span v-if="j.elapsedMs">耗时 <b class="num">{{ (j.elapsedMs / 1000).toFixed(1) }}s</b></span>
        <span v-if="j.status === 'done'">可下载到本机</span>
      </p>

      <p v-else class="stats">
        <span>共 <b class="num">{{ j.chapters || 0 }}</b> 章</span>
        <span>写入 <b class="num">{{ j.written || 0 }}</b></span>
        <span :class="{ hot: j.stitched > 0 }">缝合 <b class="num">{{ j.stitched || 0 }}</b></span>
        <span :class="{ warn: j.remaining > 0 }">仍缺 <b class="num">{{ j.remaining || 0 }}</b></span>
        <span v-if="j.elapsedMs">耗时 <b class="num">{{ (j.elapsedMs / 1000).toFixed(1) }}s</b></span>
        <span v-if="j.fileSize">文件 <b class="num">{{ size(j.fileSize) }}</b></span>
      </p>

      <!-- 「下载到哪」是真实的困惑：搜索页那个按钮只是下单，文件先落在服务器上。
           把服务器上的位置明写出来，别让人去浏览器的下载记录里白找。 -->
      <p v-if="(j.type === 'export' || j.type === 'mediadl') && j.status === 'done' && j.fileName" class="where">
        <span class="wname">{{ j.fileName }}</span>
        <span class="wsub">已存在服务器，7 天内可下载</span>
      </p>

      <p v-if="j.error" class="err" :title="prettyError(j.error)">
        <span class="etext">{{ prettyError(j.error) }}</span>
        <button v-if="needsRebind(j)" class="link" type="button" @click="router.push('/drives')">
          去重新绑定网盘账号
        </button>
      </p>

      <!-- 文件被 GC 清掉后任务状态还是 done、downloadUrl 也没有了：
           以前这里什么都不显示，用户只看到「已完成」却没有任何按钮，不知道发生了什么 -->
      <p v-if="(j.type === 'export' || j.type === 'mediadl') && j.status === 'done' && !j.downloadUrl" class="gone">
        服务器只保留 7 天内、最多 2GB 的下载文件，这份已被清理。
      </p>

      <div v-if="j.failedTitles && j.failedTitles.length" class="missing">
        <button class="link" type="button" @click="toggleTitles(j.jobId)">
          {{
            openTitles.includes(j.jobId)
              ? j.type === 'mediadl' ? '收起缺集清单' : '收起缺章清单'
              : j.type === 'mediadl'
                ? `有 ${j.failedTitles.length} 集没下下来`
                : `看看缺了哪 ${j.failedTitles.length} 章`
          }}
        </button>
        <ul v-if="openTitles.includes(j.jobId)">
          <li v-for="(t, i) in j.failedTitles" :key="i">{{ t }}</li>
        </ul>
      </div>

      <div class="acts">
        <span class="ts">{{ when(j.createdAt) }}<template v-if="j.finishedAt"> → {{ when(j.finishedAt) }}</template></span>
        <div class="btns">
          <AppButton v-if="j.status === 'done' && j.downloadUrl" size="sm" variant="primary" @click="save(j)">
            下载到本机
          </AppButton>
          <AppButton
            v-if="j.type === 'export' && j.status === 'done' && j.downloadUrl"
            size="sm"
            @click="openUpload(j)"
          >
            存网盘
          </AppButton>
          <AppButton
            v-if="j.status === 'done' || j.status === 'failed'"
            size="sm"
            :disabled="busyId === j.jobId"
            @click="again(j)"
          >
            {{
              j.type === 'transfer' ? '再转存一次' : j.type === 'upload' ? '再上传一次' : j.type === 'mediadl' ? '再下一集' : '再导一次'
            }}
          </AppButton>
          <button
            v-if="j.status === 'done' || j.status === 'failed'"
            class="link danger"
            type="button"
            :disabled="busyId === j.jobId"
            @click="remove(j)"
          >
            {{ busyId === j.jobId ? '删除中…' : '删除' }}
          </button>
        </div>
      </div>

      <!-- 只展开当前这一行的上传面板：任务中心里通常一次只处理一本书 -->
      <div v-if="uploadFor === j.jobId" class="panel">
        <p v-if="uploadErr" class="err">{{ uploadErr }}</p>
        <p v-else-if="!drives.length" class="hint">
          还没有绑定网盘账号。先去「网盘」页绑一个，回来再点「存网盘」。
        </p>
        <label v-if="drives.length" class="fld">
          <span>网盘</span>
          <select v-model.number="uploadDrive">
            <option v-for="d in drives" :key="d.id" :value="d.id">
              {{ d.nickname ? `${d.nickname}（${driveLabel(d.type)}）` : driveLabel(d.type) }}{{ d.status === 'expired' ? ' · Cookie 待复核' : '' }}
            </option>
          </select>
        </label>
        <template v-if="drives.length">
          <div class="fld-col">
            <span>目录</span>
            <DirPicker
              v-model="uploadDir"
              :drive-id="uploadDrive || 0"
              hint="留空 = 网盘主目录；点「选择」浏览文件夹。"
            />
          </div>
          <p class="hint">
            目录不存在会自动建；同名文件可能被覆盖或拒绝，取决于账号策略。
          </p>
        </template>
        <div class="panel-acts">
          <AppButton
            v-if="drives.length"
            size="sm"
            variant="primary"
            :disabled="uploading || !uploadDrive"
            @click="submitUpload(j)"
          >
            {{ uploading ? '提交中…' : '开始上传' }}
          </AppButton>
          <button v-if="!uploadDrive" class="link bind" type="button" @click="router.push('/drives')">
            去绑定网盘账号
          </button>
          <button class="link" type="button" @click="uploadFor = null">取消</button>
        </div>
      </div>
    </article>
  </section>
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
  max-width: 62ch;
  line-height: 1.7;
}

.tabs {
  display: flex;
  gap: var(--sp-2);
  margin-bottom: var(--sp-5);
  border-bottom: 1px solid var(--line);
}

.tab {
  border: 0;
  background: transparent;
  color: var(--ink-3);
  font-size: var(--fz-body-s);
  padding: var(--sp-2) var(--sp-3);
  cursor: pointer;
  border-bottom: 2px solid transparent;
  display: inline-flex;
  align-items: center;
  gap: 6px;
}

.tab.on {
  color: var(--ink);
  border-bottom-color: var(--accent);
}

.tab .num {
  font-size: 11px;
  color: var(--ink-3);
  background: var(--surface-2);
  border-radius: 10px;
  padding: 0 6px;
}

.notice {
  margin: 0 0 var(--sp-4);
  font-size: var(--fz-body-s);
  color: var(--accent);
}

.list {
  display: flex;
  flex-direction: column;
  gap: var(--sp-3);
}

.row {
  padding: var(--sp-4);
  background: var(--surface);
  border: 1px solid var(--line);
  border-radius: var(--r-8);
}

.row.sk {
  height: 108px;
  background: var(--surface-2);
  border-style: dashed;
}

.line1 {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--sp-3);
}

.title {
  font-family: var(--font-serif);
  font-size: var(--fz-h3);
  margin: 0;
  display: flex;
  align-items: baseline;
  gap: var(--sp-2);
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.fmt {
  font-family: var(--font-mono, monospace);
  font-size: 10px;
  letter-spacing: 0.06em;
  color: var(--ink-3);
  border: 1px solid var(--line-2);
  border-radius: 3px;
  padding: 1px 4px;
}

.st {
  font-size: var(--fz-caption);
  color: var(--ink-3);
  white-space: nowrap;
}

.st.done {
  color: var(--accent);
}

.st.failed {
  color: var(--warn);
}

.bar {
  height: 3px;
  background: var(--line-2);
  border-radius: 2px;
  overflow: hidden;
  margin: var(--sp-3) 0 0;
}

.bar i {
  display: block;
  height: 100%;
  background: var(--accent);
  transition: width 260ms ease;
}

.stats {
  display: flex;
  flex-wrap: wrap;
  gap: var(--sp-4);
  margin: var(--sp-3) 0 0;
  font-size: var(--fz-caption);
  color: var(--ink-3);
}

/* 文件落点：文件名醒目、路径用等宽字体，整行不抢主按钮的注意力 */
.where {
  display: flex;
  flex-wrap: wrap;
  align-items: baseline;
  gap: var(--sp-3);
  margin: var(--sp-2) 0 0;
  padding: 7px 10px;
  border: 1px solid var(--line-2);
  border-radius: var(--r-6);
  background: var(--surface-2);
  font-size: var(--fz-caption);
  color: var(--ink-3);
  line-height: 1.7;
}

.where .wname {
  color: var(--ink);
  font-weight: 600;
}

.where code {
  font-size: 12px;
  color: var(--ink-2);
  background: var(--surface);
  border: 1px solid var(--line);
  border-radius: 4px;
  padding: 1px 5px;
}

.stats b {
  color: var(--ink-2);
  font-weight: 500;
}

.stats .hot b {
  color: var(--accent);
}

.stats .warn b {
  color: var(--warn);
}

.err {
  margin: var(--sp-2) 0 0;
  font-size: var(--fz-caption);
  color: var(--warn);
}

/* 文件被清理不是错误，只是提示：灰字，别染成红的 */
.gone {
  margin: var(--sp-2) 0 0;
  font-size: var(--fz-caption);
  color: var(--ink-3);
}

/* 老任务里存着上游的整段 XML（早期把原文直接塞进 error），最多露三行，
   全文留在 title 里悬停可看，别让一条失败记录占掉半屏。 */
.etext {
  display: -webkit-box;
  -webkit-line-clamp: 3;
  -webkit-box-orient: vertical;
  overflow: hidden;
  word-break: break-all;
}

.missing {
  margin-top: var(--sp-2);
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

/* 「去绑定」和「取消」原来贴在一起像一句话 */
.link.bind {
  margin-right: var(--sp-3);
}

.link.danger:hover {
  color: var(--warn);
}

.missing ul {
  margin: var(--sp-2) 0 0;
  padding-left: var(--sp-4);
  font-size: var(--fz-caption);
  color: var(--ink-2);
  line-height: 1.9;
}

.acts {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--sp-3);
  margin-top: var(--sp-3);
  padding-top: var(--sp-3);
  border-top: 1px dashed var(--line-2);
}

.ts {
  font-size: var(--fz-caption);
  color: var(--ink-3);
}

.btns {
  display: flex;
  align-items: center;
  gap: var(--sp-3);
}

.state {
  padding: var(--sp-10) 0;
  color: var(--ink-2);
}

.state h2 {
  font-family: var(--font-serif);
  color: var(--ink);
  font-size: var(--fz-h2);
  margin: 0 0 var(--sp-2);
}

.state p {
  font-size: var(--fz-body-s);
  margin: 0 0 var(--sp-3);
}

.panel {
  margin-top: var(--sp-3);
  padding: var(--sp-3);
  background: var(--surface-2);
  border: 1px solid var(--line-2);
  border-radius: var(--r-8);
  display: flex;
  flex-direction: column;
  gap: var(--sp-3);
}

.fld {
  display: flex;
  align-items: center;
  gap: var(--sp-3);
  font-size: var(--fz-caption);
  color: var(--ink-3);
}

.fld > span {
  width: 3.2em;
  flex: none;
}

/* 纵排一组：上面标签、下面目录选择器（选择器展开是两行，横排会把标签挤歪） */
.fld-col {
  display: flex;
  flex-direction: column;
  gap: 5px;
  font-size: var(--fz-caption);
  color: var(--ink-3);
}

.fld-col > span {
  padding-left: 1px;
}

.fld select,
.fld input {
  flex: 1;
  min-width: 0;
  padding: 6px 10px;
  font-size: var(--fz-body-s);
  color: var(--ink);
  background: var(--surface);
  border: 1px solid var(--line-2);
  border-radius: var(--r-6);
}

.fld input:focus,
.fld select:focus {
  outline: none;
  border-color: var(--accent);
}

.hint {
  margin: 0;
  font-size: var(--fz-caption);
  color: var(--ink-3);
  line-height: 1.7;
}

.panel-acts {
  display: flex;
  align-items: center;
  gap: var(--sp-3);
}
</style>
