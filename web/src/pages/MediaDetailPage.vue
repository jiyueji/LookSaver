<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import AppButton from '../components/AppButton.vue'
import TransferDialog from '../components/TransferDialog.vue'
import PlaylistPicker from '../components/PlaylistPicker.vue'
import {
  createMediaDownload,
  fetchMediaDownload,
  libraryIngest,
  listPlaylists,
  mediaDetail,
  mediaSearch,
  mediaSpeedTest,
  playInfo,
  playLyric,
  imgUrl,
  type MediaDownloadJob,
  type MediaEdition,
  type MediaItem,
  type MediaLineSpeed,
  type PlayInfo
} from '../api/client'
import { toastError, toastInfo, toastSuccess } from '../lib/toast'
import { parseLrc, type LyricLine } from '../lib/lrc'
import LyricView from '../components/LyricView.vue'
import { migrateLegacy, userKey } from '../lib/userKey'
import { canTransfer, driveLabel, platformOf, shareCopyText } from '../utils/shareLink'

const route = useRoute()
const router = useRouter()

const item = ref<MediaItem | null>(null)
const loading = ref(true)
/** 海报挂了就退回文字块，别把破图放出来 */
const posterBroken = ref(false)
const error = ref('')
/** 选中哪条线路，默认选第一条“在线”的 */
const editionIdx = ref(0)
const playing = ref<PlayInfo | null>(null)
const audioRef = ref<HTMLAudioElement | null>(null)
const audioTitle = ref('')
const isPlaying = ref(false)
// 入库：这件作品进影库 / 音仓。幂等，重复点只是刷新条目
const ingesting = ref(false)
const ingested = ref(false)
/** 入库后的音仓条目 id：有歌单时弹窗问一句放哪个 */
const pickerItemId = ref(0)

async function ingest() {
  if (!item.value) return
  ingesting.value = true
  try {
    const r = await libraryIngest(String(item.value.id))
    ingested.value = true
    // 会弹歌单选择时先别报「成功」：等用户选完只提示一次，
    // 否则「入库成功」和「已加入歌单」连着弹，看起来像加了两次。
    let askPlaylist = false
    if (isMusic.value && r.item?.id) {
      try {
        const p = await listPlaylists()
        askPlaylist = (p.items ?? []).length > 0
      } catch {
        /* 拿不到歌单就只入库 */
      }
    }
    if (askPlaylist) {
      pickerItemId.value = r.item.id
      toastInfo('已入库，顺手放进哪个歌单？')
      return
    }
    toastSuccess(
      r.created
        ? `已入库（${r.entries} 条）：去「${isMusic.value ? '音仓' : '影库'}」就能看到`
        : `已在库里，已刷新 ${r.entries} 条`
    )
  } catch (e: any) {
    toastError(e?.message || '入库失败')
  } finally {
    ingesting.value = false
  }
}

const isMusic = computed(() => item.value?.kind === 'music')

function onPicked(_id: number, name: string) {
  pickerItemId.value = 0
  toastSuccess(name === '全部音乐' ? '已入库，留在全部音乐里' : `已入库，并加入「${name}」`)
}

/** 关掉选择器没选歌单：入库本身已经成功，这里补一句体面的收尾 */
function onPickerClose() {
  pickerItemId.value = 0
  toastSuccess('已入库，去音仓的「全部音乐」里就能看到')
}

/* ---------- 线路测速：点一下才知道哪条快 ---------- */

/** 每条线路的测速结果，键是线路下标 */
const speeds = ref<Record<number, MediaLineSpeed>>({})
const speedBusy = ref(false)
/** 建议的默认线路，服务端算好给过来 */
const fastest = ref(-1)

async function testSpeed() {
  if (!item.value || speedBusy.value) return
  speedBusy.value = true
  speeds.value = {}
  try {
    const r = await mediaSpeedTest(String(item.value.id), episodes.value[0]?.idx ?? 0)
    const map: Record<number, MediaLineSpeed> = {}
    for (const s of r.lines) map[s.edition] = s
    speeds.value = map
    fastest.value = r.fastest
    if (r.fastest < 0) {
      toastInfo('这次没测出能用的线路，源站可能都在忙，过会儿再试')
    } else {
      toastSuccess(`最快：第 ${r.fastest + 1} 条 · ${r.lines[r.fastest]?.provider}（${fmtMs(r.lines[r.fastest]?.latencyMs)}）`)
    }
  } catch (e: any) {
    toastError(e?.message || '测速失败')
  } finally {
    speedBusy.value = false
  }
}

/** 切到最快的那条线路，集数保持不变 */
function useFastest() {
  if (fastest.value < 0) return
  editionIdx.value = fastest.value
  toastInfo(`已切到 ${item.value?.editions[fastest.value]?.provider}`)
}

function fmtMs(ms?: number) {
  if (!ms || ms <= 0) return '—'
  if (ms < 1000) return `${ms}ms`
  return `${(ms / 1000).toFixed(1)}s`
}

function speedClass(i: number) {
  const s = speeds.value[i]
  if (!s) return ''
  if (!s.ok) return 'bad'
  if (i === fastest.value) return 'best'
  return 'ok'
}

const edition = computed<MediaEdition | null>(() => item.value?.editions?.[editionIdx.value] ?? null)

const episodes = computed(() => edition.value?.episodes ?? [])

/**
 * 同一部片常被采集站拆成好几条「线路」，其实只是同一家的不同镜像域名：
 * 标题、画质、集数都一样，只有 note 里的 hnyun / hnm3u8 不同。
 * 默认按「provider + 画质 + 集数」收成一组，别让 11 条里 7 条是重复的。
 */
const expandEditions = ref(false)

// 采集站的 provider 常带「1-心魔在线·❤」这类前缀和装饰符，
// 同一个源因此被当成两三家，归并和展示都先洗干净
function providerName(ed: MediaEdition) {
  const raw = ed.provider || ''
  const tail = raw.replace(/^.*?[·•]\s*/, '')
  return tail.replace(/[^\p{L}\p{N}]+/gu, ' ').trim() || raw
}

type EditionGroup = { ed: MediaEdition; idx: number; count: number; members: number[]; no: number }

const editionGroups = computed<EditionGroup[]>(() => {
  const list = item.value?.editions ?? []
  const map = new Map<string, EditionGroup>()
  list.forEach((ed, idx) => {
    const key = `${providerName(ed)}|${ed.quality}|${ed.episodes?.length || 0}|${ed.carrier}`
    const hit = map.get(key)
    if (hit) {
      hit.count++
      hit.members.push(idx)
    } else {
      map.set(key, { ed, idx, count: 1, members: [idx], no: 0 })
    }
  })
  // 编号按「看到第几条」来，别出现 1、3、4、5、6 这种跳号
  return [...map.values()].map((g, i) => ({ ...g, no: i + 1 }))
})

const uniqueEditionCount = computed(() => editionGroups.value.length)

const shownEditions = computed<EditionGroup[]>(() => {
  if (expandEditions.value) {
    return (item.value?.editions ?? []).map((ed, idx) => ({ ed, idx, count: 1, members: [idx], no: idx + 1 }))
  }
  return editionGroups.value
})

// 网盘线路的 quality 字段常常就是网盘类型（UC 网盘 / others），
// 后面还会渲染一个网盘标签，只保留真正的清晰度，免得出现「UC 网盘 UC 网盘」
function qualityTag(ed: MediaEdition) {
  const q = ed.quality || ''
  if (ed.carrier === 'netdisk') return /^(原画|4K|8K|\d{3,4}[pP])$/.test(q) ? q : ''
  return q
}

/** 网盘线路：优先挑接了转存驱动的那条，剩下不支持的也留着展示、可复制 */
const netdiskEdition = computed(
  () =>
    item.value?.editions?.find((e) => e.carrier === 'netdisk' && canTransfer(e.shareUrl || '')) ??
    item.value?.editions?.find((e) => e.carrier === 'netdisk') ??
    null
)

const canTransferNetdisk = computed(() => canTransfer(netdiskEdition.value?.shareUrl || ''))

const shareOffers = computed(() =>
  (item.value?.editions ?? [])
    .filter((e) => e.carrier === 'netdisk' && e.shareUrl)
    .map((e) => ({
      driveType: e.driveType || platformOf(e.shareUrl || '') || 'other',
      url: e.shareUrl || '',
      passcode: e.shareCode
    }))
)

/** 「下载」面板：选第几集、看进度、存到本机都在这儿，别让人去任务中心找 */
const dlOpen = ref(false)
const dlEp = ref(1)

const dl = ref<MediaDownloadJob | null>(null)
const dlBusy = ref(false)
const transferOpen = ref(false)
let dlTimer = 0
let dlFails = 0

const kindLabel = computed(() => {
  switch (item.value?.kind) {
    case 'movie':
      return '电影'
    case 'tv':
      return '剧集'
    case 'variety':
      return '综艺'
    case 'anime':
      return '动漫'
    case 'music':
      return '音乐'
  }
  return ''
})

function applyItem(it: MediaItem) {
  posterBroken.value = false
  item.value = it
  // 默认选第一条能直接播的线路，没有就退到第一条
  const live = it.editions.findIndex((e) => e.carrier === 'live')
  editionIdx.value = live >= 0 ? live : 0
}

/** 换作品竞态守卫：快速切换详情时两个 load 并发，先发出的慢响应后回来
 *  会把页面覆盖成上一个作品。只有最新一次 load 才允许写状态。 */
let loadSeq = 0

async function load() {
  const seq = ++loadSeq
  loading.value = true
  error.value = ''
  speeds.value = {}
  fastest.value = -1
  speedBusy.value = false
  const id = String(route.params.id)
  try {
    const fresh = await mediaDetail(id, true)
    if (seq !== loadSeq) return
    applyItem(fresh)
  } catch (e: any) {
    if (seq !== loadSeq) return
    // 搜索结果只在内存缓存里活一小时，刷新或直接开链接会取不到。
    // 有上次的关键词就再搜一遍把缓存填回来，用户不该看到“没有这个作品”。
    // lastq 按账号分家：B 账号不该拿 A 账号的关键词去自动重搜。
    migrateLegacy('looksaver.lastq')
    const q = String(route.query.q || sessionStorage.getItem(userKey('looksaver.lastq')) || '')
    let recovered = false
    if (q) {
      try {
        await mediaSearch(q)
        if (seq !== loadSeq) return
        const fresh = await mediaDetail(id, true)
        if (seq !== loadSeq) return
        applyItem(fresh)
        recovered = true
      } catch {
        /* 还是不行就按失败处理 */
      }
    }
    if (!recovered) error.value = e?.message || '取不到这部作品'
  } finally {
    if (seq === loadSeq) loading.value = false
  }
  if (seq !== loadSeq) return
  if (route.query.open === 'download' && item.value) focusDownload()
  // 从搜索点「在线听」进来：落地就放，不用再找一次按钮
  if (route.query.listen === '1' && isMusic.value && episodes.value.length) {
    void playTrack(episodes.value[0].idx)
  }
}

watch(() => route.params.id, load, { immediate: true })

function openPlayer(ep: number) {
  if (!item.value) return
  router.push({
    name: 'play',
    params: { id: item.value.id },
    query: { e: String(editionIdx.value), ep: String(ep) }
  })
}

/** 音乐：点歌就现解析直链，解析完换 <audio> 的 src */
async function playTrack(idx: number) {
  if (!item.value) return
  try {
    const info = await playInfo(item.value.id, editionIdx.value, idx)
    playing.value = info
    audioTitle.value = info.title
    abCur.value = 0
    abDur.value = 0
    void loadLyric(idx)
    // 直链有时效，每次播放都重新取，缓存到下一首
    requestAnimationFrame(() => {
      const el = audioRef.value
      if (!el) return
      el.src = info.url
      el.volume = abVolume.value
      el.play().then(
        () => (isPlaying.value = true),
        () => {
          isPlaying.value = false
          // 浏览器拦了自动播放（首次进站常见）：等用户第一次点页面时补播一次，
          // 不用让人回头再找播放按钮。
          const retry = () => {
            document.removeEventListener('pointerdown', retry)
            el.play().then(
              () => (isPlaying.value = true),
              () => {}
            )
          }
          document.addEventListener('pointerdown', retry)
        }
      )
    })
  } catch (e: any) {
    toastError(e?.message || '这首歌暂时播放不了')
  }
}

async function copyShare() {
  const ed = netdiskEdition.value
  if (!ed?.shareUrl) {
    toastInfo('这部作品还没有网盘分享')
    return
  }
  const text = shareCopyText(ed.shareUrl, ed.shareCode)
  try {
    await navigator.clipboard.writeText(text)
    toastSuccess(
      canTransferNetdisk.value
        ? '链接已复制，去网盘里粘贴即可转存'
        : `${driveLabel(platformOf(ed.shareUrl))}链接已复制，打开网盘粘贴就能保存`
    )
  } catch {
    toastError('浏览器不允许写剪贴板，请手动复制：' + text)
  }
}

function closeAudio() {
  playing.value = null
  isPlaying.value = false
  lrcOpen.value = false
  lrcLines.value = []
  audioRef.value?.pause()
}

/* ---------- 播放条：自绘控制，原生 controls 样式太旧 ---------- */

const abCur = ref(0)
const abDur = ref(0)
const abVolume = ref(0.9)
let abLastVol = 0.9

watch(abVolume, (v) => {
  if (audioRef.value) audioRef.value.volume = Math.min(1, Math.max(0, v))
})

function abFmt(s: number) {
  if (!s || !isFinite(s) || s < 0) return '00:00'
  const m = Math.floor(s / 60)
  const r = Math.floor(s % 60)
  return `${String(m).padStart(2, '0')}:${String(r).padStart(2, '0')}`
}

function abToggle() {
  const el = audioRef.value
  if (!el) return
  if (el.paused) void el.play().catch(() => {})
  else el.pause()
}

function abSeek(e: Event) {
  const el = audioRef.value
  const v = Number((e.target as HTMLInputElement).value)
  abCur.value = v
  if (el) el.currentTime = v
}

function abMute() {
  if (abVolume.value > 0) {
    abLastVol = abVolume.value
    abVolume.value = 0
  } else {
    abVolume.value = abLastVol || 0.9
  }
}

function onAudioEnded() {
  isPlaying.value = false
}

/** 音乐源的直链会过期，会员曲干脆没有直链——别让播放器静默失败 */
function onAudioError() {
  isPlaying.value = false
  toastError('这首歌没有可播的直链（会员曲或已下架），换一个版本试试')
}

/* ---------- 歌词：跟播放进度一起走，点一句可以跳过去 ---------- */

const lrcOpen = ref(false)
const lrcLines = ref<LyricLine[]>([])
const lrcLoading = ref(false)

async function loadLyric(ep: number) {
  if (!item.value) return
  lrcLines.value = []
  lrcLoading.value = true
  try {
    const r = await playLyric(item.value.id, editionIdx.value, ep)
    lrcLines.value = parseLrc(r.lrc || '')
  } catch {
    // 没歌词不算错误：面板里显示「这首歌没有歌词」就够了
    lrcLines.value = []
  } finally {
    lrcLoading.value = false
  }
}

function seekByLyric(t: number) {
  const el = audioRef.value
  if (!el) return
  el.currentTime = t
  abCur.value = t
  if (el.paused) void el.play().catch(() => {})
}

/* ---------- 下载：先落到服务器，再拉到自己电脑 ---------- */

function openDownload() {
  dlOpen.value = true
  if (!episodes.value.some((e) => e.idx === dlEp.value)) {
    dlEp.value = episodes.value[0]?.idx ?? 1
  }
}

/** 搜索结果卡片上的「下载」直接指到这儿：先切到能下载的线路，再把面板打开 */
function focusDownload() {
  if (!item.value) return
  const di = item.value.editions.findIndex(
    (e) => e.carrier === 'download' && (e.episodes?.length ?? 0) > 0
  )
  if (di >= 0) editionIdx.value = di
  openDownload()
}

async function startDownload(pack = false) {
  if (!item.value || dlBusy.value) return
  const list = episodes.value.map((e) => e.idx)
  if (pack && list.length < 2) {
    toastInfo('这条线路只有一集，直接下这一集就行')
    return
  }
  dlBusy.value = true
  dl.value = null
  try {
    const job = await createMediaDownload(
      item.value.id,
      editionIdx.value,
      pack ? list[0] : dlEp.value,
      pack ? list : undefined
    )
    dl.value = job
    dlFails = 0
    pollDownload()
  } catch (e: any) {
    toastError(e?.message || '排不上这个下载任务')
  } finally {
    dlBusy.value = false
  }
}

/** 任务在服务器上跑，1.2 秒问一次就够；连续失败就退避并停下，别死循环 */
function pollDownload(delay = 1200) {
  window.clearTimeout(dlTimer)
  dlTimer = window.setTimeout(async () => {
    const cur = dl.value
    if (!cur) return
    try {
      const j = await fetchMediaDownload(cur.jobId)
      dlFails = 0
      dl.value = { ...cur, ...j }
      if (j.status === 'done') {
        toastSuccess('下好了，点「保存到本机」拿到文件')
        return
      }
      if (j.status === 'failed') {
        toastError(j.error || '下载失败')
        return
      }
      pollDownload()
    } catch {
      dlFails++
      if (dlFails >= 3) {
        toastError('下载进度暂时查不到，去「任务」里看结果吧')
        return
      }
      pollDownload(Math.min(8000, 1200 * 2 ** dlFails))
    }
  }, delay)
}

/** 大文件不能走 blob 再存，直接让浏览器跟着签名地址流式下 */
function saveDownload() {
  const j = dl.value
  if (!j?.downloadUrl) return
  const a = document.createElement('a')
  a.href = j.downloadUrl
  a.download = j.fileName || 'media'
  document.body.appendChild(a)
  a.click()
  a.remove()
  toastInfo('已开始保存，文件会进浏览器的下载目录')
}

function humanSize(n?: number) {
  if (!n) return ''
  if (n < 1024) return `${n} B`
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`
  if (n < 1024 * 1024 * 1024) return `${(n / 1024 / 1024).toFixed(1)} MB`
  return `${(n / 1024 / 1024 / 1024).toFixed(2)} GB`
}

function openTransfer() {
  if (!netdiskEdition.value?.shareUrl) {
    copyShare()
    return
  }
  transferOpen.value = true
}

onBeforeUnmount(() => {
  audioRef.value?.pause()
  window.clearTimeout(dlTimer)
})
</script>

<template>
  <section v-if="loading" class="state">
    <div class="skeleton" />
    <p class="muted">正在取详情…</p>
  </section>

  <section v-else-if="error" class="state error">
    <p>{{ error }}</p>
    <p class="muted">缓存已过期，回搜索页重新搜一次。</p>
    <AppButton size="sm" @click="router.push('/')">回去重新搜</AppButton>
  </section>

  <template v-else-if="item">
    <div class="crumb">
      <RouterLink to="/">搜索</RouterLink>
      <span>/</span>
      <span>{{ item.title }}</span>
    </div>

    <header class="head">
      <div class="poster">
        <img
          v-if="item.poster && !posterBroken"
          :src="imgUrl(item.poster)"
          :alt="item.title"
          @error="posterBroken = true"
        />
        <div v-else class="poster-fallback">{{ item.title.slice(0, 4) }}</div>
      </div>

      <div class="info">
        <h1>
          {{ item.title }}
          <span class="kind">{{ kindLabel }}</span>
        </h1>
        <p class="meta">
          <span v-if="item.rating" class="score num">★ {{ item.rating.toFixed(1) }}</span>
          <span v-if="item.year" class="num">{{ item.year }}</span>
          <span v-if="item.sub">{{ item.sub }}</span>
        </p>
        <p class="overview">{{ item.overview || '暂无简介' }}</p>

        <div class="acts">
          <AppButton
            v-if="!isMusic && episodes.length"
            variant="primary"
            @click="openPlayer(episodes[0].idx)"
          >
            在线看 · 第 1 集
          </AppButton>
          <AppButton v-else-if="isMusic && episodes.length" variant="primary" @click="playTrack(episodes[0].idx)">
            在线听
          </AppButton>
          <AppButton v-if="canTransferNetdisk" @click="openTransfer">转存网盘</AppButton>
          <AppButton v-else-if="netdiskEdition" @click="copyShare">
            复制链接{{ netdiskEdition?.shareCode ? '和提取码' : '' }}
          </AppButton>
          <AppButton @click="openDownload">{{ isMusic ? '下载这首' : '下载本集' }}</AppButton>
          <!-- 三期：入库之后，这件作品就归影库 / 音仓管了（剧集还能离线播、整季打包） -->
          <AppButton :disabled="ingesting" @click="ingest">
            {{ ingesting ? '入库中…' : ingested ? '已在库里 · 再入库一次' : '入库' }}
          </AppButton>
        </div>
      </div>
    </header>

    <!-- 下载面板：选第几集、看进度、保存到本机，全放在这一块 -->
    <section v-if="dlOpen" class="block dl">
      <div class="block-head">
        <h2>{{ isMusic ? '下载这首歌' : '下载这一集' }}</h2>
        <span class="muted">{{ edition?.provider }} · {{ edition?.quality }}</span>
      </div>

      <div class="dl-pick">
        <label v-if="!isMusic" class="pick">
          <span>集数</span>
          <select v-model.number="dlEp">
            <option v-for="ep in episodes" :key="ep.idx" :value="ep.idx">
              {{ String(ep.idx).padStart(2, '0') }} · {{ ep.title }}
            </option>
          </select>
        </label>
        <AppButton
          variant="primary"
          size="sm"
          :disabled="dlBusy || dl?.status === 'running' || dl?.status === 'queued'"
          @click="startDownload()"
        >
          {{ dlBusy ? '排队中…' : dl?.status === 'running' || dl?.status === 'queued' ? '下载中…' : '下载这一集' }}
        </AppButton>
        <AppButton
          v-if="!isMusic && episodes.length > 1"
          size="sm"
          :disabled="dlBusy || dl?.status === 'running' || dl?.status === 'queued'"
          @click="startDownload(true)"
        >
          整季打包（{{ episodes.length }} 集）
        </AppButton>
        <button class="link" type="button" @click="dlOpen = false">收起</button>
      </div>

      <template v-if="dl">
        <div v-if="dl.status === 'queued' || dl.status === 'running'" class="dl-bar">
          <i :style="{ width: Math.max(4, dl.progress || 0) + '%' }" />
          <span class="num">{{ dl.progress || 0 }}%</span>
        </div>
        <p v-if="dl.pack && (dl.status === 'running' || dl.status === 'queued')" class="dl-tip muted">
          整季 {{ dl.total }} 集，完成后打包成 zip，后台进行。
        </p>

        <p v-if="dl.status === 'done'" class="dl-done">
          <span class="dn">{{ dl.fileName }}</span>
          <span v-if="dl.fileSize" class="num">{{ humanSize(dl.fileSize) }}</span>
          <span v-if="dl.serverPath">服务器：<code>{{ dl.serverPath }}</code></span>
        </p>

        <p v-if="dl.status === 'done' && dl.missing && dl.missing.length" class="dl-warn">
          有 {{ dl.missing.length }} 集没下下来：{{ dl.missing.join('、') }}。换条线路再下一次。
        </p>

        <p v-if="dl.status === 'failed'" class="dl-err">{{ dl.error || '下载失败，换一条线路试试' }}</p>

        <div class="dl-acts">
          <AppButton v-if="dl.status === 'done' && dl.downloadUrl" size="sm" variant="primary" @click="saveDownload">
            保存到本机
          </AppButton>
          <AppButton v-if="dl.status === 'done'" size="sm" @click="router.push('/tasks')">去任务中心</AppButton>
          <AppButton v-if="dl.status === 'failed'" size="sm" @click="startDownload()">重试</AppButton>
        </div>
      </template>

      <p class="dl-tip muted">
        文件先存到服务器 <code>data/downloads</code>，再点「保存到本机」。
      </p>
    </section>

    <section class="block">
      <div class="block-head">
        <h2>{{ isMusic ? '音源' : '播放线路' }}</h2>
        <span class="muted">
          {{ item.editions.length }} 条<template v-if="uniqueEditionCount < item.editions.length"> · {{ uniqueEditionCount }} 组同源</template>
        </span>
        <span class="head-gap" />
        <AppButton
          v-if="!isMusic && uniqueEditionCount < item.editions.length"
          size="sm"
          @click="expandEditions = !expandEditions"
        >
          {{ expandEditions ? '收起重复' : '展开重复' }}
        </AppButton>
        <template v-if="!isMusic && item.editions.length > 1">
          <AppButton size="sm" :disabled="speedBusy" @click="testSpeed">
            {{ speedBusy ? '测速中…' : speeds && Object.keys(speeds).length ? '再测一次' : '测速' }}
          </AppButton>
          <AppButton v-if="fastest >= 0" size="sm" variant="primary" @click="useFastest">
            用最快线路
          </AppButton>
        </template>
      </div>
      <p v-if="fastest >= 0" class="speed-tip">
        最快：{{ item.editions[fastest] ? providerName(item.editions[fastest]) : '' }} · {{ item.editions[fastest]?.quality }} ·
        <span class="num">{{ fmtMs(speeds[fastest]?.latencyMs) }}</span>
      </p>
      <ul class="lines">
        <li
          v-for="g in shownEditions"
          :key="g.ed.id + '-' + g.idx"
          class="line"
          :class="{ on: g.members.includes(editionIdx) }"
          role="button"
          tabindex="0"
          :aria-pressed="g.members.includes(editionIdx)"
          @click="editionIdx = g.idx"
          @keydown.enter="editionIdx = g.idx"
        >
          <span class="idx num">{{ g.no }}</span>
          <div class="line-body">
            <p class="line-title">
              <span>{{ providerName(g.ed) }}</span>
              <span v-if="qualityTag(g.ed)" class="tag">{{ qualityTag(g.ed) }}</span>
              <span class="tag carrier">{{
                g.ed.carrier === 'live'
                  ? '在线'
                  : g.ed.carrier === 'netdisk'
                    ? canTransfer(g.ed.shareUrl || '')
                      ? '可转存'
                      : driveLabel(g.ed.driveType || platformOf(g.ed.shareUrl || ''))
                    : '可下载'
              }}</span>
              <span v-if="g.count > 1" class="tag">同源 ×{{ g.count }}</span>
            </p>
            <p class="line-note">{{ g.ed.note }}</p>
          </div>
          <span v-if="speeds[g.idx]?.ok && g.members.includes(fastest)" class="fastest-tag">最快</span>
          <span v-if="speeds[g.idx]" class="spd" :class="speedClass(g.idx)" :title="speeds[g.idx].error || ''">
            {{ speeds[g.idx].ok ? fmtMs(speeds[g.idx].latencyMs) : '连不上' }}
          </span>
          <span class="line-act">
            {{ g.ed.episodes?.length ? `${g.ed.episodes.length} 集` : '' }}
          </span>
        </li>
      </ul>
    </section>

    <section v-if="!isMusic" class="block">
      <div class="block-head">
        <h2>选集</h2>
        <span class="muted">{{ edition?.provider }} · {{ episodes.length }} 集</span>
      </div>
      <div class="eps">
        <button
          v-for="ep in episodes"
          :key="ep.idx"
          type="button"
          class="ep num"
          :title="ep.title"
          @click="openPlayer(ep.idx)"
        >
          {{ String(ep.idx).padStart(2, '0') }}
        </button>
      </div>
      <p v-if="!episodes.length" class="muted">这条线路没有可播的剧集，换一条试试。</p>
    </section>

    <section v-else class="block">
      <div class="block-head">
        <h2>曲目</h2>
        <span class="muted">{{ edition?.provider }} · {{ edition?.quality }}</span>
      </div>
      <ul class="tracks">
        <li v-for="ep in episodes" :key="ep.idx" class="track" @click="playTrack(ep.idx)">
          <span class="tn num">{{ String(ep.idx).padStart(2, '0') }}</span>
          <span class="tt">{{ ep.title }}</span>
          <span class="tq">{{ edition?.provider }}</span>
          <span class="td num">{{ ep.duration ? `${Math.floor(ep.duration / 60)}:${String(ep.duration % 60).padStart(2, '0')}` : '—' }}</span>
        </li>
      </ul>
    </section>

    <TransferDialog
      v-if="transferOpen"
      :title="item.title"
      :share-url="netdiskEdition?.shareUrl"
      :passcode="netdiskEdition?.shareCode"
      :offers="shareOffers"
      @close="transferOpen = false"
    />
  </template>

  <!-- 歌词面板：从播放条里展开，收起时不占位置 -->
  <div v-if="playing && playing.mode === 'audio' && lrcOpen" class="lrc-panel">
    <div class="lrc-head">
      <p class="lrc-t">歌词 · {{ audioTitle }}</p>
      <button class="lrc-x" type="button" @click="lrcOpen = false">收起</button>
    </div>
    <p v-if="lrcLoading" class="lrc-tip">正在取歌词…</p>
    <LyricView
      v-else
      :lines="lrcLines"
      :cur="abCur"
      :height="240"
      placeholder="这首歌没有歌词，可能是纯音乐或源站还没收录"
      @seek="seekByLyric"
    />
  </div>

  <!-- 音乐播放条：只在音乐详情里出现，切页就停 -->
  <div v-if="playing && playing.mode === 'audio'" class="audiobar">
    <audio
      ref="audioRef"
      :src="playing.url"
      autoplay
      @play="isPlaying = true"
      @pause="isPlaying = false"
      @ended="onAudioEnded"
      @error="onAudioError"
      @timeupdate="abCur = audioRef?.currentTime ?? 0"
      @loadedmetadata="abDur = audioRef?.duration ?? 0"
    />

    <div class="pb-art">
      <div class="pb-cover" :class="{ spin: isPlaying }">♪</div>
      <!-- 播放时跳动的音柱，暂停就停住 -->
      <span class="pb-eq" :class="{ on: isPlaying }" aria-hidden="true">
        <i /><i /><i /><i />
      </span>
    </div>

    <div class="ab-text">
      <p class="ab-title">{{ audioTitle }}</p>
      <p class="ab-sub">{{ item?.title }} · {{ playing.quality }}</p>
    </div>

    <button class="pb-ic main" type="button" :title="isPlaying ? '暂停' : '播放'" @click="abToggle">
      {{ isPlaying ? '❚❚' : '▶' }}
    </button>

    <div class="pb-prog">
      <span class="pb-tm num">{{ abFmt(abCur) }}</span>
      <input
        class="pb-seek"
        type="range"
        min="0"
        :max="Math.max(abDur, 1)"
        step="0.5"
        :value="abCur"
        :style="{ '--p': abDur ? `${(abCur / abDur) * 100}%` : '0%' }"
        @input="abSeek"
      />
      <span class="pb-tm num">{{ abFmt(abDur) }}</span>
    </div>

    <button
      class="ab-lrc"
      type="button"
      :class="{ on: lrcOpen }"
      :title="lrcOpen ? '收起歌词' : '看歌词'"
      @click="lrcOpen = !lrcOpen"
    >
      歌词
    </button>

    <div class="pb-vol">
      <button class="pb-ic sm" type="button" :title="abVolume ? '静音' : '取消静音'" @click="abMute">
        {{ abVolume ? '🔊' : '🔇' }}
      </button>
      <input
        v-model.number="abVolume"
        class="pb-vrange"
        type="range"
        min="0"
        max="1"
        step="0.02"
        :style="{ '--p': `${abVolume * 100}%` }"
      />
    </div>

    <button class="ab-x" type="button" title="关闭" @click="closeAudio">✕</button>
  </div>

  <!-- 音乐入库后选歌单：不叠在详情页里，走统一弹窗 -->
  <PlaylistPicker
    v-if="pickerItemId"
    :item-id="pickerItemId"
    title="加入歌单"
    @close="onPickerClose"
    @added="onPicked"
  />
</template>

<style scoped>
.crumb {
  display: flex;
  gap: 8px;
  align-items: center;
  font-size: var(--fz-body-s);
  color: var(--ink-3);
  margin-bottom: var(--sp-6);
}

.crumb a {
  color: var(--ink-3);
}

.crumb a:hover {
  color: var(--accent);
}

.head {
  display: grid;
  grid-template-columns: 196px 1fr;
  gap: var(--sp-6);
}

.poster {
  width: 196px;
  height: 268px;
  border-radius: var(--r-8);
  overflow: hidden;
  background: var(--surface-2);
  border: 1px solid var(--line);
}

.poster img {
  width: 100%;
  height: 100%;
  object-fit: cover;
  display: block;
}

.poster-fallback {
  width: 100%;
  height: 100%;
  display: flex;
  align-items: center;
  justify-content: center;
  background: linear-gradient(150deg, #22303a, #5d7a74);
  color: #fff;
  font-family: var(--font-serif);
  letter-spacing: 0.1em;
}

.info h1 {
  margin: 0 0 var(--sp-3);
  font-family: var(--font-serif);
  font-size: 30px;
  font-weight: 700;
  display: flex;
  align-items: baseline;
  gap: 10px;
}

.kind {
  font-family: var(--font-sans);
  font-size: 12px;
  font-weight: 400;
  color: var(--ink-2);
  border: 1px solid var(--line);
  border-radius: var(--r-6);
  padding: 1px 7px;
}

.meta {
  display: flex;
  gap: 12px;
  flex-wrap: wrap;
  margin: 0 0 var(--sp-3);
  font-size: var(--fz-body-s);
  color: var(--ink-2);
}

.score {
  color: #9a7b1f;
}

.overview {
  margin: 0 0 var(--sp-5);
  color: var(--ink-2);
  line-height: 1.8;
  max-width: 62em;
}

.acts {
  display: flex;
  gap: var(--sp-2);
  flex-wrap: wrap;
}

.block {
  margin-top: var(--sp-8);
}

.dl {
  padding: var(--sp-4) 0 0;
  border-top: 1px dashed var(--line, rgba(0, 0, 0, 0.1));
}

.dl-pick {
  display: flex;
  gap: var(--sp-2);
  align-items: center;
  flex-wrap: wrap;
  margin-top: var(--sp-3);
}

.dl-pick .pick {
  display: flex;
  gap: 6px;
  align-items: center;
  font-size: var(--fz-body-s);
}

.dl-pick select {
  max-width: 260px;
  padding: 6px 8px;
  border: 1px solid var(--line, rgba(0, 0, 0, 0.14));
  border-radius: 6px;
  background: var(--bg, #fff);
  color: inherit;
  font: inherit;
}

.dl-bar {
  position: relative;
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  margin-top: var(--sp-3);
  height: 22px;
  border-radius: 11px;
  background: var(--bg-soft, rgba(0, 0, 0, 0.06));
  overflow: hidden;
}

.dl-bar i {
  position: absolute;
  inset: 0 auto 0 0;
  background: var(--brand, #2f6b5f);
  opacity: 0.25;
  transition: width 0.4s ease;
}

.dl-bar .num {
  position: relative;
  margin-left: 10px;
  font-size: var(--fz-body-s);
}

.dl-done {
  display: flex;
  gap: var(--sp-2);
  flex-wrap: wrap;
  align-items: baseline;
  margin-top: var(--sp-3);
  font-size: var(--fz-body-s);
}

.dl-done .dn {
  font-weight: 600;
}

.dl-err {
  margin-top: var(--sp-3);
  color: var(--danger, #b3261e);
  font-size: var(--fz-body-s);
}

.dl-warn {
  margin-top: var(--sp-3);
  padding: 8px 10px;
  border-radius: 6px;
  background: rgba(201, 162, 39, 0.12);
  color: #7a5d0f;
  font-size: var(--fz-body-s);
  line-height: 1.6;
}

.dl-acts {
  display: flex;
  gap: var(--sp-2);
  margin-top: var(--sp-3);
}

.dl-tip {
  margin-top: var(--sp-3);
  font-size: var(--fz-body-s);
}

.dl-tip code,
.dl-done code {
  font-size: 0.92em;
}

.block-head {
  display: flex;
  align-items: baseline;
  gap: var(--sp-3);
  margin-bottom: var(--sp-3);
}

.block-head h2 {
  margin: 0;
  font-family: var(--font-serif);
  font-size: var(--fz-h3);
}

.head-gap {
  flex: 1;
}

.speed-tip {
  margin: -4px 0 var(--sp-3);
  font-size: var(--fz-body-s);
  color: var(--ink-2);
}

.spd {
  flex: none;
  font-size: var(--fz-caption);
  padding: 1px 6px;
  border-radius: var(--r-6);
  border: 1px solid transparent;
  font-variant-numeric: tabular-nums;
}

.spd.ok {
  color: var(--ink-2);
  border-color: var(--line);
}

.spd.best {
  color: #1f6b4a;
  background: rgba(47, 107, 95, 0.12);
  border-color: rgba(47, 107, 95, 0.35);
}

.spd.bad {
  color: #a4402f;
  background: rgba(164, 64, 47, 0.1);
}

/* 最快那条：单独一个标签，因为光靠边框颜色差不够明显 */
.fastest-tag {
  flex: none;
  font-size: var(--fz-caption);
  padding: 1px 6px;
  border-radius: var(--r-6);
  color: #fff;
  background: var(--brand, #2f6b5f);
}

.lines {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.line {
  display: flex;
  align-items: center;
  gap: var(--sp-3);
  padding: var(--sp-3) var(--sp-4);
  border: 1px solid var(--line);
  border-radius: var(--r-8);
  background: var(--surface);
  cursor: pointer;
}

.line:focus-visible {
  outline: 2px solid var(--accent);
  outline-offset: 1px;
}

.line.on {
  border-color: var(--accent);
  background: var(--accent-soft);
}

.idx {
  width: 22px;
  height: 22px;
  border-radius: 50%;
  display: flex;
  align-items: center;
  justify-content: center;
  font-size: 11px;
  color: var(--ink-2);
  background: var(--surface-2);
  border: 1px solid var(--line);
  flex: none;
}

.line-body {
  min-width: 0;
  flex: 1;
}

.line-title {
  margin: 0;
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: var(--fz-body);
  font-weight: 600;
}

.tag {
  font-weight: 400;
  font-size: 11px;
  color: var(--ink-2);
  border: 1px solid var(--line);
  border-radius: var(--r-6);
  padding: 0 5px;
  line-height: 17px;
}

.tag.carrier {
  color: var(--accent);
  border-color: transparent;
  background: var(--accent-soft);
}

.line-note {
  margin: 2px 0 0;
  font-size: var(--fz-caption);
  color: var(--ink-3);
}

.line-act {
  font-size: var(--fz-caption);
  color: var(--ink-3);
}

.eps {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
}

.ep {
  min-width: 46px;
  height: 34px;
  border-radius: var(--r-6);
  border: 1px solid var(--line);
  background: var(--surface);
  color: var(--ink-2);
  font-size: 13px;
  cursor: pointer;
}

.ep:hover {
  border-color: var(--accent);
  color: var(--accent);
}

.tracks {
  list-style: none;
  margin: 0;
  padding: 0;
  border: 1px solid var(--line);
  border-radius: var(--r-8);
  overflow: hidden;
}

.track {
  display: grid;
  grid-template-columns: 40px 1fr 120px 60px;
  gap: var(--sp-3);
  padding: 10px var(--sp-4);
  font-size: var(--fz-body-s);
  border-bottom: 1px solid var(--line-2);
  cursor: pointer;
}

.track:last-child {
  border-bottom: 0;
}

.track:hover {
  background: var(--accent-soft);
}

.tn {
  color: var(--ink-3);
}

.tq,
.td {
  color: var(--ink-3);
  text-align: right;
}

.audiobar {
  position: fixed;
  left: 0;
  right: 0;
  bottom: 0;
  z-index: 40;
  display: flex;
  align-items: center;
  gap: var(--sp-4);
  height: 74px;
  padding: 0 var(--sp-5);
  background: color-mix(in srgb, var(--surface) 94%, transparent);
  backdrop-filter: blur(14px) saturate(1.4);
  border-top: 1px solid var(--line);
  box-shadow: 0 -8px 28px rgba(24, 32, 30, 0.08);
}

.audiobar audio {
  display: none;
}

.pb-art {
  position: relative;
  flex: none;
}

.pb-cover {
  flex: none;
  width: 42px;
  height: 42px;
  border-radius: 12px;
  display: grid;
  place-items: center;
  font-size: 18px;
  color: #fff;
  background: linear-gradient(135deg, var(--accent), #7ba79a);
  box-shadow: 0 4px 12px rgba(45, 96, 86, 0.28);
}

.pb-cover.spin {
  animation: pbbreathe 2.8s ease-in-out infinite;
}

@keyframes pbbreathe {
  0%,
  100% {
    transform: scale(1);
  }
  50% {
    transform: scale(1.06);
  }
}

/* 音柱：四根不等高的竖条，播放时错峰抖动 */
.pb-eq {
  position: absolute;
  right: -6px;
  bottom: -4px;
  display: flex;
  align-items: flex-end;
  gap: 2px;
  height: 14px;
  padding: 2px 3px;
  border-radius: 5px;
  background: var(--surface);
  box-shadow: 0 1px 4px rgba(24, 32, 30, 0.18);
}

.pb-eq i {
  width: 2px;
  height: 3px;
  border-radius: 1px;
  background: var(--accent);
  transform-origin: bottom;
}

.pb-eq.on i {
  animation: pbeq 900ms ease-in-out infinite;
}

.pb-eq.on i:nth-child(1) {
  animation-delay: 0ms;
}
.pb-eq.on i:nth-child(2) {
  animation-delay: 160ms;
}
.pb-eq.on i:nth-child(3) {
  animation-delay: 320ms;
}
.pb-eq.on i:nth-child(4) {
  animation-delay: 80ms;
}

@keyframes pbeq {
  0%,
  100% {
    height: 3px;
  }
  50% {
    height: 10px;
  }
}

/* 歌词按钮 */
.ab-lrc {
  flex: none;
  height: 28px;
  padding: 0 12px;
  border: 1px solid var(--line);
  border-radius: 999px;
  background: transparent;
  color: var(--ink-2);
  font-size: 12px;
  cursor: pointer;
  transition: all 140ms ease;
}

.ab-lrc:hover {
  border-color: var(--accent);
  color: var(--accent);
}

.ab-lrc.on {
  border-color: var(--accent);
  background: var(--accent-soft);
  color: var(--accent);
}

/* 歌词面板：贴在播放条上方的一张小卡，不铺满整屏 */
.lrc-panel {
  position: fixed;
  left: 50%;
  bottom: 88px;
  transform: translateX(-50%);
  z-index: 39;
  width: min(760px, calc(100vw - 48px));
  max-height: 52vh;
  padding: 14px 18px 8px;
  border: 1px solid var(--line);
  border-radius: 16px;
  background: color-mix(in srgb, var(--surface) 98%, transparent);
  backdrop-filter: blur(16px) saturate(1.4);
  box-shadow: 0 18px 48px rgba(24, 32, 30, 0.16);
  animation: lrcin 180ms ease;
  overflow: hidden;
}

@keyframes lrcin {
  from {
    opacity: 0;
    transform: translateX(-50%) translateY(10px);
  }
}

.lrc-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--sp-3);
  padding-bottom: 6px;
  border-bottom: 1px solid var(--line-2);
}

.lrc-t {
  margin: 0;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-size: 12px;
  letter-spacing: 0.06em;
  color: var(--ink-2);
}

.lrc-x {
  flex: none;
  height: 24px;
  padding: 0 10px;
  border: 1px solid var(--line);
  border-radius: 999px;
  background: transparent;
  color: var(--ink-3);
  font-size: 12px;
  cursor: pointer;
  transition: all 140ms ease;
}

.lrc-x:hover {
  border-color: var(--accent);
  color: var(--accent);
}

.lrc-tip {
  margin: 0;
  padding: var(--sp-6) 0;
  text-align: center;
  color: var(--ink-3);
  font-size: var(--fz-body-s);
}

.ab-text {
  flex: 1 1 160px;
  min-width: 0;
}

.ab-title {
  margin: 0;
  font-family: var(--font-serif);
  font-size: var(--fz-body-s);
  font-weight: 500;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.ab-sub {
  margin: 3px 0 0;
  font-size: 11px;
  color: var(--ink-3);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.pb-ic {
  flex: none;
  width: 30px;
  height: 30px;
  display: grid;
  place-items: center;
  border: 0;
  border-radius: 50%;
  background: transparent;
  color: var(--ink-2);
  font-size: 13px;
  line-height: 1;
  cursor: pointer;
  transition: background 120ms ease, color 120ms ease;
}

.pb-ic:hover {
  background: var(--surface-2);
  color: var(--ink);
}

.pb-ic.main {
  width: 38px;
  height: 38px;
  background: var(--accent);
  color: var(--accent-ink);
  font-size: 12px;
  box-shadow: 0 3px 10px rgba(45, 96, 86, 0.3);
}

.pb-ic.main:hover {
  background: #285c52;
  color: var(--accent-ink);
}

.pb-ic.sm {
  width: 24px;
  height: 24px;
  font-size: 12px;
}

.pb-prog {
  flex: 2 1 260px;
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
}

.pb-tm {
  flex: none;
  font-size: 11px;
  color: var(--ink-3);
  font-variant-numeric: tabular-nums;
}

.pb-seek,
.pb-vrange {
  -webkit-appearance: none;
  appearance: none;
  height: 4px;
  border-radius: 999px;
  background: linear-gradient(
    to right,
    var(--accent) 0,
    var(--accent) var(--p, 0%),
    var(--line) var(--p, 0%),
    var(--line) 100%
  );
  cursor: pointer;
  outline: none;
}

.pb-seek {
  flex: 1;
  min-width: 60px;
}

.pb-vrange {
  width: 72px;
  flex: none;
}

.pb-seek::-webkit-slider-thumb,
.pb-vrange::-webkit-slider-thumb {
  -webkit-appearance: none;
  width: 12px;
  height: 12px;
  border-radius: 50%;
  background: #fff;
  border: 2px solid var(--accent);
  box-shadow: 0 1px 4px rgba(24, 32, 30, 0.2);
  transition: transform 120ms ease;
}

.pb-seek:hover::-webkit-slider-thumb,
.pb-vrange:hover::-webkit-slider-thumb {
  transform: scale(1.2);
}

.pb-vol {
  flex: none;
  display: flex;
  align-items: center;
  gap: 6px;
}

.ab-x {
  flex: none;
  border: 1px solid var(--line);
  background: transparent;
  color: var(--ink-3);
  width: 28px;
  height: 28px;
  border-radius: 50%;
  cursor: pointer;
}

.ab-x:hover {
  border-color: var(--ink-3);
  color: var(--ink);
}

@media (max-width: 900px) {
  .audiobar {
    gap: var(--sp-2);
    padding: 0 var(--sp-3);
  }

  .pb-cover,
  .pb-vol,
  .ab-sub {
    display: none;
  }

  .pb-prog {
    flex: 1 1 auto;
  }
}
</style>