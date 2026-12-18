<script setup lang="ts">
// 音仓：自己收进来的音乐 + 歌单 + 一个底部播放条。
//
// 「全部音乐」不是真歌单，而是 kind='music' 的全部作品；
// 下面的歌单是自己建的（P1 才接外部清单导入）。缺文件的曲目会灰掉，
// 点不动，但给一个「去搜索」的出口 —— 这是全站统一的处理方式。
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import AppButton from '../components/AppButton.vue'
import ActivityBar from '../components/ActivityBar.vue'
import AppDialog from '../components/AppDialog.vue'
import EmptyState from '../components/EmptyState.vue'
import PlaylistPicker from '../components/PlaylistPicker.vue'
import LyricView from '../components/LyricView.vue'
import {
  libraryList,
  libraryPlay,
  libraryDownload,
  libraryLyric,
  imgUrl,
  listPlaylists,
  createPlaylist,
  deletePlaylist,
  playlistTracks,
  addPlaylistTrack,
  removePlaylistTrack,
  renamePlaylist,
  reorderPlaylist,
  importPlaylist,
  mediaSearch,
  libraryIngest,
  type LibraryItem,
  type PlaylistRow
} from '../api/client'
import { toastError, toastSuccess, toastInfo } from '../lib/toast'
import { activeLine, parseLrc, type LyricLine } from '../lib/lrc'

const router = useRouter()

const items = ref<LibraryItem[]>([])
const playlists = ref<PlaylistRow[]>([])
const current = ref<number | 'all'>('all')
const loading = ref(true)
const q = ref('')
/** 「全部音乐」的总数：items 会被歌单替换，不能拿它当分母，否则切歌单就变 0 */
const allCount = ref(0)

// 播放器
const audioRef = ref<HTMLAudioElement | null>(null)
const playingId = ref<number>(0)
const playingTitle = ref('')
const audioUrl = ref('')
const playing = ref(false)
/** 进页面自动续播上次那首失败时不用弹提示，只有用户自己点的才说明原因 */
let userPlayed = false
const volume = ref(0.9)
/** 播放条进度：秒 */
const cur = ref(0)
const dur = ref(0)

/* 随机 / 循环：跟网易云一样，按钮就在播放条上，状态记在本机 */
type RepeatMode = 'off' | 'one' | 'all'
const shuffle = ref(localStorage.getItem('looksaver.musicShuffle') === '1')
const repeat = ref<RepeatMode>((localStorage.getItem('looksaver.musicRepeat') as RepeatMode) || 'all')

function toggleShuffle() {
  shuffle.value = !shuffle.value
  try {
    localStorage.setItem('looksaver.musicShuffle', shuffle.value ? '1' : '0')
  } catch {
    /* 隐私模式存不上也不影响这一轮播放 */
  }
}

function cycleRepeat() {
  const order: RepeatMode[] = ['all', 'one', 'off']
  repeat.value = order[(order.indexOf(repeat.value) + 1) % order.length]
  try {
    localStorage.setItem('looksaver.musicRepeat', repeat.value)
  } catch {
    /* ignore */
  }
}

const repeatLabel = computed(() => ({ all: '列表循环', one: '单曲循环', off: '不循环' })[repeat.value])

// 歌词
const lrcOpen = ref(false)
const lrcLoading = ref(false)
const lrcLines = ref<LyricLine[]>([])

watch(
  () => volume.value,
  (v) => {
    if (audioRef.value) audioRef.value.volume = Math.min(1, Math.max(0, v))
  }
)

const visible = computed(() => {
  const kw = q.value.trim().toLowerCase()
  if (!kw) return items.value
  return items.value.filter((it) =>
    [it.title, it.subtitle].some((s) => (s || '').toLowerCase().includes(kw))
  )
})

const currentName = computed(() => {
  if (current.value === 'all') return '全部音乐'
  return playlists.value.find((p) => p.id === current.value)?.name ?? '歌单'
})

async function loadAll() {
  loading.value = true
  try {
    const [r, p] = await Promise.all([libraryList({ kind: 'music', limit: 500 }), listPlaylists()])
    const all = r.items ?? []
    allCount.value = all.length
    // 只有在「全部音乐」时才用全量替换列表，否则保持当前歌单不动
    if (current.value === 'all') items.value = all
    playlists.value = p.items ?? []
  } catch (e: any) {
    toastError(e?.message || '音仓读取失败')
  } finally {
    loading.value = false
  }
}

async function pick(id: number | 'all') {
  current.value = id
  if (id === 'all') {
    await loadAll()
    return
  }
  try {
    const r = await playlistTracks(id)
    items.value = r.items ?? []
  } catch (e: any) {
    toastError(e?.message || '读取歌单失败')
  }
}

/* ---------- 新建歌单（弹窗，不用 window.prompt） ---------- */
const createOpen = ref(false)
const createName = ref('')
const creating = ref(false)
const createErr = ref('')

function newPlaylist() {
  createName.value = ''
  createErr.value = ''
  createOpen.value = true
}

async function submitCreate() {
  const name = createName.value.trim()
  if (!name) {
    createErr.value = '给歌单起个名字'
    return
  }
  creating.value = true
  createErr.value = ''
  try {
    const r = await createPlaylist(name)
    createOpen.value = false
    await loadAll()
    await pick(r.id)
    toastSuccess('歌单建好了')
  } catch (e: any) {
    createErr.value = e?.message || '建歌单失败'
  } finally {
    creating.value = false
  }
}

/* ---------- 删歌单：先问一句，走弹窗 ---------- */
const dropTarget = ref<PlaylistRow | null>(null)
const dropping = ref(false)

function askDrop(p: PlaylistRow) {
  dropTarget.value = p
}

async function doDrop() {
  const p = dropTarget.value
  if (!p) return
  dropping.value = true
  try {
    await deletePlaylist(p.id)
    if (current.value === p.id) current.value = 'all'
    dropTarget.value = null
    await loadAll()
    if (current.value === 'all') await pick('all')
    toastSuccess('歌单删了，歌还在音仓里')
  } catch (e: any) {
    toastError(e?.message || '删歌单失败')
  } finally {
    dropping.value = false
  }
}

/* ---------- 歌单改名 ---------- */
// 就地改，不弹 prompt：名字短、改得频繁，弹窗反而多一步。
const editing = ref(0)
const editName = ref('')

function startRename(p: PlaylistRow) {
  editing.value = p.id
  editName.value = p.name
}

function cancelRename() {
  editing.value = 0
  editName.value = ''
}

async function commitRename(p: PlaylistRow) {
  const name = editName.value.trim()
  if (!name || name === p.name) {
    cancelRename()
    return
  }
  try {
    await renamePlaylist(p.id, name)
    p.name = name
    toastSuccess('名字改好了')
  } catch (e: any) {
    toastError(e?.message || '改名失败')
  } finally {
    cancelRename()
  }
}

/* ---------- 曲目拖拽排序 ---------- */
// 只在「某个歌单」里能拖：「全部音乐」是所有作品的集合，顺序由库决定，拖了也没处存。
const dragFrom = ref(-1)
const dragOver = ref(-1)
const savingOrder = ref(false)

function canDrag() {
  return typeof current.value === 'number'
}

function onDragStart(i: number, e: DragEvent) {
  if (!canDrag()) {
    e.preventDefault()
    return
  }
  dragFrom.value = i
  if (e.dataTransfer) {
    e.dataTransfer.effectAllowed = 'move'
    // Firefox 必须 setData 才会真的开始拖
    e.dataTransfer.setData('text/plain', String(i))
  }
}

function onDragOver(i: number, e: DragEvent) {
  if (!canDrag() || dragFrom.value < 0) return
  e.preventDefault()
  if (e.dataTransfer) e.dataTransfer.dropEffect = 'move'
  dragOver.value = i
}

async function onDrop(i: number) {
  const from = dragFrom.value
  dragFrom.value = -1
  dragOver.value = -1
  if (from < 0 || from === i) return
  const list = visible.value.slice()
  const [moved] = list.splice(from, 1)
  if (!moved) return
  list.splice(i, 0, moved)
  // 先本地生效再提交：拖完立刻看到结果，失败再回滚
  const before = items.value.slice()
  items.value = list
  if (typeof current.value !== 'number') return
  savingOrder.value = true
  try {
    await reorderPlaylist(current.value, list.map((x) => x.id))
  } catch (e: any) {
    items.value = before
    toastError(e?.message || '排序没存上')
  } finally {
    savingOrder.value = false
  }
}

function onDragEnd() {
  dragFrom.value = -1
  dragOver.value = -1
}

async function play(it: LibraryItem) {
  userPlayed = true
  try {
    const p = await libraryPlay(it.id, 1)
    audioUrl.value = p.url
    playingId.value = it.id
    playingTitle.value = p.title || it.title
    cur.value = 0
    dur.value = 0
    syncSession(it, p.title || it.title)
    // 歌词随 playingId 的 watch 自动换新歌，这里不用再管
    const el = audioRef.value
    if (el) {
      el.src = p.url
      el.volume = volume.value
      el.play().then(
        () => (playing.value = true),
        () => {
          playing.value = false
          // 自动播放被浏览器拦下时，等用户下一次点页面再补播
          const retry = () => {
            detachAutoplayRetry()
            void el.play().then(
              () => (playing.value = true),
              () => {}
            )
          }
          // 重叠的 play() 可能各自失败，先把上一次的监听摘掉，避免旧句柄永远留在 document 上
          detachAutoplayRetry()
          autoplayRetry = retry
          document.addEventListener('pointerdown', retry)
        }
      )
    }
    // 记一下进度，下次进来知道听到哪儿了（0~1，粗略按曲目算）
  } catch (e: any) {
    toastError(e?.message || '这一首暂时放不了')
  }
}

/* ---------- 系统媒体控制：锁屏 / 耳机线控 / 键盘媒体键 ---------- */

/** 自动播放补播的监听句柄：用户没再点页面就切走时，卸载里要能摘掉它 */
let autoplayRetry: (() => void) | null = null

function detachAutoplayRetry() {
  if (autoplayRetry) {
    document.removeEventListener('pointerdown', autoplayRetry)
    autoplayRetry = null
  }
}

function syncSession(it: LibraryItem, title: string) {
  if (!('mediaSession' in navigator)) return
  try {
    navigator.mediaSession.metadata = new MediaMetadata({
      title,
      artist: it.subtitle || '',
      album: currentName.value,
      artwork: it.poster ? [{ src: imgUrl(it.poster), sizes: '512x512' }] : []
    })
  } catch {
    /* 老浏览器没有 MediaMetadata，忽略 */
  }
}

function syncPosition() {
  if (!('mediaSession' in navigator) || !dur.value || !isFinite(dur.value)) return
  try {
    navigator.mediaSession.setPositionState({
      duration: dur.value,
      position: Math.min(cur.value, dur.value),
      playbackRate: 1
    })
  } catch {
    /* 时长还没准备好时会抛，忽略 */
  }
}

onMounted(() => {
  if (!('mediaSession' in navigator)) return
  const ms = navigator.mediaSession
  const bind = (action: MediaSessionAction, handler: MediaSessionActionHandler) => {
    try {
      ms.setActionHandler(action, handler)
    } catch {
      /* 不支持这个动作就算了 */
    }
  }
  bind('play', () => toggle())
  bind('pause', () => toggle())
  bind('previoustrack', () => prev())
  bind('nexttrack', () => next())
  bind('seekbackward', () => {
    const el = audioRef.value
    if (el) el.currentTime = Math.max(0, el.currentTime - 10)
  })
  bind('seekforward', () => {
    const el = audioRef.value
    if (el) el.currentTime = Math.min(el.duration || 0, el.currentTime + 10)
  })
  bind('seekto', (d) => {
    const el = audioRef.value
    if (el && typeof d.seekTime === 'number') el.currentTime = d.seekTime
  })
})

/* ---------- 歌词 ---------- */

// 每次取词递增。异步返回后只有序号仍是最新、且还是这首歌，才允许写状态；
// 否则快速切歌时旧请求会把新歌的歌词覆盖掉。
let lyricSeq = 0

async function loadLyric(id: number) {
  const seq = ++lyricSeq
  lrcLoading.value = true
  lrcLines.value = []
  try {
    const r = await libraryLyric(id, 1)
    if (seq !== lyricSeq || playingId.value !== id) return
    lrcLines.value = parseLrc(r.lrc || '')
  } catch {
    // 没歌词不是错误，行内条直接收掉、弹窗里给一句提示就行
    if (seq !== lyricSeq || playingId.value !== id) return
    lrcLines.value = []
  } finally {
    if (seq === lyricSeq) lrcLoading.value = false
  }
}

// 歌词跟着播放走：起了歌就取词，行内那一条才有东西可显示
watch(playingId, (id) => {
  if (id) void loadLyric(id)
})

const lrcIdx = computed(() => activeLine(lrcLines.value, cur.value))
const lrcCurText = computed(() => {
  const i = lrcIdx.value
  const t = i >= 0 ? lrcLines.value[i]?.text : ''
  return t || '♪'
})
const lrcNextText = computed(() => lrcLines.value[lrcIdx.value + 1]?.text || '')
/** 行内条什么时候出现：有歌在放，且正在取词或已有词句；真没歌词就整条不占地方 */
const lrcStripShow = computed(
  () => !!audioUrl.value && (lrcLoading.value || lrcLines.value.length > 0)
)

/** 打开完整歌词时，如果上次取词失败/为空，顺手重试一次；同一首歌不会再触发 watch。 */
function retryLyricIfNeeded() {
  const id = playingId.value
  if (id && !lrcLoading.value && lrcLines.value.length === 0) void loadLyric(id)
}

/** 点行内那一条（或「词」按钮）弹出完整歌词 */
function openFullLyric() {
  retryLyricIfNeeded()
  lrcOpen.value = true
}

function toggleLyric() {
  if (!lrcOpen.value) {
    if (!audioUrl.value || !playingId.value) {
      toastInfo('先点一首歌开始放吧')
      return
    }
    retryLyricIfNeeded()
  }
  lrcOpen.value = !lrcOpen.value
}

// 播放条都收了（直链失效之类）还开着歌词弹窗会很怪，顺手一起关
watch(audioUrl, (v) => {
  if (!v) lrcOpen.value = false
})

function seekByLyric(t: number) {
  const el = audioRef.value
  if (!el) return
  el.currentTime = t
  cur.value = t
  if (el.paused) {
    void el.play()
    playing.value = true
  }
}

/** 直链失效、会员曲没直链：用户点的就说明一句，自动续播的就静默收起 */
function onAudioError() {
  playing.value = false
  if (userPlayed) {
    toastError('这首歌没有可播的直链（会员曲或已下架），换一首试试')
  } else {
    audioUrl.value = ''
  }
}

function toggle() {
  const el = audioRef.value
  if (!el || !audioUrl.value) return
  if (el.paused) {
    void el.play()
    playing.value = true
  } else {
    el.pause()
    playing.value = false
  }
}

function next(auto = false) {
  const list = visible.value
  if (!list.length) return
  const curIdx = list.findIndex((x) => x.id === playingId.value)

  // 单曲循环：自动播完就原地重来；手动点「下一首」仍然换歌
  if (auto && repeat.value === 'one' && curIdx >= 0) {
    const el = audioRef.value
    if (el) {
      el.currentTime = 0
      void el.play()
    }
    return
  }

  let target: LibraryItem | undefined
  if (shuffle.value && list.length > 1) {
    const pool = list.filter((x) => x.id !== playingId.value)
    target = pool[Math.floor(Math.random() * pool.length)]
  } else {
    target = list[curIdx + 1]
    // 到末尾：列表循环就回第一首；「不循环」只在自动续播时停住
    if (!target && (repeat.value === 'all' || !auto)) target = list[0]
  }
  if (target) void play(target)
}

function onEnded() {
  next(true)
}

/** 「上一首」：播过 3 秒以上先回开头，这是各家播放器共同的约定 */
function prev() {
  const el = audioRef.value
  if (el && el.currentTime > 3) {
    el.currentTime = 0
    cur.value = 0
    return
  }
  const list = visible.value
  const i = list.findIndex((x) => x.id === playingId.value)
  const pv = i > 0 ? list[i - 1] : repeat.value === 'all' ? list[list.length - 1] : undefined
  if (pv) void play(pv)
}

/* ---------- 播放条：进度 / 拖动 / 音量 ---------- */

function fmtTime(s: number) {
  if (!s || !isFinite(s) || s < 0) return '00:00'
  const m = Math.floor(s / 60)
  const r = Math.floor(s % 60)
  return `${String(m).padStart(2, '0')}:${String(r).padStart(2, '0')}`
}

function onTime() {
  const el = audioRef.value
  if (el) cur.value = el.currentTime
  syncPosition()
}

function onMeta() {
  const el = audioRef.value
  if (el) dur.value = el.duration || 0
}

function seekTo(e: Event) {
  const el = audioRef.value
  const v = Number((e.target as HTMLInputElement).value)
  cur.value = v
  if (el) el.currentTime = v
}

let lastVolume = 0.9

function toggleMute() {
  if (volume.value > 0) {
    lastVolume = volume.value
    volume.value = 0
  } else {
    volume.value = lastVolume || 0.9
  }
}

async function download(it: LibraryItem) {
  try {
    await libraryDownload(it.id, [1])
    toastInfo('已加入任务中心，下好去任务页取文件')
  } catch (e: any) {
    toastError(e?.message || '下载失败')
  }
}

/* ---------- 加歌单：弹窗筛选，不再让用户输序号 ---------- */
const pickerItem = ref<LibraryItem | null>(null)

function addTo(it: LibraryItem) {
  pickerItem.value = it
}

async function onAdded(_id: number, name: string) {
  pickerItem.value = null
  if (name === '全部音乐') {
    toastSuccess(
      typeof current.value === 'number' ? '已从当前歌单移出，仍留在全部音乐里' : '已经在全部音乐里了'
    )
  } else {
    toastSuccess(`已加入「${name}」`)
  }
  await loadAll()
  if (current.value !== 'all') await pick(current.value)
}

async function dropTrack(it: LibraryItem) {
  if (current.value === 'all') return
  await removePlaylistTrack(current.value, it.id)
  await pick(current.value)
  await loadAll()
}

/* ---------- 待补文件：按歌名+歌手去找一条能播的 ---------- */

const locating = ref<Set<number>>(new Set())

/** 有可播分集（或在线线路）就算找到了 */
function playable(item: { editions?: any[] }) {
  return (item.editions ?? []).some(
    (e: any) => (e.episodes?.length ?? 0) > 0 || e.carrier === 'live'
  )
}

async function findSource(it: LibraryItem) {
  if (locating.value.has(it.id)) return
  locating.value = new Set(locating.value).add(it.id)
  try {
    const query = [it.title, it.subtitle].filter(Boolean).join(' ').trim()
    const res = await mediaSearch(query)
    // 优先认音乐类型、优先认有地址的；实在没有就退一步用同名影视条目
    const hit =
      res.items.find((x) => x.kind === 'music' && playable(x)) ??
      res.items.find((x) => playable(x))
    if (!hit) {
      toastError(`没找到「${query}」能播的版本，换个歌名再试试`)
      return
    }
    const got = await libraryIngest(hit.id)
    if (current.value !== 'all') {
      await addPlaylistTrack(current.value, got.item.id)
      // 原来那条只有歌名、没有地址，留着只会一直显示「待补文件」
      if (got.item.id !== it.id) await removePlaylistTrack(current.value, it.id)
    }
    toastSuccess(`找到音源：${hit.title}${hit.sub || ''}`)
    await loadAll()
    if (current.value !== 'all') await pick(current.value)
  } catch (e: any) {
    toastError(e?.message || '找音源失败')
  } finally {
    const next = new Set(locating.value)
    next.delete(it.id)
    locating.value = next
  }
}

/* ---------- 导入外部歌单 ---------- */
// 只吃「清单」：网易云歌单详情 JSON、B站收藏夹 JSON、通用 JSON、一行一首的文本。
// 不登录任何平台、不取播放地址——那是版权内容，不是用户的收藏数据。
const importOpen = ref(false)
const importText = ref('')
const importName = ref('')
const importing = ref(false)
const importResult = ref('')
const importErrors = ref<{ line: number; reason: string; raw?: string }[]>([])

function openImport() {
  importOpen.value = true
  importResult.value = ''
  importErrors.value = []
}

async function doImport() {
  if (!importText.value.trim()) {
    toastInfo('先把歌单内容贴进来')
    return
  }
  importing.value = true
  importResult.value = ''
  importErrors.value = []
  try {
    const r = await importPlaylist({ name: importName.value.trim(), text: importText.value })
    importResult.value =
      `「${r.name}」${r.merged ? "已并入同名歌单，" : ""}导入 ${r.imported} 首` +
      (r.reused ? `，${r.reused} 首库里已有` : '') +
      (r.skipped ? `，跳过 ${r.skipped} 条` : '')
    importErrors.value = r.errors ?? []
    importText.value = ''
    importName.value = ''
    await loadAll()
    await pick(r.playlistId)
    toastSuccess(`歌单已导入，共 ${r.imported + r.reused} 首`)
  } catch (e: any) {
    importResult.value = e?.message || '导入失败'
  } finally {
    importing.value = false
  }
}

onBeforeUnmount(() => {
  detachAutoplayRetry()
  audioRef.value?.pause()
  // 拔掉硬件媒体键的挂钩：不清理的话，离开音仓后耳机线控还会调进
  // 已卸载组件的闭包（audioRef 已空，无害但脏，锁屏控件也还挂着）
  if ('mediaSession' in navigator) {
    const ms = navigator.mediaSession
    const actions: MediaSessionAction[] = [
      'play',
      'pause',
      'previoustrack',
      'nexttrack',
      'seekbackward',
      'seekforward',
      'seekto'
    ]
    for (const a of actions) {
      try {
        ms.setActionHandler(a, null)
      } catch {
        /* ignore */
      }
    }
  }
})

void loadAll()
</script>

<template>
  <section class="head">
    <div>
      <h1>音仓</h1>
      <p class="muted">
        共 <span class="num">{{ items.length }}</span> 首 · {{ currentName }}
      </p>
    </div>
    <div class="acts">
      <AppButton size="sm" @click="openImport">导入歌单</AppButton>
      <AppButton size="sm" @click="newPlaylist">新建歌单</AppButton>
      <AppButton size="sm" @click="router.push('/')">去搜索音乐</AppButton>
    </div>
  </section>

  <ActivityBar kind="music" />

  <!-- 导入歌单：弹窗里贴 JSON 或一行一首，不涉及任何平台登录 -->
  <AppDialog
    v-if="importOpen"
    title="导入外部歌单"
    subtitle="贴网易云歌单 JSON、B站收藏夹 JSON、通用数组，或一行一首「歌名 - 歌手」。只导清单，不取播放地址。"
    :width="640"
    @close="importOpen = false"
  >
    <label class="field">
      <span>歌单名（留空就用清单自带的标题）</span>
      <input v-model="importName" class="inp" maxlength="60" placeholder="例如：夜里开车听" />
    </label>
    <textarea
      v-model="importText"
      rows="9"
      class="ta"
      placeholder='{"playlist":{"name":"夜里开车听","tracks":[{"name":"晴天","ar":[{"name":"周杰伦"}],"dt":269000}]}}'
    />
    <p v-if="importResult" class="notice">{{ importResult }}</p>
    <ul v-if="importErrors.length" class="errs">
      <li v-for="(e, i) in importErrors" :key="i">
        第 {{ e.line || '?' }} 条 · {{ e.reason }}<template v-if="e.raw"> · {{ e.raw }}</template>
      </li>
    </ul>
    <template #footer>
      <span class="muted">已有的歌只补进歌单，不重复建卡</span>
      <span class="spacer" />
      <AppButton size="sm" @click="importOpen = false">取消</AppButton>
      <AppButton size="sm" variant="primary" :disabled="importing" @click="doImport">
        {{ importing ? '导入中…' : '开始导入' }}
      </AppButton>
    </template>
  </AppDialog>

  <!-- 新建歌单 -->
  <AppDialog v-if="createOpen" title="新建歌单" :width="420" :mask-close="false" @close="createOpen = false">
    <label class="field">
      <span>歌单名字</span>
      <input
        v-model="createName"
        class="inp"
        maxlength="40"
        autofocus
        placeholder="例如：夜里开车听"
        @keydown.enter.prevent="submitCreate"
      />
    </label>
    <p v-if="createErr" class="bad">{{ createErr }}</p>
    <template #footer>
      <span class="spacer" />
      <AppButton size="sm" @click="createOpen = false">取消</AppButton>
      <AppButton size="sm" variant="primary" :disabled="creating" @click="submitCreate">
        {{ creating ? '创建中…' : '创建' }}
      </AppButton>
    </template>
  </AppDialog>

  <!-- 删歌单确认 -->
  <AppDialog
    v-if="dropTarget"
    title="删掉这个歌单？"
    :subtitle="`「${dropTarget.name}」里的歌不会被删除，只是不再归到这个歌单。`"
    :width="400"
    @close="dropTarget = null"
  >
    <template #footer>
      <span class="spacer" />
      <AppButton size="sm" @click="dropTarget = null">取消</AppButton>
      <AppButton size="sm" variant="danger" :disabled="dropping" @click="doDrop">
        {{ dropping ? '删除中…' : '删除' }}
      </AppButton>
    </template>
  </AppDialog>

  <!-- 加歌单：带搜索，可现场新建 -->
  <PlaylistPicker
    v-if="pickerItem"
    :item-id="pickerItem.id"
    :current="current"
    :all-count="allCount"
    title="加入歌单"
    @close="pickerItem = null"
    @added="onAdded"
  />

  <div class="layout">
    <aside class="rail">
      <button class="pl" :class="{ on: current === 'all' }" @click="pick('all')">
        <span>全部音乐</span>
        <span class="num">{{ allCount }}</span>
      </button>
      <div
        v-for="p in playlists"
        :key="p.id"
        class="pl"
        :class="{ on: current === p.id }"
        role="button"
        tabindex="0"
        @click="pick(p.id)"
        @keydown.enter="pick(p.id)"
      >
        <template v-if="editing === p.id">
          <input
            v-model="editName"
            class="rename"
            maxlength="40"
            @click.stop
            @keydown.enter.stop="commitRename(p)"
            @keydown.esc.stop="cancelRename"
            @blur="commitRename(p)"
          />
        </template>
        <template v-else>
          <span class="nm" :title="p.name">{{ p.name }}</span>
          <span class="num">{{ p.tracks }}</span>
          <i class="ren" title="改名" @click.stop="startRename(p)">✎</i>
          <i class="del" title="删歌单" @click.stop="askDrop(p)">×</i>
        </template>
      </div>
      <p v-if="!playlists.length" class="rail-hint">
        还没有歌单。
      </p>
    </aside>

    <div class="main">
      <div class="toolbar">
        <input v-model="q" class="q" type="search" placeholder="搜歌名、歌手" />
        <span class="muted num">{{ visible.length }} 首</span>
        <span v-if="canDrag() && visible.length > 1" class="dragtip">
          {{ savingOrder ? '正在保存顺序…' : '按住行首拖动可排序' }}
        </span>
      </div>

      <p v-if="loading" class="state">正在读音仓…</p>

      <EmptyState
        v-else-if="!visible.length"
        title="这里还没有歌"
        desc="搜索页切到「音乐」，搜到之后点「入库」，就会出现在音仓。"
      >
        <AppButton size="sm" variant="primary" @click="router.push('/')">去搜索</AppButton>
      </EmptyState>

      <table v-else class="tracks">
        <thead>
          <tr>
            <th style="width: 62px" />
            <th>曲目</th>
            <th style="width: 150px">文件</th>
            <th style="width: 268px" />
          </tr>
        </thead>
        <tbody>
          <tr
            v-for="(it, i) in visible"
            :key="it.id"
            :class="{
              on: it.id === playingId,
              draggable: canDrag(),
              dragging: dragFrom === i,
              dropat: dragOver === i && dragFrom >= 0 && dragFrom !== i
            }"
            :draggable="canDrag()"
            @dragstart="onDragStart(i, $event)"
            @dragover="onDragOver(i, $event)"
            @drop.prevent="onDrop(i)"
            @dragend="onDragEnd"
          >
            <td>
              <span v-if="canDrag()" class="grip" title="拖我调整顺序">⠿</span>
              <button class="idx" type="button" @click="play(it)">
                <span v-if="it.id !== playingId">{{ String(i + 1).padStart(2, '0') }}</span>
                <span v-else>{{ playing ? '❚❚' : '▶' }}</span>
              </button>
            </td>
            <td>
              <p class="tt">{{ it.title }}</p>
              <p class="by">{{ it.subtitle || '未知歌手' }}</p>
            </td>
            <td><span class="chip">{{ it.entries ? `${it.entries} 首` : '待补文件' }}</span></td>
            <td class="ops">
              <button
                v-if="!it.entries"
                class="op"
                type="button"
                :disabled="locating.has(it.id)"
                title="按歌名和歌手去音源里找一条可播的版本"
                @click="findSource(it)"
              >
                {{ locating.has(it.id) ? '找源中…' : '找音源' }}
              </button>
              <button
                class="op play"
                type="button"
                :disabled="!it.entries"
                :title="it.entries ? '在浏览器里直接放，不落盘' : '还没有可播地址'"
                @click="play(it)"
              >
                在线听
              </button>
              <button class="op" type="button" :disabled="!it.entries" @click="download(it)">下载</button>
              <button class="op" type="button" @click="addTo(it)">加歌单</button>
              <button
                v-if="current !== 'all'"
                class="op danger"
                type="button"
                @click="dropTrack(it)"
              >
                移出
              </button>
            </td>
          </tr>
        </tbody>
      </table>
    </div>
  </div>

  <!-- 歌词条：贴在播放条上沿的一行，当前句 + 下一句；点这一行弹出完整歌词 -->
  <Transition name="lrcrow">
    <button
      v-if="lrcStripShow"
      class="lrc-strip"
      type="button"
      title="点开完整歌词"
      @click="openFullLyric"
    >
      <span class="mark" :class="{ sing: playing }" aria-hidden="true">♪</span>
      <Transition name="lrcstep" mode="out-in">
        <span v-if="lrcLoading" key="loading" class="pair">
          <span class="cur loading">正在取歌词…</span>
        </span>
        <span v-else :key="lrcIdx" class="pair">
          <span class="cur">{{ lrcCurText }}</span>
          <span v-if="lrcNextText" class="nxt">{{ lrcNextText }}</span>
        </span>
      </Transition>
    </button>
  </Transition>

  <!-- 完整歌词：点行内那一条或「词」按钮才弹出来 -->
  <AppDialog
    v-if="lrcOpen"
    :title="`歌词 · ${playingTitle || '未在播放'}`"
    subtitle="点任意一句跳过去"
    :width="560"
    @close="lrcOpen = false"
  >
    <p v-if="lrcLoading" class="lrc-tip">正在取歌词…</p>
    <LyricView
      v-else
      :lines="lrcLines"
      :cur="cur"
      :height="380"
      placeholder="这首歌没有歌词，或者源站还没收录"
      @seek="seekByLyric"
    />
  </AppDialog>

  <!-- 底部播放条：只在真有歌在放的时候出现，不占地方 -->
  <div class="player" :class="{ show: !!audioUrl }">
    <audio
      ref="audioRef"
      :src="audioUrl"
      @play="playing = true"
      @pause="playing = false"
      @ended="onEnded"
      @error="onAudioError"
      @timeupdate="onTime"
      @loadedmetadata="onMeta"
    />
    <div class="art">
      <div class="cover" :class="{ spin: playing }">♪</div>
      <span class="eq" :class="{ on: playing }" aria-hidden="true"><i /><i /><i /><i /></span>
    </div>

    <div class="meta">
      <p class="t" :title="playingTitle">{{ playingTitle || '未在播放' }}</p>
      <p class="s">{{ currentName }} · 在线听</p>
    </div>

    <div class="ctrl">
      <button class="ic" type="button" title="上一首" @click="prev">⏮</button>
      <button class="ic main" type="button" :title="playing ? '暂停' : '播放'" @click="toggle">
        {{ playing ? '❚❚' : '▶' }}
      </button>
      <button class="ic" type="button" title="下一首" @click="next(false)">⏭</button>
      <button
        class="ic mode"
        type="button"
        :class="{ on: shuffle }"
        :title="shuffle ? '随机播放：开' : '随机播放：关'"
        :aria-pressed="shuffle"
        @click="toggleShuffle"
      >
        ⇄
      </button>
      <button
        class="ic mode"
        type="button"
        :class="{ on: repeat !== 'off' }"
        :title="repeatLabel"
        :aria-label="repeatLabel"
        @click="cycleRepeat"
      >
        ↻<sup v-if="repeat === 'one'">1</sup>
      </button>
    </div>

    <div class="prog">
      <span class="tm num">{{ fmtTime(cur) }}</span>
      <input
        class="seek"
        type="range"
        min="0"
        :max="Math.max(dur, 1)"
        step="0.5"
        :value="cur"
        :style="{ '--p': dur ? `${(cur / dur) * 100}%` : '0%' }"
        @input="seekTo"
      />
      <span class="tm num">{{ fmtTime(dur) }}</span>
    </div>

    <button
      class="lrc-btn"
      type="button"
      :class="{ on: lrcOpen }"
      :title="lrcOpen ? '收起歌词' : '看歌词'"
      @click="toggleLyric"
    >
      词
    </button>

    <div class="vol">
      <button class="ic sm" type="button" :title="volume ? '静音' : '取消静音'" @click="toggleMute">
        {{ volume ? '🔊' : '🔇' }}
      </button>
      <input
        v-model.number="volume"
        class="vrange"
        type="range"
        min="0"
        max="1"
        step="0.02"
        :style="{ '--p': `${volume * 100}%` }"
      />
    </div>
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
}

.tip {
  color: var(--ink-3);
  font-size: var(--fz-caption);
  margin-left: 6px;
}

.acts {
  display: flex;
  gap: var(--sp-2);
}

.layout {
  display: grid;
  grid-template-columns: 210px 1fr;
  gap: var(--sp-5);
  align-items: start;
}

.main {
  min-width: 0;
}

.rail {
  border-right: 1px solid var(--line);
  padding-right: var(--sp-4);
  min-height: 320px;
}

.pl {
  width: 100%;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 6px;
  padding: 8px 10px;
  margin-bottom: 4px;
  border: 0;
  border-radius: var(--r-6);
  background: transparent;
  color: var(--ink-2);
  font-size: var(--fz-body-s);
  cursor: pointer;
  text-align: left;
}

.pl:hover {
  background: var(--surface-2);
}

.pl.on {
  background: var(--accent-soft);
  color: var(--accent);
  font-weight: 600;
}

.nm {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.del {
  font-style: normal;
  color: var(--ink-3);
  opacity: 0;
}

.ren {
  font-style: normal;
  color: var(--ink-3);
  opacity: 0;
  margin-left: auto;
}

.pl:hover .del,
.pl:hover .ren {
  opacity: 1;
}

.ren:hover {
  color: var(--accent);
}

/* 改名时就地换成输入框：宽度跟原名字差不多，不跳版 */
.rename {
  flex: 1;
  min-width: 0;
  height: 26px;
  padding: 0 6px;
  border: 1px solid var(--accent);
  border-radius: var(--r-6);
  background: var(--surface);
  color: var(--ink);
  font-family: inherit;
  font-size: var(--fz-body-s);
}

.dragtip {
  margin-left: auto;
  font-size: var(--fz-caption);
  color: var(--ink-3);
}

/* 拖拽：被拖的行淡一点，落点上方画一条线，告诉用户会插到哪 */
tr.draggable .grip {
  cursor: grab;
}

.grip {
  color: var(--ink-3);
  opacity: 0.5;
  margin-right: 4px;
  font-size: 13px;
  user-select: none;
}

tr.draggable:hover .grip {
  opacity: 1;
}

tr.dragging {
  opacity: 0.45;
}

tr.dropat td {
  box-shadow: inset 0 2px 0 var(--accent);
}

.rail-hint {
  font-size: var(--fz-caption);
  color: var(--ink-3);
  line-height: 1.7;
  margin-top: var(--sp-3);
}

.toolbar {
  display: flex;
  align-items: center;
  gap: var(--sp-3);
  margin-bottom: var(--sp-3);
}

.q {
  flex: 1 1 220px;
  max-width: 320px;
  height: 34px;
  padding: 0 var(--sp-3);
  border: 1px solid var(--line);
  border-radius: var(--r-6);
  background: var(--surface);
  color: var(--ink);
  font-size: var(--fz-body-s);
}

.tracks {
  width: 100%;
  border-collapse: collapse;
  table-layout: fixed;
  font-size: var(--fz-body-s);
}

.tracks th {
  text-align: left;
  font-weight: 500;
  color: var(--ink-3);
  font-size: var(--fz-caption);
  padding: 8px 10px;
  border-bottom: 1px solid var(--line);
}

.tracks td {
  padding: 10px;
  border-bottom: 1px solid var(--line-2);
}

.tracks tr.on {
  background: var(--accent-soft);
}

.idx {
  width: 30px;
  height: 26px;
  border: 1px solid var(--line);
  border-radius: var(--r-6);
  background: var(--surface);
  color: var(--ink-2);
  font-size: 11px;
  cursor: pointer;
}

/* 序号列：拖拽把手和播放按钮排一行，别让它们竖着堆起来 */
.tracks td:first-child {
  white-space: nowrap;
}

.tt {
  margin: 0;
  color: var(--ink);
}

.by {
  margin: 2px 0 0;
  font-size: var(--fz-caption);
  color: var(--ink-3);
}

.chip {
  font-size: var(--fz-caption);
  padding: 2px 8px;
  border-radius: 999px;
  background: var(--surface-2);
  color: var(--ink-3);
}

/* 操作列：td 不能用 flex（会脱离表格列宽，按钮跑到表格外面），靠 text-align 靠右 */
td.ops {
  text-align: right;
  white-space: nowrap;
}

td.ops .op + .op {
  margin-left: 6px;
}

/* 固定布局下把宽度分给曲目列，序号和操作列定宽 */
.tracks th:nth-child(1),
.tracks td:nth-child(1) {
  width: 64px;
}

.tracks th:nth-child(2) {
  width: auto;
}

.tracks th:last-child,
.tracks td:last-child {
  width: 264px;
}

.op {
  height: 28px;
  padding: 0 12px;
  border: 1px solid var(--line);
  border-radius: 999px;
  background: var(--surface);
  color: var(--ink-2);
  font-size: var(--fz-caption);
  line-height: 1;
  cursor: pointer;
  transition: border-color 120ms ease, color 120ms ease, background 120ms ease;
}

.op:hover:not(:disabled) {
  border-color: var(--accent);
  color: var(--accent);
}

/* 主操作：实心，一眼能认出「就在这里听」 */
.op.play {
  border-color: transparent;
  background: var(--accent);
  color: var(--accent-ink);
  padding: 0 14px;
}

.op.play:hover:not(:disabled) {
  background: #285c52;
  color: var(--accent-ink);
}

.op.danger {
  color: var(--ink-3);
}

.op.danger:hover:not(:disabled) {
  border-color: var(--warn);
  color: var(--warn);
}

.state {
  padding: var(--sp-8) 0;
  color: var(--ink-2);
}

.state h2 {
  font-family: var(--font-serif);
  font-size: var(--fz-h2);
  margin: 0 0 var(--sp-2);
}

/* ---------- 底部播放条 ---------- */
.player {
  position: fixed;
  left: 0;
  right: 0;
  bottom: 0;
  display: none;
  align-items: center;
  gap: var(--sp-4);
  height: 74px;
  padding: 0 var(--sp-5);
  background: color-mix(in srgb, var(--surface) 92%, transparent);
  backdrop-filter: blur(14px) saturate(1.4);
  border-top: 1px solid var(--line);
  box-shadow: 0 -8px 28px rgba(24, 32, 30, 0.08);
  z-index: 40;
}

.player.show {
  display: flex;
}

.player audio {
  display: none;
}

.cover {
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

.cover.spin {
  animation: breathe 2.8s ease-in-out infinite;
}

@keyframes breathe {
  0%,
  100% {
    transform: scale(1);
  }
  50% {
    transform: scale(1.06);
  }
}

/* 封面右下角跳动的音柱 */
.art {
  position: relative;
  flex: none;
}

.eq {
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

.eq i {
  width: 2px;
  height: 3px;
  border-radius: 1px;
  background: var(--accent);
  transform-origin: bottom;
}

.eq.on i {
  animation: eqjump 900ms ease-in-out infinite;
}

.eq.on i:nth-child(1) {
  animation-delay: 0ms;
}
.eq.on i:nth-child(2) {
  animation-delay: 160ms;
}
.eq.on i:nth-child(3) {
  animation-delay: 320ms;
}
.eq.on i:nth-child(4) {
  animation-delay: 80ms;
}

@keyframes eqjump {
  0%,
  100% {
    height: 3px;
  }
  50% {
    height: 10px;
  }
}

/* 歌词按钮 */
.lrc-btn {
  flex: none;
  width: 30px;
  height: 30px;
  border: 1px solid var(--line);
  border-radius: 999px;
  background: transparent;
  color: var(--ink-2);
  font-size: 12px;
  cursor: pointer;
  transition: all 140ms ease;
}

.lrc-btn:hover {
  border-color: var(--accent);
  color: var(--accent);
}

.lrc-btn.on {
  border-color: var(--accent);
  background: var(--accent-soft);
  color: var(--accent);
}

/* 歌词条：贴在播放条上沿的一行，和播放条同一套底色边框，视觉上是一体的 */
.lrc-strip {
  position: fixed;
  left: 0;
  right: 0;
  bottom: 74px;
  z-index: 40;
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  height: 34px;
  padding: 0 var(--sp-5);
  border: 0;
  border-top: 1px solid var(--line);
  background: color-mix(in srgb, var(--surface) 92%, transparent);
  backdrop-filter: blur(14px) saturate(1.4);
  font-family: inherit;
  font-size: var(--fz-body-s);
  text-align: left;
  cursor: pointer;
  white-space: nowrap;
  overflow: hidden;
}

.lrc-strip:hover .cur {
  text-decoration: underline;
  text-decoration-color: color-mix(in srgb, var(--accent) 35%, transparent);
}

.mark {
  flex: none;
  color: var(--ink-3);
  font-size: 12px;
  transition: color 200ms ease;
}

.mark.sing {
  color: var(--accent);
}

.pair {
  display: flex;
  align-items: baseline;
  gap: var(--sp-3);
  min-width: 0;
  overflow: hidden;
}

/* 当前句：站主导，可收缩出省略号；下一句：弱一点跟在后面 */
.cur {
  flex: 0 1 auto;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  color: var(--accent);
  font-weight: 600;
}

.cur.loading {
  color: var(--ink-3);
  font-weight: 400;
}

.nxt {
  flex: 0 1 auto;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  color: var(--ink-3);
}

.nxt::before {
  content: '·';
  margin-right: var(--sp-2);
  color: var(--line);
}

/* 换句：旧句上滑出、新句下缘进，一点卡拉 OK 的意思 */
.lrcstep-enter-active,
.lrcstep-leave-active {
  transition:
    opacity 150ms ease,
    transform 150ms ease;
}

.lrcstep-enter-from {
  opacity: 0;
  transform: translateY(7px);
}

.lrcstep-leave-to {
  opacity: 0;
  transform: translateY(-7px);
}

/* 歌词条随播放条一起从底部滑入滑出 */
.lrcrow-enter-active,
.lrcrow-leave-active {
  transition:
    opacity 220ms ease,
    transform 220ms ease;
}

.lrcrow-enter-from,
.lrcrow-leave-to {
  opacity: 0;
  transform: translateY(100%);
}

@media (prefers-reduced-motion: reduce) {
  .lrcstep-enter-active,
  .lrcstep-leave-active,
  .lrcrow-enter-active,
  .lrcrow-leave-active {
    transition: none;
  }
}

.lrc-tip {
  margin: 0;
  padding: var(--sp-8) 0;
  text-align: center;
  color: var(--ink-3);
  font-size: var(--fz-body-s);
}

.meta {
  flex: 1 1 180px;
  min-width: 0;
}

.meta .t {
  margin: 0;
  font-size: var(--fz-body-s);
  color: var(--ink);
  font-weight: 500;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.meta .s {
  margin: 3px 0 0;
  font-size: 11px;
  color: var(--ink-3);
}

.ctrl {
  flex: none;
  display: flex;
  align-items: center;
  gap: 6px;
}

.ic {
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

.ic:hover {
  background: var(--surface-2);
  color: var(--ink);
}

/* 随机 / 循环：开着的时候点亮，关着只有一点灰 */
.ic.mode {
  width: 26px;
  height: 26px;
  font-size: 13px;
  opacity: 0.6;
}

.ic.mode.on {
  opacity: 1;
  color: var(--accent);
  background: var(--accent-soft);
}

.ic.mode sup {
  font-size: 8px;
  margin-left: -1px;
  vertical-align: super;
}

.ic.main {
  width: 38px;
  height: 38px;
  background: var(--accent);
  color: var(--accent-ink);
  font-size: 12px;
  box-shadow: 0 3px 10px rgba(45, 96, 86, 0.3);
}

.ic.main:hover {
  background: #285c52;
  color: var(--accent-ink);
}

.ic.sm {
  width: 24px;
  height: 24px;
  font-size: 12px;
}

.prog {
  flex: 2 1 260px;
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
}

.tm {
  font-size: 11px;
  color: var(--ink-3);
  font-variant-numeric: tabular-nums;
  flex: none;
}

/* 进度与音量：同一条轨道，用 --p 画已播放长度 */
.seek,
.vrange {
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

.seek {
  flex: 1;
  min-width: 60px;
}

.vrange {
  width: 72px;
  flex: none;
}

.seek::-webkit-slider-thumb,
.vrange::-webkit-slider-thumb {
  -webkit-appearance: none;
  width: 12px;
  height: 12px;
  border-radius: 50%;
  background: #fff;
  border: 2px solid var(--accent);
  box-shadow: 0 1px 4px rgba(24, 32, 30, 0.2);
  transition: transform 120ms ease;
}

.seek:hover::-webkit-slider-thumb,
.vrange:hover::-webkit-slider-thumb {
  transform: scale(1.2);
}

.vol {
  flex: none;
  display: flex;
  align-items: center;
  gap: 6px;
}

@media (max-width: 900px) {
  .player {
    gap: var(--sp-2);
    padding: 0 var(--sp-3);
  }

  /* 歌词条跟着播放条用同一套左右留白，窄屏别比播放条缩得还慢 */
  .lrc-strip {
    padding: 0 var(--sp-3);
  }

  /* 窄屏一句都未必放得下：只留当前句，下一句藏进弹窗里看 */
  .nxt {
    display: none;
  }

  .cover,
  .vol,
  .meta .s {
    display: none;
  }

  .prog {
    flex: 1 1 auto;
  }
}

@media (max-width: 900px) {
  .layout {
    grid-template-columns: 1fr;
  }

  .rail {
    border-right: 0;
    border-bottom: 1px solid var(--line);
    padding: 0 0 var(--sp-3);
    min-height: 0;
  }
}

/* 手机：表格压成卡片。390px 下四列硬挤会把歌名拆成一字一行、按钮裁到屏幕外 */
@media (max-width: 720px) {
  /* 标题块和三个按钮平分一行时，「去搜索音乐」会被挤成两行截断 */
  .head {
    flex-direction: column;
    align-items: flex-start;
    gap: var(--sp-2);
  }

  .head .acts {
    flex-wrap: wrap;
  }

  .layout {
    gap: var(--sp-3);
  }

  .rail {
    display: flex;
    align-items: center;
    gap: 6px;
    overflow-x: auto;
    padding: 0 0 var(--sp-3);
    scrollbar-width: none;
  }

  .rail::-webkit-scrollbar {
    display: none;
  }

  .rail .pl {
    flex: 0 0 auto;
    width: auto;
    margin: 0;
    padding: 6px 11px;
    border: 1px solid var(--line);
    border-radius: 999px;
    white-space: nowrap;
  }

  .rail .pl .ren,
  .rail .pl .del {
    display: none;
  }

  .tracks,
  .tracks tbody,
  .tracks tr,
  .tracks td {
    display: block;
    width: auto;
  }

  .tracks thead {
    display: none;
  }

  .tracks tr {
    position: relative;
    padding: 12px 12px 12px 52px;
    border-bottom: 1px solid var(--line-2);
  }

  .tracks td {
    padding: 0;
    border: 0;
  }

  .tracks td:first-child {
    position: absolute;
    left: 10px;
    top: 12px;
    width: auto;
  }

  .tracks td:nth-child(3) {
    margin-top: 6px;
  }

  .tracks td.ops {
    display: flex;
    flex-wrap: wrap;
    gap: 6px;
    margin-top: 10px;
    text-align: left;
    white-space: normal;
  }

  .tracks td.ops .op + .op {
    margin-left: 0;
  }

  .tracks td:last-child {
    width: auto;
  }

  .tracks .tt {
    font-size: var(--fz-body);
    line-height: 1.5;
  }
}

/* ---------- 弹窗里的表单 ---------- */
.field {
  display: block;
  margin-bottom: var(--sp-3);
}

.field > span {
  display: block;
  margin-bottom: 6px;
  font-size: var(--fz-caption);
  color: var(--ink-3);
}

.inp {
  width: 100%;
  height: 38px;
  padding: 0 12px;
  border: 1px solid var(--line);
  border-radius: var(--r-6);
  background: var(--surface);
  color: var(--ink);
  font-size: var(--fz-body-s);
  outline: none;
  transition: border-color 120ms ease, box-shadow 120ms ease;
}

.ta {
  width: 100%;
  padding: 10px 12px;
  border: 1px solid var(--line);
  border-radius: var(--r-6);
  background: var(--surface);
  color: var(--ink);
  font-family: var(--font-mono);
  font-size: 12px;
  line-height: 1.7;
  resize: vertical;
  outline: none;
  transition: border-color 120ms ease, box-shadow 120ms ease;
}

.inp:focus,
.ta:focus {
  border-color: var(--accent);
  box-shadow: 0 0 0 3px rgba(45, 96, 86, 0.1);
}

.bad {
  margin: 0;
  font-size: var(--fz-caption);
  color: var(--warn);
}

.notice {
  margin: var(--sp-2) 0 0;
  font-size: var(--fz-caption);
  color: var(--accent);
}

.muted {
  margin: 0;
  font-size: var(--fz-caption);
  color: var(--ink-3);
}

.spacer {
  flex: 1;
}

.errs {
  margin: var(--sp-2) 0 0;
  padding-left: 18px;
  color: var(--warn);
  font-size: var(--fz-caption);
  line-height: 1.8;
}

.op:disabled {
  opacity: 0.4;
  cursor: default;
}
</style>