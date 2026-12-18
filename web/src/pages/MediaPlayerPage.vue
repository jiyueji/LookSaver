<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import AppButton from '../components/AppButton.vue'
import PlayerStage from '../components/PlayerStage.vue'
import EpisodePicker from '../components/EpisodePicker.vue'
import { mediaDetail, playInfo, imgUrl, saveResume, fetchResume, fetchSkip, saveSkip, type MediaItem, type PlayInfo, type SkipMarks } from '../api/client'
import { toastError, toastInfo, toastSuccess } from '../lib/toast'
import { userKey } from '../lib/userKey'

const route = useRoute()
const router = useRouter()

const item = ref<MediaItem | null>(null)
const info = ref<PlayInfo | null>(null)
const stageRef = ref<any>(null)
const error = ref('')
const loading = ref(true)

/** 播放器元素由 PlayerStage 持有，这里统一取 */
function video(): HTMLVideoElement | null {
  return stageRef.value?.videoRef ?? null
}

const e = computed(() => Number(route.query.e ?? 0) || 0)
const ep = computed(() => Number(route.query.ep ?? 1) || 1)

const edition = computed(() => item.value?.editions?.[e.value] ?? null)
const episodes = computed(() => edition.value?.episodes ?? [])
const stageMode = computed(() => (info.value?.mode === 'file' ? 'file' : 'hls') as 'hls' | 'file')
/** 右侧面板：选集 / 线路两个 tab，避免两块竖着堆成长条 */
const tab = ref<'eps' | 'lines'>('eps')

/** 本机进度是按「账号 + 片子」存的：换个人登录不该接着别人的位置播 */
const progKey = computed(() => userKey(`looksaver.playProgress.${route.params.id}`))

/** 上次上报的时间戳：每 10 秒最多打一次接口，别把播放变成心跳轰炸 */
let lastReport = 0

/** 本地存一份（离线 / 未登录时也有用），同时上报服务端（换设备能接着看） */
function saveProgress(seconds: number) {
  const t = Math.round(seconds)
  try {
    localStorage.setItem(progKey.value, JSON.stringify({ e: e.value, ep: ep.value, t }))
  } catch {
    /* 隐私模式下写不了，不影响播放 */
  }
  const now = Date.now()
  if (now - lastReport < 10000) return
  lastReport = now
  const dur = video()?.duration
  void saveResume({
    mediaId: String(route.params.id),
    edition: e.value,
    episode: ep.value,
    seconds: t,
    duration: Number.isFinite(dur) ? Math.round(dur as number) : 0
  }).catch(() => {
    /* 进度上报失败不影响播放，静默跳过 */
  })
}

/** 暂停 / 播完时立刻补报一次，不等 10 秒节流 */
function flushProgress() {
  lastReport = 0
  const el = video()
  if (el) saveProgress(el.currentTime)
}

/** 打开时问服务端：上次看到第几集、第几秒 */
async function serverResume(): Promise<{ ep: number; t: number } | null> {
  try {
    const r = await fetchResume(String(route.params.id))
    if (r.watched && r.seconds > 5) return { ep: r.episode || 1, t: r.seconds }
  } catch {
    /* 没登录 / 网络断了：当作没有 */
  }
  return null
}

function readProgress() {
  try {
    const raw = localStorage.getItem(progKey.value)
    if (!raw) return null
    const v = JSON.parse(raw)
    if (v?.e === e.value && v?.ep === ep.value && typeof v.t === 'number') return v.t
  } catch {
    /* ignore */
  }
  return null
}

/** 起播位置：metadata 一到就跳，之前先记着 */
const pendingResume = ref<number | null>(null)

/** 换集竞态守卫：快速连点「下一集 / 换线路」时两个 load 并发，
 *  先发出的慢响应后回来会把 info 覆盖成旧集地址、播错集。
 *  只有最新一次 load 才允许写状态，过期的那次静默作废。 */
let loadSeq = 0

async function load() {
  const seq = ++loadSeq
  loading.value = true
  error.value = ''
  outroFired = false
  pendingResume.value = null
  try {
    const [it, pi, srv] = await Promise.all([
      mediaDetail(String(route.params.id)),
      playInfo(String(route.params.id), e.value, ep.value),
      serverResume(),
      loadSkip()
    ])
    if (seq !== loadSeq) return

    // 起播位置，三级：地址栏 ?t=（影库点「继续看」）＞ 服务端进度（本集对得上才跳）
    // ＞ 本机旧数据。服务端那份是跨设备的关键，所以排在 localStorage 前面。
    const fromQuery = Number(route.query.t ?? 0)
    let resume: number | null = null
    if (fromQuery > 5) resume = fromQuery
    else if (srv && srv.ep === ep.value) resume = srv.t
    else resume = readProgress()

    // 上次看到片头里（比如 30 秒）也直接推到片头之后，不然每次都要手动拖
    let target = resume ?? 0
    if (target > 0 && target <= 5 + seedSkip) target = Math.max(target, seedSkip)
    else if (target === 0 && seedSkip > 0) target = seedSkip
    pendingResume.value = target > 1 ? target : null

    item.value = it
    info.value = pi
    await nextTick()
    if (seq !== loadSeq) return
    const el = video()
    if (el) el.playbackRate = rate.value
  } catch (err: any) {
    if (seq !== loadSeq) return
    error.value = err?.message || '播放失败'
    toastError(error.value)
  } finally {
    if (seq === loadSeq) loading.value = false
  }
}

/** PlayerStage 报「元数据到了」：这时候设倍速、跳到上次位置才有效 */
function onReady() {
  const el = video()
  if (!el) return
  el.playbackRate = rate.value
  const t = pendingResume.value
  if (t && t > 1) el.currentTime = t
  pendingResume.value = null
}

function onFatal(msg: string) {
  error.value = msg
}

/** 换集：只改 ep，线路不动 */
function goEp(next: number) {
  if (next < 1 || next > episodes.value.length) return
  router.replace({ name: 'play', params: { id: String(route.params.id) }, query: { e: String(e.value), ep: String(next) } })
}

/**
 * 换源：集数不变、进度也带走。
 * 采集站的线路常常缺集或者第 5 集是坏的，用户不想从第 1 集重看，
 * 所以把当前秒数塞进 ?t=，新线路起播直接落到同一位置。
 */
function switchEdition(idx: number) {
  if (idx === e.value) return
  const t = Math.round(video()?.currentTime ?? 0)
  const query: Record<string, string> = { e: String(idx), ep: String(ep.value) }
  if (t > 5) query.t = String(t)
  router.replace({ name: 'play', params: { id: String(route.params.id) }, query })
}

/* ---------- 片头 / 片尾跳过 ---------- */

const skip = ref<SkipMarks>({ intro: 0, outro: 0 })
/** 用户正在编辑的草稿，避免一改输入就写库 */
const skipDraft = ref<SkipMarks>({ intro: 0, outro: 0 })
const skipBusy = ref(false)
const skipOpen = ref(false)

async function loadSkip() {
  try {
    const s = await fetchSkip(String(route.params.id))
    skip.value = { intro: s.intro || 0, outro: s.outro || 0 }
    skipDraft.value = { ...skip.value }
    seedSkip = skip.value.intro
  } catch {
    /* 没登录 / 没入库：当作不跳 */
  }
}

async function persistSkip(next: SkipMarks) {
  skipBusy.value = true
  try {
    const r = await saveSkip(String(route.params.id), next.intro | 0, next.outro | 0)
    skip.value = { intro: next.intro | 0, outro: next.outro | 0 }
    skipDraft.value = { ...skip.value }
    seedSkip = skip.value.intro
    if (!r.stored) toastInfo('这部片子还没入库，设置只在这次播放里生效')
    else toastSuccess('已保存')
  } catch (e: any) {
    toastError(e?.message || '保存失败')
  } finally {
    skipBusy.value = false
  }
}

/** 播到第几秒——用它当片头长度最省事，不用自己数 */
function useCurrentAsIntro() {
  const t = Math.round(video()?.currentTime ?? 0)
  if (t <= 1) {
    toastInfo('先播到正片开始的位置，再点这个按钮')
    return
  }
  skipDraft.value = { ...skipDraft.value, intro: t }
}

/** 起播时按片头设置跳一次，每集只跳一次 */
let seedSkip = 0
let outroFired = false

/** 片尾：剩不到 N 秒就直接进下一集（连播开关关着就不动） */
function checkOutro() {
  const el = video()
  if (!el || outroFired || !skip.value.outro) return
  const dur = el.duration
  if (!Number.isFinite(dur) || dur <= 0) return
  if (dur - el.currentTime > skip.value.outro) return
  outroFired = true
  flushProgress()
  if (autoNext.value && ep.value < episodes.value.length) goEp(ep.value + 1)
}

function onTime() {
  const el = video()
  if (!el) return
  saveProgress(el.currentTime)
  checkOutro()
}

/* ---------- 倍速 / 连播 / 快捷键 ---------- */

const RATE_KEY = 'looksaver.playRate'
const AUTO_KEY = 'looksaver.autoplayNext'

const rates = [0.75, 1, 1.25, 1.5, 2]
const rate = ref(Number(localStorage.getItem(RATE_KEY) || 1) || 1)
/** 默认连播：追剧的人九成想接着看下一集 */
const autoNext = ref(localStorage.getItem(AUTO_KEY) !== '0')
/** 长按快进的提示条 */

function applyRate(v: number) {
  rate.value = v
  try {
    localStorage.setItem(RATE_KEY, String(v))
  } catch {
    /* 隐私模式写不了，本次会话照样生效 */
  }
  const el = video()
  if (el) el.playbackRate = v
}

function toggleAutoNext() {
  autoNext.value = !autoNext.value
  try {
    localStorage.setItem(AUTO_KEY, autoNext.value ? '1' : '0')
  } catch {
    /* ignore */
  }
}

function onEnded() {
  flushProgress()
  if (autoNext.value && ep.value < episodes.value.length) {
    goEp(ep.value + 1)
  }
}

function seekBy(delta: number) {
  const el = video()
  if (!el) return
  const dur = Number.isFinite(el.duration) ? el.duration : 0
  const next = Math.max(0, Math.min(dur || el.currentTime + delta, el.currentTime + delta))
  el.currentTime = next
}

function togglePlay() {
  const el = video()
  if (!el) return
  if (el.paused) void el.play().catch(() => {})
  else el.pause()
}

function toggleMute() {
  const el = video()
  if (el) el.muted = !el.muted
}

function toggleFullscreen() {
  const el = video()
  if (!el) return
  if (document.fullscreenElement) void document.exitFullscreen().catch(() => {})
  else void el.requestFullscreen?.().catch(() => {})
}

/** 输入框里敲空格不能触发播放暂停，先看看焦点在哪 */
function typingInField(t: EventTarget | null) {
  const el = t as HTMLElement | null
  if (!el) return false
  const tag = el.tagName
  return tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT' || el.isContentEditable
}

function onKey(ev: KeyboardEvent) {
  if (typingInField(ev.target)) return
  const k = ev.key
  if (k === ' ' || k === 'k' || k === 'K') {
    ev.preventDefault()
    togglePlay()
  } else if (k === 'ArrowLeft') {
    ev.preventDefault()
    seekBy(ev.shiftKey ? -30 : -5)
  } else if (k === 'ArrowRight') {
    ev.preventDefault()
    seekBy(ev.shiftKey ? 30 : 5)
  } else if (k === 'ArrowUp') {
    ev.preventDefault()
    const el = video()
    if (el) el.volume = Math.min(1, el.volume + 0.1)
  } else if (k === 'ArrowDown') {
    ev.preventDefault()
    const el = video()
    if (el) el.volume = Math.max(0, el.volume - 0.1)
  } else if (k === 'm' || k === 'M') {
    toggleMute()
  } else if (k === 'f' || k === 'F') {
    toggleFullscreen()
  } else if (k === 'n' || k === 'N') {
    onEnded()
  }
}

// 换片 / 换集 / 换线路都重新走一遍 load。放在最后注册：
// load 里会用到下面的倍速、跳过等状态，immediate 触发时它们必须已经初始化好。
watch(() => [route.params.id, route.query.e, route.query.ep], load, { immediate: true })

onMounted(() => {
  window.addEventListener('keydown', onKey)
})

onBeforeUnmount(() => {
  window.removeEventListener('keydown', onKey)
  // 退出前把最后的位置补报一次：10 秒节流可能刚好把结尾那次吞掉
  const t = video()?.currentTime ?? 0
  if (t > 5) {
    const dur = video()?.duration
    void saveResume({
      mediaId: String(route.params.id),
      edition: e.value,
      episode: ep.value,
      seconds: Math.round(t),
      duration: Number.isFinite(dur) ? Math.round(dur as number) : 0
    }).catch(() => {})
  }
})
</script>

<template>
  <div class="player-page">
    <div class="crumb">
      <RouterLink :to="`/media/${route.params.id}`">← 回到详情</RouterLink>
      <span class="sep">/</span>
      <span class="muted">{{ item?.title }}</span>
    </div>

    <div v-if="!item && !loading" class="gone">
      <p class="gone-t">这条作品已经不在缓存里了</p>
      <p class="gone-s">缓存已过期，回搜索页重新搜一次。</p>
      <AppButton size="sm" variant="primary" @click="router.push('/')">回搜索页重新找</AppButton>
    </div>

    <template v-else>
    <header class="hd">
      <div class="hd-main">
        <h1>
          {{ item?.title }}
          <span v-if="episodes.length" class="ep-tag num">第 {{ ep }} 集</span>
        </h1>
        <p class="meta">
          <span v-if="info?.provider">{{ info.provider }}</span>
          <span v-if="info?.quality" class="m">{{ info.quality }}</span>
          <span v-if="episodes.length" class="m num">{{ episodes.length }} 集</span>
          <span v-if="item?.editions?.length" class="m num">{{ item.editions.length }} 条线路</span>
        </p>
      </div>
      <RouterLink class="hd-link" :to="`/media/${route.params.id}`">作品详情 →</RouterLink>
    </header>

    <div class="theater">
      <div class="main">
        <PlayerStage
          ref="stageRef"
          :src="info?.url"
          :mode="stageMode"
          :poster="info?.poster ? imgUrl(info.poster) : undefined"
          :loading="loading"
          :intro-skip="skip.intro"
          :badge="episodes.length ? `第 ${ep} 集 / 共 ${episodes.length} 集` : ''"
          @time="onTime"
          @pause="flushProgress"
          @ended="onEnded"
          @ready="onReady"
          @fatal="onFatal"
        >
          <template #overlay>
            <div v-if="error" class="err-box">
              <p class="err-line">{{ error }}</p>
              <button
                v-if="(item?.editions?.length ?? 0) > 1"
                type="button"
                class="retry"
                @click="switchEdition((e + 1) % (item?.editions?.length || 1))"
              >
                换下一条线路
              </button>
            </div>
          </template>
        </PlayerStage>

        <div class="bar">
          <div class="grp">
            <span class="lb">倍速</span>
            <div class="segs">
              <button
                v-for="r in rates"
                :key="r"
                type="button"
                class="seg num"
                :class="{ on: rate === r }"
                @click="applyRate(r)"
              >
                {{ r }}×
              </button>
            </div>
          </div>
          <span class="vline" />
          <button type="button" class="toggle" :class="{ on: autoNext }" @click="toggleAutoNext">
            <i class="dot" />连播{{ autoNext ? '开' : '关' }}
          </button>
          <button type="button" class="toggle" :class="{ on: skipOpen }" @click="skipOpen = !skipOpen">
            <i class="dot" />片头片尾{{ skip.intro || skip.outro ? '已设' : '' }}
          </button>
          <span class="grow" />
          <details class="keys">
            <summary>快捷键</summary>
            <div class="keys-pop">
              空格 播放/暂停 · ←→ 前后 5 秒（按住 Shift 30 秒）· ↑↓ 音量 · M 静音 · F 全屏 · N 下一集
            </div>
          </details>
        </div>

        <div v-if="skipOpen" class="skipbar">
          <span class="sb-title">跳过片头片尾</span>
          <label class="sb-in">
            <span>片头</span>
            <input v-model.number="skipDraft.intro" type="number" min="0" max="900" step="1" />
            <span>秒</span>
          </label>
          <label class="sb-in">
            <span>片尾剩</span>
            <input v-model.number="skipDraft.outro" type="number" min="0" max="900" step="1" />
            <span>秒进下一集</span>
          </label>
          <button type="button" class="ghost" @click="useCurrentAsIntro">用当前时间当片头</button>
          <AppButton size="sm" :disabled="skipBusy" @click="persistSkip(skipDraft)">
            {{ skipBusy ? '保存中…' : '保存' }}
          </AppButton>
          <button type="button" class="ghost" @click="persistSkip({ intro: 0, outro: 0 })">清空</button>
          <span class="sb-now muted">
            现在：片头 {{ skip.intro }}s · 片尾 {{ skip.outro }}s
          </span>
        </div>
      </div>

      <aside class="side">
        <div class="tabs">
          <button type="button" class="tab" :class="{ on: tab === 'eps' }" @click="tab = 'eps'">
            选集<i class="num">{{ episodes.length }}</i>
          </button>
          <button type="button" class="tab" :class="{ on: tab === 'lines' }" @click="tab = 'lines'">
            线路<i class="num">{{ item?.editions?.length ?? 0 }}</i>
          </button>
        </div>

        <div class="side-body">
          <EpisodePicker
            v-if="tab === 'eps'"
            :items="episodes"
            :current="ep"
            :min="36"
            :hint="`正在看第 ${ep} 集`"
            @pick="goEp"
          />

          <div v-else class="lines">
            <button
              v-for="(ed, i) in item?.editions ?? []"
              :key="ed.id"
              type="button"
              class="line"
              :class="{ on: i === e }"
              @click="switchEdition(i)"
            >
              <span class="ln">{{ ed.provider }}</span>
              <span class="lq">{{ ed.quality }}</span>
            </button>
          </div>
        </div>

        <div class="side-foot">
          <AppButton size="sm" :disabled="ep <= 1" @click="goEp(ep - 1)">上一集</AppButton>
          <AppButton size="sm" variant="primary" :disabled="ep >= episodes.length" @click="goEp(ep + 1)">
            下一集
          </AppButton>
        </div>
      </aside>
    </div>
    </template>
  </div>
</template>

<style scoped>
.crumb {
  display: flex;
  gap: 8px;
  align-items: center;
  font-size: var(--fz-body-s);
  color: var(--ink-3);
  margin-bottom: var(--sp-3);
}

.crumb a:hover {
  color: var(--accent);
}

.crumb .sep {
  color: var(--line);
}

/* ---------- 标题行 ---------- */

.hd {
  display: flex;
  align-items: flex-end;
  justify-content: space-between;
  gap: var(--sp-4);
  flex-wrap: wrap;
  margin-bottom: var(--sp-4);
}

.hd h1 {
  display: flex;
  align-items: baseline;
  gap: 10px;
  margin: 0 0 6px;
  font-family: var(--font-serif);
  font-size: var(--fz-h2);
  font-weight: 600;
  line-height: 1.3;
}

.ep-tag {
  padding: 2px 9px;
  border-radius: 999px;
  background: var(--accent-soft);
  color: var(--accent);
  font-family: var(--font-sans);
  font-size: 11.5px;
  font-weight: 500;
  letter-spacing: 0.02em;
}

.meta {
  display: flex;
  align-items: center;
  gap: 14px;
  margin: 0;
  font-size: var(--fz-caption);
  color: var(--ink-3);
}

.meta .m {
  position: relative;
  padding-left: 14px;
}

.meta .m::before {
  content: '';
  position: absolute;
  left: 0;
  top: 50%;
  width: 3px;
  height: 3px;
  border-radius: 50%;
  background: currentColor;
  opacity: 0.5;
  transform: translateY(-50%);
}

.hd-acts {
  display: flex;
  gap: var(--sp-2);
}

.hd-link {
  flex: none;
  font-size: var(--fz-body-s);
  color: var(--ink-3);
  padding-bottom: 4px;
}

.hd-link:hover {
  color: var(--accent);
}

/* ---------- 主体 ---------- */

.theater {
  display: grid;
  grid-template-columns: minmax(0, 1fr) 300px;
  gap: var(--sp-5);
  align-items: stretch;
}

.main {
  min-width: 0;
}

.err-box {
  position: absolute;
  inset: 0;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 14px;
  padding: var(--sp-6);
  background: rgba(6, 9, 8, 0.72);
  backdrop-filter: blur(2px);
}

.err-line {
  margin: 0;
  text-align: center;
  color: #ffd9cb;
  font-size: var(--fz-body-s);
  line-height: 1.7;
}

.retry {
  padding: 7px 16px;
  border: 1px solid rgba(255, 255, 255, 0.28);
  border-radius: 999px;
  background: rgba(255, 255, 255, 0.1);
  color: #f2f6f3;
  font-size: var(--fz-caption);
  cursor: pointer;
  transition: background 0.15s ease;
}

.retry:hover {
  background: rgba(255, 255, 255, 0.2);
}

/* ---------- 工具条 ---------- */

.bar {
  display: flex;
  align-items: center;
  gap: var(--sp-3);
  flex-wrap: wrap;
  margin-top: var(--sp-3);
  padding: 10px 14px;
  border: 1px solid var(--line);
  border-radius: 12px;
  background: var(--surface);
  box-shadow: var(--shadow-sm);
}

.grp {
  display: flex;
  align-items: center;
  gap: 10px;
}

.lb {
  font-size: var(--fz-caption);
  color: var(--ink-3);
}

.segs {
  display: flex;
  padding: 2px;
  border-radius: 9px;
  background: var(--surface-2);
  box-shadow: inset 0 0 0 1px var(--line-2);
}

.seg {
  border: 0;
  background: transparent;
  color: var(--ink-2);
  font-size: 12px;
  padding: 4px 9px;
  border-radius: 7px;
  cursor: pointer;
  transition: background 0.14s ease, color 0.14s ease;
}

.seg:hover {
  color: var(--accent);
}

.seg.on {
  background: var(--surface);
  color: var(--accent);
  font-weight: 600;
  box-shadow: var(--shadow-sm);
}

.vline {
  width: 1px;
  height: 18px;
  background: var(--line);
}

.toggle {
  display: inline-flex;
  align-items: center;
  gap: 7px;
  padding: 5px 11px;
  border: 1px solid var(--line);
  border-radius: 999px;
  background: var(--surface);
  color: var(--ink-2);
  font-size: var(--fz-caption);
  cursor: pointer;
  transition: border-color 0.14s ease, color 0.14s ease, background 0.14s ease;
}

.toggle .dot {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: var(--ink-3);
  opacity: 0.5;
}

.toggle.on {
  border-color: var(--accent);
  background: var(--accent-soft);
  color: var(--accent);
}

.toggle.on .dot {
  background: var(--accent);
  opacity: 1;
}

.grow {
  flex: 1;
}

.keys {
  position: relative;
  font-size: var(--fz-caption);
  color: var(--ink-3);
}

.keys summary {
  cursor: pointer;
  list-style: none;
  padding: 4px 8px;
  border-radius: 7px;
}

.keys summary::-webkit-details-marker {
  display: none;
}

.keys summary:hover {
  background: var(--surface-2);
  color: var(--ink-2);
}

.keys-pop {
  position: absolute;
  right: 0;
  top: 30px;
  z-index: 5;
  width: 300px;
  padding: 10px 12px;
  border: 1px solid var(--line);
  border-radius: 10px;
  background: var(--surface);
  box-shadow: var(--shadow-md);
  color: var(--ink-2);
  line-height: 1.8;
}

/* ---------- 片头片尾 ---------- */

.skipbar {
  display: flex;
  align-items: center;
  gap: var(--sp-3);
  flex-wrap: wrap;
  margin-top: var(--sp-3);
  padding: 12px 14px;
  border: 1px solid var(--line);
  border-radius: 12px;
  background: var(--surface-2);
  font-size: var(--fz-body-s);
}

.sb-title {
  color: var(--ink-2);
  font-weight: 600;
}

.sb-in {
  display: flex;
  align-items: center;
  gap: 5px;
  color: var(--ink-2);
  font-size: var(--fz-caption);
}

.sb-in input {
  width: 62px;
  height: 28px;
  padding: 0 6px;
  border: 1px solid var(--line);
  border-radius: 7px;
  background: var(--surface);
  color: inherit;
  font: inherit;
  text-align: right;
}

.ghost {
  border: 1px solid var(--line);
  background: var(--surface);
  color: var(--ink-2);
  border-radius: 999px;
  padding: 4px 10px;
  font-size: var(--fz-caption);
  cursor: pointer;
}

.ghost:hover {
  border-color: var(--accent);
  color: var(--accent);
}

.sb-now {
  font-size: var(--fz-caption);
}

.src {
  margin: 10px 0 0;
  font-size: var(--fz-caption);
}

/* ---------- 侧栏 ---------- */

.side {
  position: sticky;
  top: calc(var(--nav-h) + 12px);
  display: flex;
  flex-direction: column;
  gap: 12px;
  padding: 14px;
  border: 1px solid var(--line);
  border-radius: 14px;
  background: var(--surface);
  box-shadow: var(--shadow-sm);
  height: 100%;
  max-height: calc(100vh - var(--nav-h) - 32px);
  overflow: hidden;
}

/* ---------- 选集 / 线路 切换 ---------- */

.tabs {
  display: flex;
  gap: 4px;
  padding: 3px;
  border-radius: 10px;
  background: var(--surface-2);
  box-shadow: inset 0 0 0 1px var(--line-2);
}

.tab {
  flex: 1;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 6px;
  height: 30px;
  border: 0;
  border-radius: 8px;
  background: transparent;
  color: var(--ink-2);
  font-size: var(--fz-body-s);
  cursor: pointer;
}

.tab i {
  font-style: normal;
  font-size: 11px;
  color: var(--ink-3);
}

.tab.on {
  background: var(--surface);
  color: var(--accent);
  font-weight: 600;
  box-shadow: var(--shadow-sm);
}

.tab.on i {
  color: var(--accent);
}

/* 面板内滚动：集数再多也只滚这一块，整页不会被拉长 */
.side-body {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  overflow-x: hidden;
  padding-right: 2px;
}

.side-foot {
  display: flex;
  gap: 8px;
  padding-top: 11px;
  border-top: 1px solid var(--line-2);
}

.side-foot > * {
  flex: 1;
}

.lines {
  display: flex;
  flex-direction: column;
  gap: 7px;
}

.lh {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  margin: 0 0 2px;
  font-size: var(--fz-body-s);
  color: var(--ink-2);
}

.lh .num {
  font-size: var(--fz-caption);
}

.line {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 8px 10px;
  border: 1px solid var(--line);
  border-radius: 9px;
  background: var(--surface);
  color: var(--ink-2);
  font-size: var(--fz-body-s);
  text-align: left;
  cursor: pointer;
  transition: border-color 0.14s ease, background 0.14s ease, color 0.14s ease;
}

.line:hover {
  border-color: var(--accent);
  color: var(--accent);
}

.line.on {
  border-color: var(--accent);
  background: var(--accent-soft);
  color: var(--accent);
  font-weight: 600;
}

.ln {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.lq {
  flex: none;
  padding: 1px 7px;
  border-radius: 999px;
  background: var(--surface-2);
  color: var(--ink-3);
  font-size: 11px;
  font-weight: 400;
}

.line.on .lq {
  background: rgba(255, 255, 255, 0.6);
  color: var(--accent);
}

.lh-tip {
  margin: 4px 0 0;
  font-size: 11.5px;
  line-height: 1.6;
}

@media (max-width: 980px) {
  .theater {
    grid-template-columns: minmax(0, 1fr);
  }

  .side {
    position: static;
    height: auto;
    max-height: none;
  }

  .side-body {
    overflow: visible;
  }
}

/* 缓存过期 / 地址不对：别留一块黑屏在那儿 */
.gone {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: 8px;
  padding: 36px 32px;
  border: 1px solid var(--line);
  border-radius: 14px;
  background: var(--surface);
  box-shadow: var(--shadow-sm);
}

.gone-t {
  margin: 0;
  font-family: var(--font-serif);
  font-size: var(--fz-h2);
  color: var(--ink);
}

.gone-s {
  margin: 0 0 8px;
  font-size: var(--fz-body-s);
  color: var(--ink-3);
}
</style>