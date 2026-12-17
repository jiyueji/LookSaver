<script setup lang="ts">
// 影库详情：一块播放舞台 + 右侧信息栏 + 舞台下的选集。
//
// 播放走 /api/v1/library/{id}/play，地址是服务端现签的；
// 这样即使进程重启、作品缓存过期，影库里的片子照样能点开。
// 舞台本身用 PlayerStage，和 /play 页是同一套外观，不再各画一遍。
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import AppButton from '../components/AppButton.vue'
import PlayerStage from '../components/PlayerStage.vue'
import EpisodePicker from '../components/EpisodePicker.vue'
import TransferDialog from '../components/TransferDialog.vue'
import {
  libraryDetail,
  libraryDownload,
  libraryPlay,
  libraryPatch,
  libraryDelete,
  fetchMediaDownload,
  imgUrl,
  scrapeApply,
  scrapeCandidates,
  saveResume,
  type LibraryEntry,
  type LibraryItem,
  type LibraryPlay,
  type ScrapeCandidate
} from '../api/client'
import { toastError, toastSuccess as toastOk } from '../lib/toast'
import { confirm } from '../lib/confirm'
import { canTransfer, driveLabel, platformOf, shareCopyText } from '../utils/shareLink'

const route = useRoute()
const router = useRouter()

const item = ref<LibraryItem | null>(null)
const entries = ref<LibraryEntry[]>([])
const play = ref<LibraryPlay | null>(null)
const loading = ref(true)
const error = ref('')
const playing = ref(false)
const showTransfer = ref(false)
/** 没接驱动的网盘：复制「链接 + 提取码」，用户自己打开网盘保存 */
async function copyShareLink() {
  const it = item.value
  if (!it?.shareUrl) return
  const text = shareCopyText(it.shareUrl, it.shareCode)
  try {
    await navigator.clipboard.writeText(text)
    toastOk(`${driveLabel(platformOf(it.shareUrl))}链接已复制`)
  } catch {
    toastError('浏览器不允许写剪贴板，请手动复制：' + text)
  }
}
const busy = ref(false)
const progressText = ref('')
/** 整季打包时哪些集没下下来，单独列出来方便照着补 */
const missingList = ref<string[]>([])

const stageRef = ref<any>(null)
/** 元数据到了再跳，之前先记着 */
const resumeAt = ref(0)

const id = computed(() => Number(route.params.id))
const cur = computed(() => Number(route.query.ep ?? 1) || 1)
const availables = computed(() => entries.value.filter((e) => e.available))

const statusLabel: Record<string, string> = { want: '待看', doing: '在看', done: '看完' }

function video(): HTMLVideoElement | null {
  return stageRef.value?.videoRef ?? null
}

async function load(autoplay = false) {
  loading.value = true
  error.value = ''
  try {
    const r = await libraryDetail(id.value)
    item.value = r.item
    entries.value = r.entries ?? []
    // 默认选集：第一个有资源的
    const first = availables.value[0]?.idx ?? 1
    const want = Number(route.query.ep ?? 0) || first
    if (autoplay || Number(route.query.ep ?? 0)) await startPlay(want)
    else play.value = null
  } catch (e: any) {
    error.value = e?.message || '读取失败'
  } finally {
    loading.value = false
  }
}

/* ---------- 刮削 ---------- */
// TMDB 只认片名 + 年份，重名的片子不少，所以默认先给候选让人点，
// 只有「几乎可以确定」的那条才自动用；宁可没海报，也不要贴成别的片。
const scBusy = ref(false)
const scOpen = ref(false)
const scQuery = ref('')
const scYear = ref(0)
const scCands = ref<ScrapeCandidate[]>([])
const scNote = ref('')

async function openCandidates(force = false) {
  scBusy.value = true
  scOpen.value = true
  scNote.value = ''
  error.value = ''
  try {
    if (!force) {
      // 先让服务端自己判断：够像就直接写回，省一次点击
      const r = await scrapeApply(id.value, {})
      if (r.applied) {
        scOpen.value = false
        toastOk('已经刮到了')
        await load()
        return
      }
      scCands.value = r.candidates ?? []
    }
    if (force || !scCands.value.length) {
      const r = await scrapeCandidates(id.value, scQuery.value.trim(), scYear.value)
      scCands.value = r.items ?? []
      scQuery.value = r.query
    }
    if (!scCands.value.length) scNote.value = 'TMDB 没搜到，改个片名再搜。'
  } catch (e: any) {
    scNote.value =
      e?.message ||
      '刮削没开，先去「设置 → 刮削」填 TMDB key。'
  } finally {
    scBusy.value = false
  }
}

async function searchCandidates() {
  scBusy.value = true
  scNote.value = ''
  try {
    const r = await scrapeCandidates(id.value, scQuery.value.trim(), scYear.value)
    scCands.value = r.items ?? []
    if (!r.items?.length) scNote.value = '没搜到，去掉副标题只留主名再试。'
  } catch (e: any) {
    scNote.value = e?.message || '搜索失败'
  } finally {
    scBusy.value = false
  }
}

async function pickCandidate(c: ScrapeCandidate) {
  scBusy.value = true
  try {
    await scrapeApply(id.value, { tmdbId: c.id, mediaType: c.mediaType })
    scOpen.value = false
    toastOk('海报和简介已更新')
    await load()
  } catch (e: any) {
    scNote.value = e?.message || '写回失败'
  } finally {
    scBusy.value = false
  }
}

async function clearScrape() {
  scBusy.value = true
  try {
    // 只清海报/简介这些「刮来的」字段，名字和选集不动
    await libraryPatch(id.value, {
      poster: '',
      overview: '',
      rating: 0,
      subtitle: '',
      scrapeState: 'none',
      scrapeSource: ''
    })
    toastOk('已去掉海报和简介')
    await load()
  } catch (e: any) {
    toastError(e?.message || '清除失败')
  } finally {
    scBusy.value = false
  }
}

async function startPlay(idx: number) {
  playing.value = true
  error.value = ''
  resumeAt.value = 0
  try {
    const p = await libraryPlay(id.value, idx)
    // 回到上次看到的位置：只在同一集、且进度超过 30 秒时才跳
    const r = savedResume()
    resumeAt.value = r && r.ep === idx && r.t > 30 ? r.t : 0
    play.value = p
    await nextTick()
    const el = video()
    if (el) el.playbackRate = 1
  } catch (e: any) {
    error.value = e?.message || '播放失败'
  }
}

/** PlayerStage 元数据到了：这里才跳得到位置 */
function onReady() {
  if (resumeAt.value > 0) {
    const el = video()
    if (el) el.currentTime = resumeAt.value
    resumeAt.value = 0
  }
}

/* ---------- 继续看：服务端优先，本机兜底 ---------- */

function savedResume(): { ep: number; t: number } | null {
  const it = item.value
  if (it?.lastSeconds && it.lastSeconds > 30) {
    return { ep: it.lastEpisode || 1, t: it.lastSeconds }
  }
  const mid = it?.mediaId
  if (!mid) return null
  try {
    const raw = localStorage.getItem(`looksaver.playProgress.${mid}`)
    if (!raw) return null
    const v = JSON.parse(raw)
    if (typeof v?.t !== 'number' || v.t < 30) return null
    return { ep: Number(v.ep ?? 1), t: v.t }
  } catch {
    return null
  }
}

function clock(s: number) {
  const m = Math.floor(s / 60)
  const ss = Math.floor(s % 60)
  const h = Math.floor(m / 60)
  return h
    ? `${h}:${String(m % 60).padStart(2, '0')}:${String(ss).padStart(2, '0')}`
    : `${m}:${String(ss).padStart(2, '0')}`
}

/* 详情页这个内嵌播放器也要上报进度：
   不然从这里看完，影库里那张卡的「继续看」还是旧位置。每 10 秒最多一次。 */
let lastReport = 0
const curEp = computed(() => Number(route.query.ep ?? 1) || 1)

function onTime() {
  const el = video()
  const it = item.value
  if (!el || !it?.mediaId) return
  const now = Date.now()
  if (now - lastReport < 10000) return
  lastReport = now
  const dur = Number.isFinite(el.duration) ? Math.round(el.duration) : 0
  void saveResume({
    mediaId: it.mediaId,
    edition: 0,
    episode: curEp.value,
    seconds: Math.round(el.currentTime),
    duration: dur
  }).catch(() => {})
}

function resumeWatch() {
  const r = savedResume()
  if (!r) return
  switchEp(r.ep)
}

function switchEp(idx: number) {
  router.replace({ name: 'libraryDetail', params: { id: String(id.value) }, query: { ep: String(idx) } })
  void startPlay(idx)
}

async function setStatus(s: 'want' | 'doing' | 'done') {
  if (!item.value) return
  busy.value = true
  try {
    const r = await libraryPatch(id.value, { status: s })
    item.value = r.item
    toastOk(`已标为「${statusLabel[s]}」`)
  } finally {
    busy.value = false
  }
}

// 下载：本集 / 整季。「哪几集失败」由后端如实报回来
async function download(all: boolean) {
  if (!item.value) return
  busy.value = true
  progressText.value = '正在建任务…'
  try {
    const eps = all ? availables.value.map((e) => e.idx) : [cur.value]
    const job = await libraryDownload(id.value, eps)
    progressText.value = '已加入任务中心，正在下载…'
    await poll(job.jobId)
  } catch (e: any) {
    progressText.value = ''
    toastError(e?.message || '下载失败')
  } finally {
    busy.value = false
  }
}

async function poll(jobId: number) {
  for (let i = 0; i < 600; i++) {
    const j = await fetchMediaDownload(jobId)
    if (j.status === 'done') {
      progressText.value = j.pack ? `打包完成：${j.fileName || ''}` : `下载完成：${j.fileName || ''}`
      // 整季打包时个别集下不下来，就把是哪几集直接摊开说，别只报个数字
      if (j.missing?.length) {
        missingList.value = j.missing
        progressText.value += `；以下 ${j.missing.length} 集没下下来：${j.missing.join('、')}`
        toastError(`有 ${j.missing.length} 集失败：${j.missing.join('、')}`)
        return
      }
      toastOk('下载完成，去任务中心取文件')
      return
    }
    if (j.status === 'failed') {
      progressText.value = ''
      toastError(j.error || '下载失败')
      return
    }
    progressText.value = `下载中 ${j.progress ?? 0}%`
    await new Promise((r) => setTimeout(r, 2000))
  }
}

async function remove() {
  if (!item.value) return
  const ok = await confirm({
    title: `把「${item.value.title}」移出影库？`,
    message: '条目会一起删掉，源站上的东西不受影响。',
    okText: '移出',
    danger: true
  })
  if (!ok) return
  await libraryDelete(id.value)
  toastOk('已移出影库')
  router.push({ name: 'library' })
}

watch(() => route.params.id, () => void load())
void load()
onBeforeUnmount(() => {
  resumeAt.value = 0
})
</script>

<template>
  <section v-if="loading" class="state">正在读影库…</section>

  <section v-else-if="!item" class="state">
    <p>{{ error || '这件作品不在影库里' }}</p>
    <AppButton size="sm" @click="router.push('/library')">回影库</AppButton>
  </section>

  <template v-else>
    <div class="crumb">
      <RouterLink to="/library">← 影库</RouterLink>
      <span class="sep">/</span>
      <span class="muted">{{ item.kindLabel }} · {{ item.title }}</span>
    </div>

    <div class="top">
      <div class="main">
        <PlayerStage
          ref="stageRef"
          :src="play?.url"
          :mode="(play?.mode === 'file' ? 'file' : 'hls')"
          :poster="item.poster ? imgUrl(item.poster) : undefined"
          :loading="playing && !play"
          :cover="!play"
          :cover-text="availables.length ? '在线看' : '没有可播的集'"
          :placeholder="item.title"
          :badge="play ? `第 ${cur} 集 / 共 ${entries.length} 集` : ''"
          @time="onTime"
          @pause="lastReport = 0; onTime()"
          @ready="onReady"
          @fatal="error = $event"
          @cover-click="availables.length && switchEp(availables[0]?.idx ?? 1)"
        >
          <template #overlay>
            <p v-if="error" class="err-line">{{ error }}</p>
          </template>
        </PlayerStage>

        <!-- 舞台下的即时操作：追剧时最常按的两个 -->
        <div class="quick">
          <span class="q-tag num">
            {{ play ? `正在看 第 ${cur} 集` : `${entries.length} 集 · ${availables.length} 集可播` }}
          </span>
          <span class="grow" />
          <AppButton size="sm" :disabled="!play || cur <= 1" @click="switchEp(cur - 1)">上一集</AppButton>
          <AppButton size="sm" variant="primary" :disabled="!play || cur >= entries.length" @click="switchEp(cur + 1)">
            下一集
          </AppButton>
        </div>

        <section class="eps-panel">
          <EpisodePicker
            :items="entries"
            :current="play ? cur : 0"
            :min="64"
            :hint="`${availables.length} / ${entries.length} 集可播`"
            @pick="switchEp"
          />
          <p class="hint">
            灰色是没有地址的集，点不动。
          </p>
        </section>
      </div>

      <aside class="info">
        <h1>{{ item.title }}</h1>
        <p class="sub">
          <span v-if="item.year" class="num">{{ item.year }}</span>
          <span v-if="item.rating" class="score num">★ {{ item.rating.toFixed(1) }}</span>
          <span v-if="item.entries" class="num">{{ item.entries }} 集</span>
          <span class="chip">{{ statusLabel[item.status] }}</span>
        </p>
        <p class="ov">{{ item.overview || '还没有简介。' }}</p>

        <div class="scrape">
          <span class="sc-src" v-if="item.scrapeSource && item.scrapeSource.startsWith('tmdb')">
            已刮削 · {{ item.scrapeSource.replace('tmdb:', 'TMDB ') }}
          </span>
          <span class="sc-src pending" v-else>未刮削</span>
          <AppButton size="sm" :disabled="scBusy" @click="openCandidates(!!item.scrapeSource)">
            {{ scBusy ? '匹配中…' : item.scrapeSource ? '重新匹配' : '刮削' }}
          </AppButton>
          <AppButton v-if="item.poster" size="sm" :disabled="scBusy" @click="clearScrape()">去掉海报</AppButton>
        </div>

        <div class="actions">
          <AppButton variant="primary" size="sm" :disabled="!availables.length" @click="switchEp(cur)">
            在线看
          </AppButton>
          <AppButton
            v-if="savedResume()"
            size="sm"
            :title="`上次看到第 ${savedResume()!.ep} 集 ${clock(savedResume()!.t)}，点这里接着看`"
            @click="resumeWatch()"
          >
            继续看 {{ clock(savedResume()!.t) }}
          </AppButton>
          <AppButton size="sm" :disabled="busy || !availables.length" @click="download(false)">
            下载本集
          </AppButton>
          <AppButton size="sm" :disabled="busy || availables.length < 2" @click="download(true)">
            整季打包
          </AppButton>
          <AppButton v-if="item.shareUrl && canTransfer(item.shareUrl)" size="sm" @click="showTransfer = true">
            转存
          </AppButton>
          <AppButton v-else-if="item.shareUrl" size="sm" @click="copyShareLink">
            复制链接{{ item.shareCode ? '和提取码' : '' }}
          </AppButton>
        </div>

        <div class="status">
          <span class="k">状态</span>
          <button
            v-for="s in (['want', 'doing', 'done'] as const)"
            :key="s"
            class="pill"
            :class="{ on: item.status === s }"
            :disabled="busy"
            @click="setStatus(s)"
          >
            {{ statusLabel[s] }}
          </button>
        </div>

        <p v-if="progressText" class="prog">{{ progressText }}</p>
        <ul v-if="missingList.length" class="missing">
          <li v-for="(m, i) in missingList" :key="i">✕ {{ m }} 没下下来（源上可能缺这一集）</li>
        </ul>
        <button class="danger" type="button" @click="remove">移出影库</button>

        <!-- 刮削候选：片名对上了才点，点了才写回 -->
        <div v-if="scOpen" class="sc-panel">
          <div class="sc-head">
            <strong>找这张作品在 TMDB 上是哪一部</strong>
            <button class="sc-x" type="button" @click="scOpen = false">✕</button>
          </div>
          <div class="sc-search">
            <input v-model="scQuery" class="sc-q" :placeholder="item.title" @keyup.enter="searchCandidates()" />
            <input v-model.number="scYear" class="sc-y" type="number" placeholder="年份" />
            <AppButton size="sm" :disabled="scBusy" @click="searchCandidates()">搜</AppButton>
          </div>
          <p v-if="scNote" class="sc-note">{{ scNote }}</p>
          <ul v-if="scCands.length" class="sc-list">
            <li v-for="c in scCands" :key="c.mediaType + c.id">
              <button class="sc-item" type="button" :disabled="scBusy" @click="pickCandidate(c)">
                <img v-if="c.poster" :src="imgUrl(c.poster)" :alt="c.title" loading="lazy" />
                <span v-else class="sc-ph">{{ c.title.slice(0, 2) }}</span>
                <span class="sc-meta">
                  <b>{{ c.title }}</b>
                  <em>
                    {{ c.mediaType === 'tv' ? '剧集' : '电影' }}
                    <template v-if="c.year"> · {{ c.year }}</template>
                    <template v-if="c.rating"> · ★ {{ c.rating.toFixed(1) }}</template>
                  </em>
                  <span class="sc-ov">{{ c.overview || '（这部没有简介）' }}</span>
                </span>
              </button>
            </li>
          </ul>
          <p class="sc-tip">都不是？去掉副标题只留主名再搜。</p>
        </div>
      </aside>
    </div>

    <TransferDialog
      v-if="showTransfer"
      :title="item.title"
      :share-url="item.shareUrl"
      :passcode="item.shareCode"
      @close="showTransfer = false"
    />
  </template>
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

.top {
  display: grid;
  grid-template-columns: minmax(0, 1fr) 336px;
  gap: var(--sp-5);
  align-items: start;
}

.main {
  min-width: 0;
}

.err-line {
  position: absolute;
  inset: 0;
  margin: 0;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: var(--sp-6);
  text-align: center;
  background: rgba(6, 9, 8, 0.72);
  color: #ffd9cb;
  font-size: var(--fz-body-s);
  line-height: 1.7;
  backdrop-filter: blur(2px);
}

.quick {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  margin-top: var(--sp-3);
  padding: 9px 14px;
  border: 1px solid var(--line);
  border-radius: 12px;
  background: var(--surface);
  box-shadow: var(--shadow-sm);
}

.q-tag {
  font-size: var(--fz-caption);
  color: var(--ink-3);
}

.grow {
  flex: 1;
}

.eps-panel {
  margin-top: var(--sp-5);
  padding: 16px;
  border: 1px solid var(--line);
  border-radius: 14px;
  background: var(--surface);
  box-shadow: var(--shadow-sm);
}

.hint {
  margin: 12px 0 0;
  font-size: var(--fz-caption);
  color: var(--ink-3);
  line-height: 1.6;
}

/* ---------- 右侧信息 ---------- */

.info {
  position: sticky;
  top: calc(var(--nav-h) + 12px);
  display: flex;
  flex-direction: column;
  padding: 18px;
  border: 1px solid var(--line);
  border-radius: 14px;
  background: var(--surface);
  box-shadow: var(--shadow-sm);
}

.info h1 {
  font-family: var(--font-serif);
  font-size: var(--fz-h2);
  margin: 0 0 var(--sp-2);
  line-height: 1.3;
}

.sub {
  display: flex;
  gap: var(--sp-3);
  align-items: center;
  flex-wrap: wrap;
  margin: 0 0 var(--sp-3);
  font-size: var(--fz-caption);
  color: var(--ink-3);
}

.score {
  color: var(--warn);
}

.chip {
  padding: 2px 8px;
  border-radius: 999px;
  background: var(--accent-soft);
  color: var(--accent);
}

.ov {
  font-size: var(--fz-body-s);
  color: var(--ink-2);
  line-height: 1.7;
  margin: 0 0 var(--sp-4);
  max-height: 132px;
  overflow: auto;
}

.actions {
  display: flex;
  gap: var(--sp-2);
  flex-wrap: wrap;
  margin-bottom: var(--sp-4);
}

.status {
  display: flex;
  align-items: center;
  gap: 6px;
  margin-bottom: var(--sp-3);
  padding-top: var(--sp-3);
  border-top: 1px solid var(--line-2);
}

.status .k {
  font-size: var(--fz-caption);
  color: var(--ink-3);
  margin-right: 4px;
}

.pill {
  border: 1px solid var(--line);
  background: var(--surface);
  color: var(--ink-2);
  font-size: var(--fz-caption);
  padding: 4px 10px;
  border-radius: 999px;
  cursor: pointer;
}

.pill.on {
  background: var(--accent);
  border-color: var(--accent);
  color: #fff;
}

.prog {
  font-size: var(--fz-caption);
  color: var(--accent);
  margin: 0 0 var(--sp-3);
}

.danger {
  align-self: flex-start;
  border: 0;
  background: transparent;
  color: var(--ink-3);
  font-size: var(--fz-caption);
  cursor: pointer;
  padding: 0;
}

.danger:hover {
  color: var(--warn);
}

.state {
  padding: var(--sp-10) 0;
  color: var(--ink-2);
}

/* 打包时没下下来的那几集 */
.missing {
  margin: 0;
  padding: 8px 10px;
  list-style: none;
  border-radius: 8px;
  background: #fdf3f2;
  color: #9b3b32;
  font-size: 12px;
  line-height: 1.7;
}

@media (max-width: 980px) {
  .top {
    grid-template-columns: minmax(0, 1fr);
  }

  .info {
    position: static;
  }
}

/* 刮削入口 + 候选面板 */
.scrape {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  flex-wrap: wrap;
  margin-bottom: var(--sp-4);
}

.sc-src {
  font-size: 11px;
  padding: 2px 8px;
  border-radius: 999px;
  background: var(--brand-soft, #e8f0ed);
  color: var(--brand, #2f6b5f);
}

.sc-src.pending {
  background: var(--surface-2);
  color: var(--ink-3);
}

.sc-panel {
  margin-top: var(--sp-3);
  padding: var(--sp-3);
  border: 1px solid var(--line);
  border-radius: 10px;
  background: var(--surface-2);
}

.sc-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  font-size: var(--fz-body-s);
  margin-bottom: 8px;
}

.sc-x {
  border: 0;
  background: none;
  color: var(--ink-3);
  cursor: pointer;
  font-size: 13px;
}

.sc-search {
  display: flex;
  gap: 6px;
}

.sc-q {
  flex: 1;
  min-width: 0;
  height: 30px;
  padding: 0 10px;
  border: 1px solid var(--line);
  border-radius: 8px;
  background: var(--surface);
  font-size: var(--fz-body-s);
}

.sc-y {
  width: 76px;
  height: 30px;
  padding: 0 8px;
  border: 1px solid var(--line);
  border-radius: 8px;
  background: var(--surface);
  font-size: var(--fz-body-s);
}

.sc-note {
  margin: 8px 0 0;
  font-size: 12px;
  color: #9b3b32;
  line-height: 1.6;
}

.sc-list {
  margin: 8px 0 0;
  padding: 0;
  list-style: none;
  display: flex;
  flex-direction: column;
  gap: 6px;
  max-height: 340px;
  overflow-y: auto;
}

.sc-item {
  display: flex;
  gap: 10px;
  width: 100%;
  padding: 6px;
  text-align: left;
  border: 1px solid transparent;
  border-radius: 8px;
  background: var(--surface);
  cursor: pointer;
}

.sc-item:hover:not(:disabled) {
  border-color: var(--brand, #2f6b5f);
}

.sc-item img,
.sc-ph {
  width: 44px;
  height: 66px;
  flex: none;
  border-radius: 4px;
  object-fit: cover;
  background: var(--surface-2);
}

.sc-ph {
  display: flex;
  align-items: center;
  justify-content: center;
  font-size: 12px;
  color: var(--ink-3);
}

.sc-meta {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}

.sc-meta b {
  font-size: 13px;
  font-weight: 600;
}

.sc-meta em {
  font-style: normal;
  font-size: 11px;
  color: var(--ink-3);
}

.sc-ov {
  font-size: 11px;
  color: var(--ink-2);
  line-height: 1.5;
  display: -webkit-box;
  -webkit-line-clamp: 2;
  -webkit-box-orient: vertical;
  overflow: hidden;
}

.sc-tip {
  margin: 8px 0 0;
  font-size: 11px;
  color: var(--ink-3);
  line-height: 1.6;
}
</style>