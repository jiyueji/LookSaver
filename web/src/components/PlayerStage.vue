<script setup lang="ts">
// 全站唯一的播放舞台。
//
// 详情页的 /play 和影库的 libraryDetail 原本各写了一套 <video> + hls 挂载，
// 结果两边边框、圆角、失败提示、封面按钮全不一样，看着像两个产品。
// 这里把「一块黑底 16:9、里面挂 hls、外加封面 / 加载 / 报错遮罩」收成一个组件。
//
// 播放条是自己画的，不用原生 controls：原生那套在深色页面里是白底灰字，
// 而且没法把「卡顿自动重试」「长按 3 倍速」「双击快退」这些接进去。
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import Hls from 'hls.js'

const props = defineProps<{
  /** 播放地址；空值时不挂载，显示封面或占位 */
  src?: string
  /** hls = m3u8（走 hls.js），file = 直链 mp4 */
  mode?: 'hls' | 'file'
  poster?: string
  /** 正在取播放地址 */
  loading?: boolean
  /** 有 src 时是否自动起播 */
  autoplay?: boolean
  /** 左上角那枚「第 3 集」小标签 */
  badge?: string
  /** 没开始播时盖一张海报 + 播放按钮 */
  cover?: boolean
  /** 封面按钮上的字 */
  coverText?: string
  /** 占位首字：没有海报时显示片名头两个字 */
  placeholder?: string
  /** 片头秒数：进度条上画一段斜纹，点一下就跳过去 */
  introSkip?: number
}>()

const emit = defineEmits<{
  (e: 'time'): void
  (e: 'ended'): void
  (e: 'pause'): void
  (e: 'play'): void
  (e: 'ready'): void
  (e: 'fatal', msg: string): void
  (e: 'cover-click'): void
}>()

const stageEl = ref<HTMLDivElement | null>(null)
const videoRef = ref<HTMLVideoElement | null>(null)
let hls: Hls | null = null

/* ---------------- 播放状态 ---------------- */

const playing = ref(false)
const waiting = ref(false)
const duration = ref(0)
const current = ref(0)
const buffered = ref(0)
const muted = ref(false)
const volume = ref(1)
const rate = ref(1)
const failed = ref(false)
/** 浏览器拦了自动播放：给一颗大按钮让用户点 */
const needTap = ref(false)
const fullscreen = ref(false)
const hasText = ref(false)
const textOn = ref(false)
/** Safari 的 PiP 走另一套接口，没有这个布尔值就干脆不显示按钮 */
const pipOk = ref(false)

const pct = computed(() => (duration.value > 0 ? (current.value / duration.value) * 100 : 0))
const bufPct = computed(() => (duration.value > 0 ? (buffered.value / duration.value) * 100 : 0))
const introPct = computed(() =>
  duration.value > 0 && (props.introSkip ?? 0) > 0
    ? Math.min(100, ((props.introSkip as number) / duration.value) * 100)
    : 0
)
/** 片头还没跳过去，才显示那颗「跳过片头」 */
const canSkipIntro = computed(
  () => (props.introSkip ?? 0) > 2 && current.value < (props.introSkip as number) - 1
)

function fmt(s: number) {
  if (!Number.isFinite(s) || s < 0) s = 0
  const h = Math.floor(s / 3600)
  const m = Math.floor((s % 3600) / 60)
  const ss = Math.floor(s % 60)
  const pad = (n: number) => String(n).padStart(2, '0')
  return h > 0 ? `${h}:${pad(m)}:${pad(ss)}` : `${pad(m)}:${pad(ss)}`
}

/* ---------------- hls 挂载 / 自动恢复 ---------------- */

let retried = false
let stallTimer: number | null = null

function clearStall() {
  if (stallTimer !== null) {
    window.clearTimeout(stallTimer)
    stallTimer = null
  }
  waiting.value = false
}

/**
 * 卡住的处理：先自己拉一次流，20 秒还没动静才认输。
 * 以前是「一报错就弹换线路」，其实九成是切片抖了一下，重连就好。
 */
function armStall() {
  if (stallTimer !== null) return
  stallTimer = window.setTimeout(() => {
    stallTimer = null
    if (!videoRef.value || videoRef.value.ended) return
    if (hls) hls.startLoad()
    else videoRef.value.load()
    stallTimer = window.setTimeout(() => {
      stallTimer = null
      if (videoRef.value && videoRef.value.readyState < 3) {
        failed.value = true
        emit('fatal', '这条线路卡住了，换一条线路或换一集试试。')
      }
    }, 8000)
  }, 12000)
}

function destroyHls() {
  if (hls) {
    hls.destroy()
    hls = null
  }
  clearStall()
}

function attach() {
  const el = videoRef.value
  if (!el) return
  destroyHls()
  failed.value = false
  needTap.value = false
  retried = false
  duration.value = 0
  current.value = 0
  buffered.value = 0

  if (!props.src) {
    el.removeAttribute('src')
    el.load()
    return
  }
  if (props.mode === 'hls') {
    if (Hls.isSupported()) {
      hls = new Hls({
        enableWorker: true,
        lowLatencyMode: false,
        // 剧集是点播，往前多缓一点，拖进度更顺
        maxBufferLength: 40,
        maxMaxBufferLength: 90,
        backBufferLength: 30,
      })
      hls.loadSource(props.src)
      hls.attachMedia(el)
      hls.on(Hls.Events.ERROR, (_evt, data) => {
        if (!data.fatal) return
        // 网络类错误先自己重连一次，媒体类错误没救
        if (data.type === Hls.ErrorTypes.NETWORK_ERROR && !retried) {
          retried = true
          waiting.value = true
          armStall()
          hls?.startLoad()
          return
        }
        failed.value = true
        emit(
          'fatal',
          data.type === Hls.ErrorTypes.NETWORK_ERROR
            ? '这条线路连不上，换一条线路或换一集。'
            : '播放器解码失败，换一条线路或换一集试试。'
        )
      })
    } else if (el.canPlayType('application/vnd.apple.mpegurl')) {
      el.src = props.src
    } else {
      failed.value = true
      emit('fatal', '当前浏览器不支持 HLS 播放')
      return
    }
  } else {
    el.src = props.src
  }

  if (props.autoplay !== false) {
    el.play().catch(() => {
      needTap.value = true
    })
  }
}

watch(
  () => [props.src, props.mode],
  () => {
    void nextTick(attach)
  },
  { immediate: true }
)

onBeforeUnmount(() => {
  destroyHls()
  document.removeEventListener('fullscreenchange', syncFullscreen)
  window.clearTimeout(hideTimer)
})

/* ---------------- video 事件 ---------------- */

function onMeta() {
  const el = videoRef.value
  if (!el) return
  duration.value = el.duration || 0
  hasText.value = el.textTracks.length > 0
  emit('ready')
}

function onDuration() {
  const d = videoRef.value?.duration
  if (typeof d === 'number' && Number.isFinite(d)) duration.value = d
}

function onVideoError() {
  failed.value = true
  emit('fatal', '这条线路播不了，换一条线路或换一集试试。')
}

/** 父页面也有倍速条，它改完这里要跟着显示 */
function onRateChange() {
  const r = videoRef.value?.playbackRate
  if (typeof r === 'number' && r > 0) rate.value = r
}

function onTimeUpdate() {
  const el = videoRef.value
  if (!el) return
  current.value = el.currentTime
  if (el.buffered.length) buffered.value = el.buffered.end(el.buffered.length - 1)
  emit('time')
}

function onPlay() {
  playing.value = true
  needTap.value = false
  scheduleHide()
  emit('play')
}

function onPause() {
  playing.value = false
  showControls()
  emit('pause')
}

function onWaiting() {
  waiting.value = true
  if (playing.value) armStall()
}

function onPlaying() {
  clearStall()
}

function onEnded() {
  playing.value = false
  clearStall()
  showControls()
  emit('ended')
}

/* ---------------- 播放控制 ---------------- */

function togglePlay() {
  const el = videoRef.value
  if (!el) return
  if (el.paused) el.play().catch(() => {})
  else el.pause()
}

function seekTo(t: number) {
  const el = videoRef.value
  if (!el) return
  const max = duration.value || 0
  el.currentTime = Math.max(0, Math.min(max, t))
  current.value = el.currentTime
}

function nudge(delta: number) {
  seekTo(current.value + delta)
  flash(delta > 0 ? `${Math.round(delta)} 秒` : `回退 ${Math.round(-delta)} 秒`)
}

function skipIntro() {
  if ((props.introSkip ?? 0) > 0) seekTo(props.introSkip as number)
}

function setVolume(v: number) {
  const el = videoRef.value
  volume.value = Math.max(0, Math.min(1, v))
  muted.value = volume.value === 0
  if (el) {
    el.volume = volume.value
    el.muted = muted.value
  }
  try {
    localStorage.setItem('looksaver.volume', String(volume.value))
  } catch {
    /* 隐私模式存不上不影响本次播放 */
  }
}

function onVolInput(e: Event) {
  setVolume(Number((e.target as HTMLInputElement).value))
}

function toggleMute() {
  const el = videoRef.value
  if (!el) return
  if (el.muted || el.volume === 0) {
    muted.value = false
    if (volume.value === 0) setVolume(0.6)
    el.muted = false
    el.volume = volume.value
  } else {
    muted.value = true
    el.muted = true
  }
}

function setRate(v: number) {
  const el = videoRef.value
  rate.value = v
  if (el) el.playbackRate = v
  // 播放页和影库共用同一份偏好，下次进哪边都还是这个速度
  try {
    localStorage.setItem('looksaver.playRate', String(v))
  } catch {
    /* 隐私模式忽略 */
  }
}

function toggleText() {
  const el = videoRef.value
  if (!el || !el.textTracks.length) return
  textOn.value = !textOn.value
  for (let i = 0; i < el.textTracks.length; i++) {
    el.textTracks[i].mode = textOn.value ? 'showing' : 'hidden'
  }
}

async function toggleFullscreen() {
  const box = stageEl.value
  if (!box) return
  try {
    if (document.fullscreenElement) await document.exitFullscreen()
    else await box.requestFullscreen()
  } catch {
    /* 被浏览器拒了就保持原样 */
  }
}

function syncFullscreen() {
  fullscreen.value = document.fullscreenElement === stageEl.value
}

async function togglePip() {
  const el = videoRef.value
  if (!el) return
  try {
    if (document.pictureInPictureElement) await document.exitPictureInPicture()
    else await el.requestPictureInPicture()
  } catch {
    /* 不支持就算了 */
  }
}

/** 截一帧存成 png：同源代理，画布不会被污染 */
function snapshot() {
  const el = videoRef.value
  if (!el || !el.videoWidth) return
  const c = document.createElement('canvas')
  c.width = el.videoWidth
  c.height = el.videoHeight
  c.getContext('2d')?.drawImage(el, 0, 0)
  c.toBlob((b) => {
    if (!b) return
    const a = document.createElement('a')
    a.href = URL.createObjectURL(b)
    a.download = `帧-${fmt(current.value).replace(/:/g, '-')}.png`
    a.click()
    setTimeout(() => URL.revokeObjectURL(a.href), 4000)
  }, 'image/png')
  flash('已存一帧')
}

/* ---------------- 播放条显隐 ---------------- */

const controls = ref(true)
let hideTimer = 0

function showControls() {
  controls.value = true
  scheduleHide()
}

function scheduleHide() {
  window.clearTimeout(hideTimer)
  if (!playing.value) return
  hideTimer = window.setTimeout(() => {
    if (playing.value) controls.value = false
  }, 2600)
}

function onSurfaceMove() {
  showControls()
}

/* ---------------- 手势：双击快进 / 长按 3 倍速 / 横拖找位置 ---------------- */

const hint = ref('')
let hintTimer = 0
function flash(msg: string) {
  hint.value = msg
  window.clearTimeout(hintTimer)
  hintTimer = window.setTimeout(() => (hint.value = ''), 900)
}

const dragPct = ref<number | null>(null)
let downAt = 0
let downX = 0
let downY = 0
let dragging = false
let holdTimer = 0
let boostPrev = 1
let lastTapAt = 0
let lastTapX = 0

function localPoint(e: PointerEvent | MouseEvent) {
  const box = stageEl.value
  if (!box) return { x: 0, w: 1, ratio: 0.5 }
  const r = box.getBoundingClientRect()
  const x = e.clientX - r.left
  return { x, w: r.width, ratio: x / Math.max(1, r.width) }
}

function onPointerDown(e: PointerEvent) {
  if (e.button !== undefined && e.button !== 0) return
  const el = videoRef.value
  if (!el || !props.src || failed.value) return
  // 点在播放条 / 封面按钮上时不当成画面手势
  if ((e.target as HTMLElement).closest('.ctrl, .cover, .bigplay')) return
  downAt = Date.now()
  downX = e.clientX
  downY = e.clientY
  dragging = false
  dragPct.value = null
  // 长按 500ms 进入 3 倍速，松手恢复
  window.clearTimeout(holdTimer)
  boostPrev = el.playbackRate || rate.value
  holdTimer = window.setTimeout(() => {
    if (dragging) return
    el.playbackRate = 3
    flash('3× 快进中')
  }, 500)
}

function onPointerMove(e: PointerEvent) {
  onSurfaceMove()
  const el = videoRef.value
  if (!el || !downAt) return
  const dx = e.clientX - downX
  const dy = e.clientY - downY
  if (!dragging && Math.abs(dx) > 24 && Math.abs(dx) > Math.abs(dy) * 1.4) {
    dragging = true
    window.clearTimeout(holdTimer)
    el.playbackRate = boostPrev
  }
  if (dragging && duration.value > 0) {
    const t = Math.max(0, Math.min(duration.value, current.value + (dx / (stageEl.value?.clientWidth || 1)) * Math.min(duration.value, 600)))
    dragPct.value = (t / duration.value) * 100
    current.value = t
  }
}

function onPointerUp(e: PointerEvent) {
  const el = videoRef.value
  window.clearTimeout(holdTimer)
  if (!el) return
  if (el.playbackRate === 3) {
    el.playbackRate = boostPrev
    flash('已恢复正常速度')
  }
  // pointerleave / 没有按下过的移动，都不算一次点击
  if (!downAt) return
  if (dragging) {
    if (dragPct.value !== null && duration.value > 0) seekTo((dragPct.value / 100) * duration.value)
    dragging = false
    dragPct.value = null
    downAt = 0
    return
  }
  downAt = 0
  // 短按：单击切控件，双击左右三分之一快退/快进
  const now = Date.now()
  const { ratio } = localPoint(e)
  if (now - lastTapAt < 300 && Math.abs(e.clientX - lastTapX) < 60) {
    lastTapAt = 0
    if (ratio < 0.34) nudge(-10)
    else if (ratio > 0.66) nudge(10)
    else togglePlay()
    return
  }
  lastTapAt = now
  lastTapX = e.clientX
  window.setTimeout(() => {
    if (lastTapAt !== now) return
    lastTapAt = 0
    togglePlay()
  }, 240)
}

/* ---------------- 拖进度 ---------------- */

function onSeekInput(e: Event) {
  const v = Number((e.target as HTMLInputElement).value)
  current.value = (v / 1000) * (duration.value || 0)
}
function onSeekCommit(e: Event) {
  const v = Number((e.target as HTMLInputElement).value)
  seekTo((v / 1000) * (duration.value || 0))
}

onMounted(() => {
  document.addEventListener('fullscreenchange', syncFullscreen)
  pipOk.value = 'pictureInPictureEnabled' in document && !!document.pictureInPictureEnabled
  const saved = Number(localStorage.getItem('looksaver.volume') ?? '1')
  const v = Number.isFinite(saved) ? Math.max(0, Math.min(1, saved)) : 1
  volume.value = v
  nextTick(() => {
    const el = videoRef.value
    if (el) {
      el.volume = v
      el.muted = v === 0
    }
  })
})

/* 父组件要拖进度、改倍速、读时长，都得拿到真元素 */
function play() {
  videoRef.value?.play().catch(() => {
    needTap.value = true
  })
}
function pause() {
  videoRef.value?.pause()
}
function seek(t: number) {
  seekTo(t)
}

defineExpose({ videoRef, play, pause, seek, setRate, toggleFullscreen })
</script>

<template>
  <div
    ref="stageEl"
    class="stage"
    :class="{ idle: !src, hidecursor: playing && !controls }"
    @pointermove="onPointerMove"
    @pointerdown="onPointerDown"
    @pointerup="onPointerUp"
    @pointercancel="onPointerUp"
    @pointerleave="onPointerUp"
  >
    <video
      ref="videoRef"
      playsinline
      preload="metadata"
      :poster="poster || undefined"
      @loadedmetadata="onMeta"
      @timeupdate="onTimeUpdate"
      @durationchange="onDuration"
      @play="onPlay"
      @pause="onPause"
      @ended="onEnded"
      @waiting="onWaiting"
      @playing="onPlaying"
      @stalled="onWaiting"
      @volumechange="muted = !!videoRef?.muted"
      @ratechange="onRateChange"
      @error="onVideoError"
    />

    <!-- 没点播之前：海报铺底 + 一颗播放按钮 -->
    <div v-if="cover" class="cover">
      <img v-if="poster" :src="poster" :alt="''" />
      <span v-else class="ph">{{ (placeholder || '?').slice(0, 2) }}</span>
      <button class="cover-btn" type="button" @click="emit('cover-click')">
        <svg viewBox="0 0 24 24" aria-hidden="true"><path d="M8 5.5v13l11-6.5z" /></svg>
        {{ coverText || '在线看' }}
      </button>
    </div>

    <!-- 起播按钮：自动播放被拦时出现 -->
    <button v-if="needTap && !cover && !failed" class="bigplay" type="button" @click="play">
      <svg viewBox="0 0 24 24" aria-hidden="true"><path d="M8 5.5v13l11-6.5z" /></svg>
      点击播放
    </button>

    <!-- 缓冲中 -->
    <span v-if="waiting && !failed" class="spin" aria-label="缓冲中" />

    <p v-if="loading" class="overlay">正在连接线路…</p>
    <slot name="overlay" />
    <span v-if="badge && !cover" class="badge">{{ badge }}</span>

    <span v-if="hint" class="hint">{{ hint }}</span>

    <!-- 横拖找位置时的浮标 -->
    <span v-if="dragging && dragPct !== null" class="seekhint">{{ fmt(current) }}</span>

    <!-- 自绘播放条 -->
    <div v-if="src && !cover" class="ctrl" :class="{ show: controls }">
      <div class="seek">
        <div class="track">
          <div class="buf" :style="{ width: bufPct + '%' }" />
          <div class="fill" :style="{ width: (dragPct ?? pct) + '%' }" />
          <div v-if="introPct" class="intro" :style="{ width: introPct + '%' }" />
          <div class="knob" :style="{ left: (dragPct ?? pct) + '%' }" />
        </div>
        <input
          class="range"
          type="range"
          min="0"
          max="1000"
          step="1"
          :value="duration ? Math.round(((dragPct ?? pct) / 100) * 1000) : 0"
          aria-label="播放进度"
          @input="onSeekInput"
          @change="onSeekCommit"
        />
      </div>

      <div class="row">
        <button class="ico" type="button" :aria-label="playing ? '暂停' : '播放'" @click="togglePlay">
          <svg v-if="!playing" viewBox="0 0 24 24" aria-hidden="true"><path d="M8 5.5v13l11-6.5z" /></svg>
          <svg v-else viewBox="0 0 24 24" aria-hidden="true"><path d="M7 5h4v14H7zm6 0h4v14h-4z" /></svg>
        </button>

        <span class="time num">{{ fmt(current) }} <i>/</i> {{ fmt(duration) }}</span>

        <button v-if="canSkipIntro" class="chip" type="button" @click="skipIntro">跳过片头</button>
        <button v-if="hasText" class="chip" :class="{ on: textOn }" type="button" @click="toggleText">字幕</button>

        <span class="grow" />

        <div class="vol">
          <button class="ico" type="button" :aria-label="muted ? '取消静音' : '静音'" @click="toggleMute">
            <svg v-if="muted || volume === 0" viewBox="0 0 24 24" aria-hidden="true">
              <path d="M4 9h3l4-3v12l-4-3H4zm11.5 0l4 6m0-6l-4 6" stroke="currentColor" stroke-width="1.8" fill="none" />
            </svg>
            <svg v-else viewBox="0 0 24 24" aria-hidden="true">
              <path d="M4 9h3l4-3v12l-4-3H4z" />
              <path d="M14.5 8.5a5 5 0 010 7M17 6a8.5 8.5 0 010 12" stroke="currentColor" stroke-width="1.6" fill="none" />
            </svg>
          </button>
          <input
            class="vrange"
            type="range"
            min="0"
            max="1"
            step="0.01"
            :value="muted ? 0 : volume"
            aria-label="音量"
            @input="onVolInput"
          />
        </div>

        <div class="menu">
          <button class="chip" type="button">{{ rate }}×</button>
          <div class="pop">
            <button
              v-for="r in [0.75, 1, 1.25, 1.5, 2, 3]"
              :key="r"
              type="button"
              class="popitem"
              :class="{ on: rate === r }"
              @click="setRate(r)"
            >
              {{ r }}×
            </button>
          </div>
        </div>

        <button v-if="pipOk" class="ico" type="button" aria-label="画中画" @click="togglePip">
          <svg viewBox="0 0 24 24" aria-hidden="true">
            <rect x="3" y="5" width="18" height="14" rx="2" fill="none" stroke="currentColor" stroke-width="1.7" />
            <rect x="12" y="11" width="7" height="6" rx="1" />
          </svg>
        </button>
        <button class="ico" type="button" aria-label="截取当前帧" @click="snapshot">
          <svg viewBox="0 0 24 24" aria-hidden="true">
            <path d="M4 8h3l1.6-2h6.8L17 8h3v11H4z" fill="none" stroke="currentColor" stroke-width="1.7" />
            <circle cx="12" cy="13" r="3.1" fill="none" stroke="currentColor" stroke-width="1.7" />
          </svg>
        </button>
        <button class="ico" type="button" :aria-label="fullscreen ? '退出全屏' : '全屏'" @click="toggleFullscreen">
          <svg v-if="!fullscreen" viewBox="0 0 24 24" aria-hidden="true">
            <path d="M4 9V4h5M20 9V4h-5M4 15v5h5M20 15v5h-5" fill="none" stroke="currentColor" stroke-width="1.9" />
          </svg>
          <svg v-else viewBox="0 0 24 24" aria-hidden="true">
            <path d="M9 4v5H4M15 4v5h5M9 20v-5H4M15 20v-5h5" fill="none" stroke="currentColor" stroke-width="1.9" />
          </svg>
        </button>
      </div>
    </div>
  </div>
</template>

<style scoped>
.stage {
  position: relative;
  aspect-ratio: 16 / 9;
  background: #07090a;
  border-radius: 14px;
  overflow: hidden;
  box-shadow:
    0 20px 44px -18px rgba(16, 30, 26, 0.45),
    0 2px 6px rgba(16, 30, 26, 0.12),
    inset 0 0 0 1px rgba(255, 255, 255, 0.05);
  user-select: none;
  touch-action: pan-y;
}

.stage.hidecursor {
  cursor: none;
}

.stage:fullscreen {
  width: 100vw;
  height: 100vh;
  aspect-ratio: auto;
  border-radius: 0;
}

.stage video {
  display: block;
  width: 100%;
  height: 100%;
  background: #000;
  object-fit: contain;
}

/* 封面：压暗 + 居中播放按钮，点哪都能播 */
.cover {
  position: absolute;
  inset: 0;
  display: flex;
  align-items: center;
  justify-content: center;
  background: radial-gradient(120% 120% at 50% 0%, #22302c 0%, #0b1110 70%);
}

.cover img {
  position: absolute;
  inset: 0;
  width: 100%;
  height: 100%;
  object-fit: cover;
  opacity: 0.42;
  filter: saturate(0.9);
}

.cover::after {
  content: '';
  position: absolute;
  inset: 0;
  background: linear-gradient(180deg, rgba(6, 10, 9, 0.15) 0%, rgba(6, 10, 9, 0.72) 100%);
}

.ph {
  position: relative;
  z-index: 1;
  font-family: var(--font-serif);
  font-size: 46px;
  letter-spacing: 0.08em;
  color: rgba(255, 255, 255, 0.4);
}

.cover-btn,
.bigplay {
  position: relative;
  z-index: 2;
  display: inline-flex;
  align-items: center;
  gap: 8px;
  padding: 11px 22px 11px 18px;
  border: 0;
  border-radius: 999px;
  background: rgba(255, 255, 255, 0.94);
  color: #14201d;
  font-size: 14px;
  font-weight: 600;
  cursor: pointer;
  transition: transform 0.16s ease, box-shadow 0.16s ease;
  box-shadow: 0 10px 24px -10px rgba(0, 0, 0, 0.7);
}

.bigplay {
  position: absolute;
  left: 50%;
  top: 50%;
  transform: translate(-50%, -50%);
}

.cover-btn:hover,
.bigplay:hover {
  box-shadow: 0 14px 30px -10px rgba(0, 0, 0, 0.8);
}

.cover-btn svg,
.bigplay svg {
  width: 16px;
  height: 16px;
  fill: currentColor;
}

.overlay {
  position: absolute;
  inset: 0;
  margin: 0;
  display: flex;
  align-items: center;
  justify-content: center;
  background: rgba(6, 9, 8, 0.55);
  color: #f0f4f1;
  font-size: var(--fz-body-s);
  letter-spacing: 0.02em;
  backdrop-filter: blur(2px);
}

.badge {
  position: absolute;
  top: 12px;
  left: 12px;
  padding: 3px 10px;
  border-radius: 999px;
  background: rgba(8, 14, 12, 0.62);
  color: rgba(255, 255, 255, 0.86);
  font-size: 11.5px;
  letter-spacing: 0.04em;
  backdrop-filter: blur(6px);
  pointer-events: none;
}

/* 缓冲转圈 */
.spin {
  position: absolute;
  left: 50%;
  top: 50%;
  width: 34px;
  height: 34px;
  margin: -17px 0 0 -17px;
  border: 2.4px solid rgba(255, 255, 255, 0.22);
  border-top-color: rgba(255, 255, 255, 0.9);
  border-radius: 50%;
  animation: spin 0.9s linear infinite;
  pointer-events: none;
}

@keyframes spin {
  to {
    transform: rotate(360deg);
  }
}

.hint,
.seekhint {
  position: absolute;
  left: 50%;
  top: 50%;
  transform: translate(-50%, -50%);
  padding: 7px 14px;
  border-radius: 999px;
  background: rgba(8, 12, 11, 0.72);
  color: #f2f6f3;
  font-size: 12.5px;
  letter-spacing: 0.03em;
  backdrop-filter: blur(8px);
  pointer-events: none;
}

.seekhint {
  top: 22%;
}

/* ---------- 播放条 ---------- */

.ctrl {
  position: absolute;
  left: 0;
  right: 0;
  bottom: 0;
  padding: 34px 14px 10px;
  background: linear-gradient(180deg, rgba(4, 7, 6, 0) 0%, rgba(4, 7, 6, 0.72) 55%, rgba(4, 7, 6, 0.9) 100%);
  opacity: 0;
  transform: translateY(6px);
  transition: opacity 0.2s ease, transform 0.2s ease;
  pointer-events: none;
}

.ctrl.show {
  opacity: 1;
  transform: translateY(0);
  pointer-events: auto;
}

.seek {
  position: relative;
  height: 16px;
  display: flex;
  align-items: center;
}

.track {
  position: relative;
  width: 100%;
  height: 4px;
  border-radius: 2px;
  background: rgba(255, 255, 255, 0.2);
  overflow: visible;
}

.buf,
.fill {
  position: absolute;
  left: 0;
  top: 0;
  height: 100%;
  border-radius: 2px;
}

.buf {
  background: rgba(255, 255, 255, 0.3);
}

.fill {
  background: var(--brand, #2f9e6d);
}

/* 片头区间：斜纹提示这块可以跳过 */
.intro {
  position: absolute;
  left: 0;
  top: 0;
  height: 100%;
  background-image: repeating-linear-gradient(
    115deg,
    rgba(255, 255, 255, 0.34) 0 3px,
    rgba(255, 255, 255, 0.08) 3px 7px
  );
  border-radius: 2px;
}

.knob {
  position: absolute;
  top: 50%;
  width: 11px;
  height: 11px;
  margin: -5.5px 0 0 -5.5px;
  border-radius: 50%;
  background: #fff;
  box-shadow: 0 1px 4px rgba(0, 0, 0, 0.5);
  transition: transform 0.12s ease;
}

.seek:hover .knob {
  transform: scale(1.25);
}

.seek:hover .track {
  height: 5px;
}

.range {
  position: absolute;
  inset: 0;
  width: 100%;
  margin: 0;
  opacity: 0;
  cursor: pointer;
  appearance: none;
  background: transparent;
}

.row {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-top: 6px;
  color: #eef3f0;
}

.grow {
  flex: 1;
}

.row .ico {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 30px;
  height: 30px;
  padding: 0;
  border: 0;
  border-radius: 8px;
  background: transparent;
  color: inherit;
  cursor: pointer;
  transition: background 0.15s ease;
}

.row .ico:hover {
  background: rgba(255, 255, 255, 0.14);
}

.row .ico svg {
  width: 18px;
  height: 18px;
  fill: currentColor;
}

.time {
  font-size: 12px;
  letter-spacing: 0.02em;
  color: rgba(238, 243, 240, 0.86);
  white-space: nowrap;
}

.time i {
  font-style: normal;
  opacity: 0.4;
  margin: 0 2px;
}

.chip {
  padding: 3px 10px;
  border: 1px solid rgba(255, 255, 255, 0.26);
  border-radius: 999px;
  background: rgba(255, 255, 255, 0.08);
  color: #f0f5f2;
  font-size: 11.5px;
  line-height: 1.6;
  cursor: pointer;
  transition: background 0.15s ease, border-color 0.15s ease;
}

.chip:hover {
  background: rgba(255, 255, 255, 0.16);
}

.chip.on {
  background: var(--brand, #2f9e6d);
  border-color: transparent;
  color: #fff;
}

.vol {
  display: flex;
  align-items: center;
  gap: 4px;
}

.vrange {
  width: 0;
  opacity: 0;
  transition: width 0.18s ease, opacity 0.18s ease;
  appearance: none;
  height: 4px;
  border-radius: 2px;
  background: rgba(255, 255, 255, 0.3);
  cursor: pointer;
}

.vol:hover .vrange,
.vrange:focus-visible {
  width: 62px;
  opacity: 1;
}

.vrange::-webkit-slider-thumb {
  appearance: none;
  width: 10px;
  height: 10px;
  border-radius: 50%;
  background: #fff;
}

.menu {
  position: relative;
}

.menu .pop {
  position: absolute;
  right: 0;
  bottom: 30px;
  display: flex;
  flex-direction: column;
  padding: 4px;
  border-radius: 10px;
  background: rgba(12, 18, 16, 0.94);
  box-shadow: 0 12px 28px -12px rgba(0, 0, 0, 0.8);
  opacity: 0;
  visibility: hidden;
  transform: translateY(4px);
  transition: opacity 0.15s ease, transform 0.15s ease, visibility 0.15s;
}

.menu:hover .pop,
.menu:focus-within .pop {
  opacity: 1;
  visibility: visible;
  transform: translateY(0);
}

.popitem {
  padding: 5px 14px;
  border: 0;
  border-radius: 7px;
  background: transparent;
  color: #e8efeb;
  font-size: 12px;
  text-align: left;
  cursor: pointer;
  white-space: nowrap;
}

.popitem:hover {
  background: rgba(255, 255, 255, 0.12);
}

.popitem.on {
  color: var(--brand, #2f9e6d);
  font-weight: 600;
}

@media (max-width: 640px) {
  .stage {
    border-radius: 10px;
  }
  .ctrl {
    padding: 26px 8px 6px;
  }
  .vol:hover .vrange {
    display: none;
  }
  .time {
    font-size: 11px;
  }
}
</style>
