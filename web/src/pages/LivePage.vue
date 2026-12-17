<script setup lang="ts">
// 直播页：左频道、右播放器。频道多的时候按分组收成几段，别铺成一张长表。
//
// 播放链路和点播完全一样（服务端重写 m3u8 + 签名分段代理），
// 所以这里只需要拿一个带签名的地址喂给 hls.js。
import { computed, nextTick, onBeforeUnmount, onMounted, ref } from 'vue'
import Hls from 'hls.js'
import AppButton from '../components/AppButton.vue'
import {
  liveChannels,
  livePlay,
  liveConfig,
  saveLiveConfig,
  refreshLive,
  liveRecommend,
  getUser,
  type LiveChannel,
  type LiveSourceItem
} from '../api/client'
import { toastError, toastInfo, toastSuccess } from '../lib/toast'

const items = ref<LiveChannel[]>([])
const enabled = ref(true)
const hint = ref('')
const hasEPG = ref(false)
/** 节目单默认收起：多数人只是想看现在在播什么 */
const epgOpen = ref(false)
const loading = ref(true)
const current = ref<LiveChannel | null>(null)
const playError = ref('')
const videoRef = ref<HTMLVideoElement | null>(null)
let hls: Hls | null = null

const isAdmin = computed(() => getUser()?.role === 'admin')

// 管理员才看得到的配置区
const cfgOpen = ref(false)
const cfg = ref({ enabled: false, playlist: '', epg: '' })
const saving = ref(false)
const refreshing = ref(false)

/** 195 个频道时只靠滚动找台不现实，给一个按频道名/分组过滤的框 */
const chanQ = ref('')

const groups = computed(() => {
  const kw = chanQ.value.trim().toLowerCase()
  const map = new Map<string, LiveChannel[]>()
  for (const c of items.value) {
    if (kw && !`${c.name} ${c.group || ''}`.toLowerCase().includes(kw)) continue
    const key = c.group || '未分组'
    if (!map.has(key)) map.set(key, [])
    map.get(key)!.push(c)
  }
  return [...map.entries()]
})

const matchedCount = computed(() => groups.value.reduce((n, [, list]) => n + list.length, 0))

/** 播放列表里常混着「点播」「测试信号」这类非直播条目，先挑出去，别占着频道栏 */
const NOISE = /点播|vod|测试|4k60|test\b/i
const hiddenCount = ref(0)

async function load() {
  loading.value = true
  try {
    const r = await liveChannels()
    const all = r.items || []
    const keep = all.filter((c) => !NOISE.test(c.name) && !NOISE.test(c.group || ''))
    hiddenCount.value = all.length - keep.length
    items.value = keep
    enabled.value = r.enabled
    hint.value = r.hint || r.error || ''
    hasEPG.value = !!r.epg
    // 不自动开播：默认挑一条央视/卫视只是高亮，点一下才出画面。
    // 以前一进来就播列表第一条，经常是个测试信号，观感很差。
  } catch (e: any) {
    toastError(e?.message || '取不到频道')
  } finally {
    loading.value = false
  }
}

function destroyHls() {
  if (hls) {
    hls.destroy()
    hls = null
  }
}

async function play(c: LiveChannel) {
  current.value = c
  playError.value = ''
  destroyHls()
  try {
    const info = await livePlay(c.url)
    await nextTick()
    const el = videoRef.value
    if (!el) return
    if (info.mode === 'file') {
      el.src = info.url
    } else if (Hls.isSupported()) {
      hls = new Hls({ enableWorker: true, lowLatencyMode: true })
      hls.loadSource(info.url)
      hls.attachMedia(el)
      hls.on(Hls.Events.ERROR, (_e, d) => {
        if (d.fatal) playError.value = '这个频道连不上（源站可能限流或已换地址）'
      })
    } else if (el.canPlayType('application/vnd.apple.mpegurl')) {
      el.src = info.url
    } else {
      playError.value = '当前浏览器不支持 HLS 直播'
    }
    el.play().catch(() => {
      /* 自动播放被挡是正常的 */
    })
  } catch (e: any) {
    playError.value = e?.message || '播放地址取不到'
  }
}

async function loadCfg() {
  try {
    const c = await liveConfig()
    cfg.value = { enabled: c.enabled, playlist: c.playlist, epg: c.epg }
  } catch {
    /* 普通用户读不到，忽略 */
  }
}

async function saveCfg() {
  saving.value = true
  try {
    await saveLiveConfig(cfg.value)
    toastSuccess('已保存')
    await load()
  } catch (e: any) {
    toastError(e?.message || '保存失败')
  } finally {
    saving.value = false
  }
}

async function doRefresh() {
  refreshing.value = true
  try {
    const r = await refreshLive()
    toastSuccess(`已重新拉取，共 ${r.channels} 个频道`)
    await load()
  } catch (e: any) {
    toastError(e?.message || '拉取失败')
  } finally {
    refreshing.value = false
  }
}

/* ---------- 推荐源：内置的公开播放列表 ---------- */

const recOpen = ref(false)
const recLoading = ref(false)
const recBusy = ref('')
const recItems = ref<LiveSourceItem[]>([])
const recNote = ref('')

async function openRec() {
  recOpen.value = true
  if (recItems.value.length) return
  recLoading.value = true
  try {
    const r = await liveRecommend()
    recItems.value = r.items || []
    recNote.value = r.note || ''
  } catch (e: any) {
    toastError(e?.message || '取不到推荐源')
  } finally {
    recLoading.value = false
  }
}

// 选中一条：写成当前配置 → 立刻拉一次频道 → 关弹窗。
// 不偷偷探测，点哪条就是哪条。
async function useRec(src: LiveSourceItem) {
  recBusy.value = src.url
  try {
    cfg.value = { enabled: true, playlist: src.url, epg: src.epg || '' }
    await saveLiveConfig(cfg.value)
    const r = await refreshLive()
    toastSuccess(`已切到「${src.name}」，共 ${r.channels} 个频道`)
    recOpen.value = false
    await load()
  } catch (e: any) {
    toastError(e?.message || '切换失败')
  } finally {
    recBusy.value = ''
  }
}

function timeOf(ts?: number) {
  if (!ts) return ''
  const d = new Date(ts * 1000)
  const pad = (n: number) => String(n).padStart(2, '0')
  return `${pad(d.getHours())}:${pad(d.getMinutes())}`
}

onMounted(async () => {
  await load()
  if (isAdmin.value) void loadCfg()
})

onBeforeUnmount(destroyHls)
</script>

<template>
  <section class="page">
    <header class="hd">
      <div>
        <h1>直播</h1>
      </div>
      <div class="hd-acts">
        <span class="chip">{{ items.length }} 个频道</span>
        <span v-if="hasEPG" class="chip ok">有节目单</span>
        <AppButton v-if="isAdmin" size="sm" variant="primary" @click="openRec">推荐源</AppButton>
        <AppButton v-if="isAdmin" size="sm" :disabled="refreshing" @click="doRefresh">
          {{ refreshing ? '拉取中…' : '重新拉列表' }}
        </AppButton>
        <AppButton v-if="isAdmin" size="sm" @click="cfgOpen = !cfgOpen">
          {{ cfgOpen ? '收起配置' : '配置' }}
        </AppButton>
      </div>
    </header>

    <div v-if="cfgOpen && isAdmin" class="cfg">
      <label class="line">
        <span class="k">播放列表</span>
        <input v-model="cfg.playlist" type="text" placeholder="https://example.com/live.m3u 或 channels.txt" />
      </label>
      <label class="line">
        <span class="k">节目单</span>
        <input v-model="cfg.epg" type="text" placeholder="https://example.com/epg.xml（可留空）" />
      </label>
      <label class="line inline">
        <input v-model="cfg.enabled" type="checkbox" />
        <span>启用直播</span>
      </label>
      <div class="line">
        <AppButton size="sm" variant="primary" :disabled="saving" @click="saveCfg">
          {{ saving ? '保存中…' : '保存' }}
        </AppButton>
      </div>
    </div>

    <div v-if="!enabled" class="empty">
      <p class="big">直播还没开</p>
      <p class="muted">{{ hint || '点右上角「推荐源」挑一条，或者自己填一个播放列表。' }}</p>
      <div v-if="isAdmin" class="empty-acts">
        <AppButton size="sm" variant="primary" @click="openRec">看看推荐源</AppButton>
      </div>
    </div>

    <div v-else class="wrap">
      <aside class="chans">
        <div class="chsearch">
          <input v-model="chanQ" type="search" placeholder="搜频道 / 分组" />
          <span v-if="chanQ" class="chcount num">{{ matchedCount }}</span>
        </div>
        <p v-if="loading" class="muted pad">正在取频道…</p>
        <p v-else-if="!items.length" class="muted pad">{{ hint || '这个列表里没有频道' }}</p>
        <p v-else-if="!matchedCount" class="muted pad">没有匹配「{{ chanQ }}」的频道</p>
        <p v-if="hiddenCount && !loading" class="muted pad">{{ hiddenCount }} 条点播 / 测试条目已隐藏</p>
        <div v-for="[g, list] in groups" :key="g" class="group">
          <p class="gname">{{ g }}</p>
          <button
            v-for="c in list"
            :key="c.id + c.url"
            type="button"
            class="ch"
            :class="{ on: current?.url === c.url }"
            @click="play(c)"
          >
            <img v-if="c.logo" :src="c.logo" alt="" class="logo" loading="lazy" @error="c.logo = ''" />
            <span v-else class="logo fb">{{ c.name.slice(0, 1) }}</span>
            <span class="cname">{{ c.name }}</span>
          </button>
        </div>
      </aside>

      <div class="stage-col">
        <div class="stage">
          <video ref="videoRef" controls playsinline />
          <p v-if="!current" class="overlay">从频道列表选一个开始</p>
          <p v-if="playError" class="overlay">{{ playError }}</p>
        </div>
        <div v-if="current" class="now">
          <div class="now-head">
            <p class="nt">{{ current.name }}</p>
            <p v-if="current.epg?.now" class="cur">
              <span class="dotp" />
              正在播 {{ current.epg.now.title }}
            </p>
            <p v-else-if="!hasEPG" class="muted small">没有节目单</p>
            <span class="grow" />
            <button
              v-if="current.epg?.upcoming?.length"
              type="button"
              class="toggle"
              @click="epgOpen = !epgOpen"
            >
              {{ epgOpen ? '收起节目单' : '节目单' }}
            </button>
          </div>

          <div v-if="current.epg?.now" class="bar">
            <i :style="{ width: Math.min(100, Math.round((current.epg.progress || 0) * 100)) + '%' }" />
          </div>

          <ul v-if="epgOpen && current.epg?.upcoming?.length" class="guide">
            <li v-for="(p, i) in current.epg.upcoming" :key="p.start + p.title" :class="{ cur: i === 0 && !!current.epg.now }">
              <span class="gt num">{{ timeOf(p.start) }}</span>
              <span class="gname">{{ p.title }}</span>
              <span class="gd num">{{ Math.max(1, Math.round((p.stop - p.start) / 60)) }} 分</span>
            </li>
          </ul>
        </div>
      </div>
    </div>

    <div v-if="recOpen" class="mask" @click.self="recOpen = false">
      <div class="modal">
        <header class="mhd">
          <h2>推荐直播源</h2>
          <button type="button" class="x" @click="recOpen = false">✕</button>
        </header>
        <p class="mnote">{{ recNote || '点一条就会写入配置并立即拉取频道。' }}</p>
        <p v-if="recLoading" class="muted pad">正在取清单…</p>
        <ul v-else class="recs">
          <li v-for="s in recItems" :key="s.url" class="rec" :class="{ on: cfg.playlist === s.url }">
            <div class="rbody">
              <p class="rname">
                {{ s.name }}
                <span class="tag">{{ (s.format || 'm3u').toUpperCase() }}</span>
                <span v-if="s.channels" class="tag num">{{ s.channels }} 频道</span>
                <span v-if="cfg.playlist === s.url" class="tag cur">正在用</span>
              </p>
              <p class="rnote">{{ s.note }}</p>
              <p class="rfrom">{{ s.from }}</p>
            </div>
            <AppButton
              size="sm"
              :variant="cfg.playlist === s.url ? 'ghost' : 'primary'"
              :disabled="!!recBusy || refreshing"
              @click="useRec(s)"
            >
              {{ recBusy === s.url ? '切换中…' : cfg.playlist === s.url ? '重新拉取' : '用这个' }}
            </AppButton>
          </li>
        </ul>
        <p class="mfoot">
          清单在 data/recommend_live.json，可自行修改。
        </p>
      </div>
    </div>
  </section>
</template>

<style scoped>
.hd {
  display: flex;
  align-items: flex-start;
  gap: var(--sp-4);
  flex-wrap: wrap;
  margin-bottom: var(--sp-5);
}

.hd h1 {
  margin: 0 0 var(--sp-2);
  font-family: var(--font-serif);
  font-size: var(--fz-h2);
}

.hd p {
  margin: 0;
  max-width: 44em;
  font-size: var(--fz-body-s);
  line-height: 1.7;
}

.hd-acts {
  margin-left: auto;
  display: flex;
  gap: 8px;
  align-items: center;
}

.chip {
  font-size: var(--fz-caption);
  border: 1px solid var(--line);
  border-radius: var(--r-6);
  padding: 1px 7px;
  color: var(--ink-2);
}

.chip.ok {
  color: var(--accent);
  border-color: var(--accent);
  background: var(--accent-soft);
}

.cfg {
  border: 1px solid var(--line);
  border-radius: var(--r-8);
  background: var(--surface);
  padding: var(--sp-4);
  margin-bottom: var(--sp-4);
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.cfg .line {
  display: flex;
  align-items: center;
  gap: 10px;
  font-size: var(--fz-body-s);
}

.cfg .k {
  width: 72px;
  color: var(--ink-2);
  flex: none;
}

.cfg input[type='text'] {
  flex: 1;
  padding: 6px 8px;
  border: 1px solid var(--line);
  border-radius: var(--r-6);
  background: var(--bg, #fff);
  color: inherit;
  font: inherit;
}

.cfg .inline {
  gap: 6px;
}

.hint {
  font-size: var(--fz-caption);
  color: var(--ink-3);
}

.wrap {
  display: grid;
  grid-template-columns: 260px 1fr;
  gap: var(--sp-4);
  align-items: start;
}

.chans {
  border: 1px solid var(--line);
  border-radius: var(--r-8);
  background: var(--surface);
  max-height: 68vh;
  overflow: auto;
  padding: var(--sp-2);
}

/* 搜索框跟着频道栏一起滚会找不到，固定在顶部 */
.chsearch {
  position: sticky;
  top: 0;
  z-index: 2;
  display: flex;
  align-items: center;
  gap: 6px;
  padding: 2px 2px 8px;
  background: var(--surface);
}

.chsearch input {
  flex: 1;
  min-width: 0;
  height: 30px;
  padding: 0 10px;
  border: 1px solid var(--line);
  border-radius: var(--r-6);
  background: var(--surface-2);
  color: var(--ink);
  font-family: inherit;
  font-size: var(--fz-body-s);
}

.chsearch input:focus {
  outline: none;
  border-color: var(--accent);
}

.chcount {
  flex: none;
  font-size: var(--fz-caption);
  color: var(--ink-3);
}

.pad {
  margin: 8px;
  font-size: var(--fz-body-s);
}

.group + .group {
  margin-top: var(--sp-3);
}

.gname {
  margin: 6px 8px 4px;
  font-size: var(--fz-caption);
  color: var(--ink-3);
  letter-spacing: 0.04em;
}

.ch {
  width: 100%;
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 6px 8px;
  border: 0;
  border-radius: var(--r-6);
  background: transparent;
  color: var(--ink-2);
  font-size: var(--fz-body-s);
  cursor: pointer;
  text-align: left;
}

.ch:hover {
  background: var(--surface-2);
}

.ch.on {
  background: var(--accent-soft);
  color: var(--accent);
}

.logo {
  width: 26px;
  height: 26px;
  border-radius: 5px;
  object-fit: contain;
  background: var(--surface-2);
  flex: none;
}

.logo.fb {
  display: flex;
  align-items: center;
  justify-content: center;
  font-size: 12px;
  color: var(--ink-3);
}

.cname {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.stage-col {
  min-width: 0;
}

.stage {
  position: relative;
  background: #000;
  border-radius: var(--r-8);
  overflow: hidden;
  aspect-ratio: 16 / 9;
}

.stage video {
  width: 100%;
  height: 100%;
  display: block;
  background: #000;
}

.overlay {
  position: absolute;
  inset: 0;
  margin: 0;
  display: flex;
  align-items: center;
  justify-content: center;
  background: rgba(0, 0, 0, 0.5);
  color: #ffd7c8;
  font-size: var(--fz-body-s);
}

.now {
  margin-top: var(--sp-3);
  border: 1px solid var(--line);
  border-radius: var(--r-8);
  background: var(--surface);
  padding: var(--sp-3) var(--sp-4);
}

.nt {
  margin: 0;
  display: flex;
  gap: 10px;
  align-items: baseline;
  flex-wrap: wrap;
  font-family: var(--font-serif);
  font-size: var(--fz-body);
}

.now-head {
  display: flex;
  align-items: center;
  gap: var(--sp-3);
  flex-wrap: wrap;
}

.grow {
  flex: 1;
}

.cur {
  margin: 0;
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: var(--fz-body-s);
  color: var(--ink-2);
}

.dotp {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: var(--accent);
  animation: livepulse 1.8s ease-in-out infinite;
}

@keyframes livepulse {
  50% {
    opacity: 0.25;
  }
}

.toggle {
  padding: 3px 10px;
  border: 1px solid var(--line);
  border-radius: 999px;
  background: transparent;
  color: var(--ink-2);
  font-size: var(--fz-caption);
  cursor: pointer;
}

.toggle:hover {
  border-color: var(--ink-3);
  color: var(--ink);
}

/* 节目单：时间 + 节目名 + 时长，正在播的那条高亮 */
.guide {
  list-style: none;
  margin: var(--sp-3) 0 0;
  padding: 0;
  max-height: 230px;
  overflow-y: auto;
  border-top: 1px solid var(--line-2);
}

.guide li {
  display: grid;
  grid-template-columns: 52px minmax(0, 1fr) auto;
  gap: var(--sp-3);
  align-items: baseline;
  padding: 7px 2px;
  border-bottom: 1px solid var(--line-2);
  font-size: var(--fz-body-s);
}

.guide li.cur {
  color: var(--ink);
  font-weight: 600;
}

.guide li.cur .gt {
  color: var(--accent);
}

.gt,
.gd {
  color: var(--ink-3);
  font-size: var(--fz-caption);
}

.gname {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.prog {
  font-family: var(--font-sans);
  font-size: var(--fz-body-s);
  color: var(--ink-2);
}

.small {
  font-size: var(--fz-caption);
  margin: 4px 0 0;
}

.bar {
  position: relative;
  height: 4px;
  border-radius: 2px;
  background: var(--surface-2);
  margin-top: 8px;
  overflow: hidden;
}

.bar i {
  position: absolute;
  inset: 0 auto 0 0;
  background: var(--accent);
  opacity: 0.5;
}

.empty {
  padding: var(--sp-10) 0;
  text-align: center;
}

.empty .big {
  margin: 0 0 var(--sp-2);
  font-family: var(--font-serif);
  font-size: var(--fz-h3);
}

.empty-acts {
  display: flex;
  gap: var(--sp-2);
  justify-content: center;
  margin-top: var(--sp-4);
}

/* 推荐源弹窗 */
.mask {
  position: fixed;
  inset: 0;
  background: rgba(20, 24, 28, 0.45);
  display: flex;
  align-items: center;
  justify-content: center;
  padding: var(--sp-4);
  z-index: 50;
}

.modal {
  width: min(720px, 100%);
  max-height: 82vh;
  display: flex;
  flex-direction: column;
  background: var(--surface);
  border: 1px solid var(--line);
  border-radius: var(--r-10, 10px);
  padding: var(--sp-4) var(--sp-5);
  box-shadow: 0 18px 48px rgba(0, 0, 0, 0.18);
}

.mhd {
  display: flex;
  align-items: center;
  justify-content: space-between;
}

.mhd h2 {
  margin: 0;
  font-family: var(--font-serif);
  font-size: var(--fz-h3);
}

.mhd .x {
  border: 0;
  background: transparent;
  color: var(--ink-3);
  font-size: 15px;
  cursor: pointer;
  padding: 4px 6px;
}

.mnote {
  margin: 6px 0 var(--sp-3);
  font-size: var(--fz-body-s);
  color: var(--ink-2);
}

.recs {
  list-style: none;
  margin: 0;
  padding: 0;
  overflow: auto;
  border-top: 1px solid var(--line);
}

.rec {
  display: flex;
  align-items: center;
  gap: var(--sp-3);
  padding: 10px 4px;
  border-bottom: 1px solid var(--line);
}

.rec.on {
  background: var(--accent-soft);
}

.rbody {
  min-width: 0;
  flex: 1;
}

.rname {
  margin: 0;
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
  font-size: var(--fz-body-s);
  color: var(--ink);
}

.rnote {
  margin: 3px 0 0;
  font-size: var(--fz-caption);
  color: var(--ink-2);
}

.rfrom {
  margin: 2px 0 0;
  font-size: var(--fz-caption);
  color: var(--ink-3);
}

.tag {
  font-size: var(--fz-caption);
  padding: 0 5px;
  border: 1px solid var(--line);
  border-radius: var(--r-6);
  color: var(--ink-3);
  font-weight: 400;
}

.tag.cur {
  color: var(--accent);
  border-color: var(--accent);
  background: var(--accent-soft);
}

.mfoot {
  margin: var(--sp-3) 0 0;
  font-size: var(--fz-caption);
  color: var(--ink-3);
}

@media (max-width: 900px) {
  .wrap {
    grid-template-columns: 1fr;
  }

  .chans {
    max-height: 300px;
  }
}
</style>