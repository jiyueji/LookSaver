<script setup lang="ts">
// 「推荐源」弹窗：从本机清单里勾几条影视源一次加进来。
//
// 清单不是内置的：后端只读 data/recommend_sources.json，仓库里没有任何地址。
// 所以这个弹窗在别人的机器上可能是空的，空态要写清楚去哪儿放清单。
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import AppButton from './AppButton.vue'
import {
  mediaSourcesRecommend,
  mediaSourceQRNew,
  mediaSourceQRCheck,
  saveMediaSourceCookie,
  ApiError,
  type MediaSourceConfig,
  type RecommendCatalog,
  type RecommendSourceItem,
  type MediaQRLogin
} from '../api/client'

const props = defineProps<{ existing: MediaSourceConfig[]; mode?: 'tv' | 'music' }>()
const emit = defineEmits<{ close: []; pick: [items: RecommendSourceItem[]]; saved: [] }>()

/** 影视 tab 只看采集站，音乐 tab 只看音乐接口 */
const kind = computed(() => (props.mode === 'music' ? 'music' : 'cms'))
function typeOf(it: RecommendSourceItem) {
  return it.type === 'music' ? 'music' : 'cms'
}

const cat = ref<RecommendCatalog | null>(null)
const loading = ref(true)
const err = ref('')
const picked = ref<Record<string, boolean>>({})
/** 只看还没加过的：清单跟现有配置重合时（默认就是自己的源），这个开关最省事 */
const onlyNew = ref(false)

const haveBase = computed(
  () => new Set(props.existing.filter((s) => s.type === kind.value).map((s) => s.base))
)
const allGroups = computed(() =>
  (cat.value?.groups ?? [])
    .map((g) => ({ ...g, items: g.items.filter((i) => typeOf(i) === kind.value) }))
    .filter((g) => g.items.length > 0)
)
const groups = computed(() =>
  allGroups.value
    .map((g) => ({ ...g, items: onlyNew.value ? g.items.filter((i) => !haveBase.value.has(i.base)) : g.items }))
    .filter((g) => g.items.length > 0)
)
const total = computed(() => allGroups.value.reduce((n, g) => n + g.items.length, 0))
const added = computed(() => allGroups.value.reduce((n, g) => n + g.items.filter((i) => haveBase.value.has(i.base)).length, 0))
const pickedCount = computed(() => allGroups.value.reduce((n, g) => n + g.items.filter((i) => picked.value[i.base]).length, 0))

/** 普通资源那一组：全选普通资源只勾它，跟截图里的三个按钮对应 */
function isNormal(name: string) {
  return name.includes('普通') || name.includes('常用')
}

async function load() {
  loading.value = true
  err.value = ''
  try {
    cat.value = await mediaSourcesRecommend()
  } catch (e: any) {
    err.value = e instanceof ApiError ? e.message : '读取推荐清单失败'
  } finally {
    loading.value = false
  }
}

function setAll(on: boolean, onlyNormal = false) {
  const next: Record<string, boolean> = {}
  for (const g of groups.value) {
    if (onlyNormal && !isNormal(g.name)) continue
    for (const it of g.items) {
      if (haveBase.value.has(it.base)) continue
      next[it.base] = on
    }
  }
  picked.value = next
}

function toggle(base: string) {
  if (haveBase.value.has(base)) return
  picked.value = { ...picked.value, [base]: !picked.value[base] }
}

function confirm() {
  const out: RecommendSourceItem[] = []
  for (const g of groups.value) {
    for (const it of g.items) {
      if (picked.value[it.base] && !haveBase.value.has(it.base)) out.push(it)
    }
  }
  emit('pick', out)
}

/* ---------- 音乐源登录态：只对网易云开放「填 Cookie / 扫码登录」 ---------- */

/** 只有网易官网直连这一种能用 Cookie 解锁会员曲，其它音乐源各自管登录 */
function isNetease(it: RecommendSourceItem) {
  return typeOf(it) === 'music' && /music\.163\.com/i.test(it.base)
}

/** 现有配置里这条源存的 Cookie（空字符串表示没登录） */
function cookieOf(it: RecommendSourceItem) {
  const hit = props.existing.find(
    (s) => s.type === 'music' && s.base.replace(/\/+$/, '') === it.base.replace(/\/+$/, '')
  )
  return (hit?.cookie ?? '').trim()
}

const cookieOpen = ref(false)
const cookieBase = ref('')
const cookieName = ref('')
const cookieText = ref('')
const savingCookie = ref(false)
const cookieErr = ref('')

function openCookie(it: RecommendSourceItem) {
  cookieBase.value = it.base
  cookieName.value = it.name
  cookieText.value = cookieOf(it)
  cookieErr.value = ''
  cookieOpen.value = true
}

async function submitCookie() {
  savingCookie.value = true
  cookieErr.value = ''
  try {
    await saveMediaSourceCookie({
      name: cookieName.value,
      base: cookieBase.value,
      cookie: cookieText.value.trim()
    })
    cookieOpen.value = false
    emit('saved')
  } catch (e: any) {
    cookieErr.value = e instanceof ApiError ? e.message : '保存失败'
  } finally {
    savingCookie.value = false
  }
}

const qrOpen = ref(false)
const qrBase = ref('')
const qrName = ref('')
const qrData = ref<MediaQRLogin | null>(null)
const qrState = ref<'loading' | 'waiting' | 'scanned' | 'confirmed' | 'expired' | 'failed' | ''>('')
const qrMsg = ref('')
const qrDone = ref(false)
let qrTimer: number | undefined
let qrSaved = false

function stopQR() {
  if (qrTimer) {
    window.clearInterval(qrTimer)
    qrTimer = undefined
  }
}

async function openQR(it: RecommendSourceItem) {
  qrBase.value = it.base
  qrName.value = it.name
  qrOpen.value = true
  qrDone.value = false
  qrSaved = false
  await loadQR()
}

async function loadQR() {
  stopQR()
  qrData.value = null
  qrState.value = 'loading'
  qrMsg.value = '正在生成二维码…'
  try {
    qrData.value = await mediaSourceQRNew()
    qrState.value = 'waiting'
    qrMsg.value = '打开网易云音乐 App，扫这个码'
    qrTimer = window.setInterval(pollQR, 2000)
  } catch (e: any) {
    qrState.value = 'failed'
    qrMsg.value = e instanceof ApiError ? e.message : '拿不到二维码'
  }
}

async function pollQR() {
  if (!qrData.value || qrDone.value) return
  try {
    const st = await mediaSourceQRCheck(qrData.value.key)
    qrState.value = st.state
    qrMsg.value = st.msg
    if (st.state === 'confirmed' && st.cookie) {
      qrDone.value = true
      stopQR()
      await saveMediaSourceCookie({ name: qrName.value, base: qrBase.value, cookie: st.cookie })
      qrSaved = true
      qrMsg.value = '登录成功，Cookie 已存到本机'
      emit('saved')
      window.setTimeout(closeQR, 1400)
    } else if (st.state === 'expired' || st.state === 'failed') {
      qrDone.value = true
      stopQR()
    }
  } catch {
    // 轮询失败不打断，下一轮再试；网络彻底断时用户关掉重开即可
  }
}

function closeQR() {
  stopQR()
  qrOpen.value = false
  if (qrSaved) emit('saved')
}

onMounted(load)
onBeforeUnmount(stopQR)
</script>

<template>
  <div class="mask" @click.self="emit('close')">
    <div class="modal" role="dialog" aria-label="推荐源">
      <header class="hd">
        <div>
          <h3>推荐源</h3>
          <p class="sub">
            从本机清单选源加入。
            <span v-if="total">共 {{ total }} 条，已加 {{ added }} 条。</span>
          </p>
        </div>
        <button class="x" type="button" aria-label="关闭" @click="emit('close')">×</button>
      </header>

      <div v-if="!loading && total" class="tools">
        <button class="tbtn" type="button" @click="setAll(true)">全选</button>
        <button class="tbtn" type="button" @click="setAll(false)">全不选</button>
        <button
          v-if="groups.some((g) => isNormal(g.name))"
          class="tbtn"
          type="button"
          @click="setAll(true, true)"
        >
          全选普通资源
        </button>
        <label class="only">
          <input v-model="onlyNew" type="checkbox" />
          只看还没加过的
        </label>
        <span class="spacer" />
        <span class="cnt">已选 <b>{{ pickedCount }}</b> 条</span>
      </div>

      <div class="body">
        <p v-if="loading" class="hint">正在读清单…</p>
        <p v-else-if="err" class="hint bad">{{ err }}</p>

        <template v-else-if="!total">
          <p class="hint">还没有{{ kind === 'music' ? '音乐源' : '影视源' }}推荐。</p>
          <p class="hint">
            放一份 <code>recommend_sources.json</code> 到 <code>{{ cat?.path || 'data/recommend_sources.json' }}</code>。
            格式：<code>{"groups":[{"name":"组名","items":[{"name":"名字","base":"http://…"}]}]}</code>，
            也可以直接给 <code>[{"name":…,"base":…}]</code> 数组。
          </p>
        </template>

        <p v-else-if="!groups.length" class="hint">
          清单里的源都已经加过了。取消「只看还没加过的」可以看全部。
        </p>

        <template v-else>
          <section v-for="g in groups" :key="g.name" class="grp">
            <h4>
              {{ g.name }} <span class="num">{{ g.items.length }}</span>
            </h4>
            <ul>
              <li
                v-for="it in g.items"
                :key="it.base"
                :class="{ have: haveBase.has(it.base), wide: isNetease(it) }"
              >
                <label>
                  <input
                    type="checkbox"
                    :checked="!!picked[it.base] || haveBase.has(it.base)"
                    :disabled="haveBase.has(it.base)"
                    @change="toggle(it.base)"
                  />
                  <span class="nm" :title="it.base">{{ it.name }}</span>
                  <span v-if="haveBase.has(it.base)" class="tag">已添加</span>
                  <span v-else-if="it.note" class="note" :title="it.note">{{ it.note }}</span>
                </label>
                <span v-if="isNetease(it)" class="acts">
                  <button class="mini" type="button" @click.stop="openCookie(it)">
                    {{ cookieOf(it) ? '改 Cookie' : '填 Cookie' }}
                  </button>
                  <button class="mini" type="button" @click.stop="openQR(it)">扫码登录</button>
                  <span v-if="cookieOf(it)" class="on">已登录</span>
                </span>
              </li>
            </ul>
          </section>
        </template>
      </div>

      <footer class="ft">
        <span class="hint">加入后不自动检测。</span>
        <span class="spacer" />
        <AppButton size="sm" @click="emit('close')">取消</AppButton>
        <AppButton size="sm" variant="primary" :disabled="!pickedCount" @click="confirm">
          加入选中的 {{ pickedCount }} 条
        </AppButton>
      </footer>

      <!-- 填 Cookie：登录态存在本机配置里，播放时跟着请求走 -->
      <div v-if="cookieOpen" class="dlg-mask" @click.self="cookieOpen = false">
        <div class="dlg" role="dialog" aria-label="填 Cookie">
          <h4>填 Cookie · {{ cookieName }}</h4>
          <p class="hint">
            登录 music.163.com 后，把浏览器里的 <code>MUSIC_U=…</code> 整段粘进来。账号有会员才拿得到会员曲的直链。
          </p>
          <textarea
            v-model="cookieText"
            rows="3"
            spellcheck="false"
            placeholder="MUSIC_U=xxxx; __csrf=yyyy; NMTID=zzzz"
          />
          <p v-if="cookieErr" class="hint bad">{{ cookieErr }}</p>
          <div class="dlg-ft">
            <button class="mini" type="button" @click="cookieText = ''">清空（退出登录）</button>
            <span class="spacer" />
            <AppButton size="sm" @click="cookieOpen = false">取消</AppButton>
            <AppButton size="sm" variant="primary" :disabled="savingCookie" @click="submitCookie">
              {{ savingCookie ? '保存中…' : '保存' }}
            </AppButton>
          </div>
        </div>
      </div>

      <!-- 扫码登录：后端出二维码，前端每两秒问一次扫没扫 -->
      <div v-if="qrOpen" class="dlg-mask" @click.self="closeQR">
        <div class="dlg qr" role="dialog" aria-label="扫码登录">
          <h4>扫码登录 · {{ qrName }}</h4>
          <div class="qr-box">
            <img v-if="qrData" :src="qrData.image" alt="登录二维码" />
            <span v-else class="qr-hold">…</span>
          </div>
          <p class="hint" :class="{ bad: qrState === 'failed' }">{{ qrMsg }}</p>
          <div class="dlg-ft">
            <button v-if="qrState === 'expired' || qrState === 'failed'" class="mini" type="button" @click="loadQR">
              换一张
            </button>
            <span class="spacer" />
            <AppButton size="sm" @click="closeQR">关闭</AppButton>
          </div>
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.mask {
  position: fixed;
  inset: 0;
  z-index: 60;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: var(--sp-4);
  background: rgb(20 24 22 / 42%);
  backdrop-filter: blur(2px);
}

.modal {
  display: flex;
  flex-direction: column;
  position: relative;
  width: min(680px, 100%);
  max-height: min(78vh, 720px);
  background: var(--surface);
  border: 1px solid var(--line);
  border-radius: var(--r-8);
  box-shadow: 0 24px 60px rgb(0 0 0 / 18%);
  overflow: hidden;
}

.hd {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: var(--sp-3);
  padding: var(--sp-4) var(--sp-5) var(--sp-3);
  border-bottom: 1px solid var(--line);
}

.hd h3 {
  margin: 0 0 4px;
  font-family: var(--font-serif);
  font-size: var(--fz-h3);
  color: var(--ink);
}

.sub {
  margin: 0;
  color: var(--ink-3);
  font-size: var(--fz-caption);
  line-height: 1.6;
}

.x {
  border: 0;
  background: transparent;
  color: var(--ink-3);
  font-size: 20px;
  line-height: 1;
  cursor: pointer;
  padding: 2px 4px;
}

.x:hover {
  color: var(--ink);
}

.tools {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  padding: var(--sp-3) var(--sp-5);
  border-bottom: 1px dashed var(--line-2);
  flex-wrap: wrap;
}

.tbtn {
  height: 28px;
  padding: 0 12px;
  border: 1px solid var(--line);
  border-radius: 999px;
  background: var(--surface);
  color: var(--ink-2);
  font-size: var(--fz-caption);
  cursor: pointer;
}

.tbtn:hover {
  border-color: var(--accent);
  color: var(--accent);
}

.spacer {
  flex: 1 1 auto;
}

.only {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  color: var(--ink-3);
  font-size: var(--fz-caption);
  cursor: pointer;
}

.only input {
  accent-color: var(--accent);
}

.cnt {
  color: var(--ink-3);
  font-size: var(--fz-caption);
}

.cnt b {
  color: var(--accent);
  font-size: var(--fz-body-s);
}

.body {
  padding: var(--sp-3) var(--sp-5);
  overflow-y: auto;
}

.grp + .grp {
  margin-top: var(--sp-3);
}

.grp h4 {
  display: flex;
  align-items: center;
  gap: 6px;
  margin: 0 0 var(--sp-2);
  font-size: var(--fz-body-s);
  color: var(--ink-2);
  font-weight: 500;
}

.grp h4 .num {
  color: var(--ink-3);
  font-size: var(--fz-caption);
  font-weight: 400;
}

.grp ul {
  list-style: none;
  margin: 0;
  padding: 0;
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 2px 12px;
}

/* 带「填 Cookie / 扫码登录」的那种行要让出宽度，占满一整行 */
.grp li {
  display: flex;
  align-items: center;
  gap: 4px;
  min-width: 0;
}

.grp li.wide {
  grid-column: 1 / -1;
}

.acts {
  display: flex;
  align-items: center;
  gap: 6px;
  flex: none;
  padding-right: 4px;
}

.mini {
  height: 24px;
  padding: 0 10px;
  border: 1px solid var(--line);
  border-radius: 999px;
  background: var(--surface);
  color: var(--ink-2);
  font-size: var(--fz-caption);
  line-height: 1;
  cursor: pointer;
  white-space: nowrap;
}

.mini:hover {
  border-color: var(--accent);
  color: var(--accent);
}

.on {
  color: var(--accent);
  font-size: var(--fz-caption);
  white-space: nowrap;
}

/* 弹窗里的弹窗：Cookie 输入 / 扫码。类名别用 .sub，会跟上面副标题撞样式。
   用 fixed 铺满视口——挂在推荐源弹窗里的话，高度会被那个弹窗的 274px 卡住，二维码都放不下。 */
.dlg-mask {
  position: fixed;
  inset: 0;
  z-index: 70;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: var(--sp-4);
  background: rgb(20 24 22 / 34%);
}

.dlg {
  width: min(460px, 100%);
  max-height: min(78vh, 640px);
  overflow-y: auto;
  background: var(--surface);
  border: 1px solid var(--line);
  border-radius: var(--r-8);
  box-shadow: 0 18px 44px rgb(0 0 0 / 16%);
  padding: var(--sp-4) var(--sp-5);
}

.dlg h4 {
  margin: 0 0 var(--sp-2);
  font-family: var(--font-serif);
  font-size: var(--fz-body);
  color: var(--ink);
}

.dlg textarea {
  width: 100%;
  box-sizing: border-box;
  margin: var(--sp-2) 0;
  padding: 8px 10px;
  border: 1px solid var(--line);
  border-radius: var(--r-6);
  background: var(--surface-2);
  color: var(--ink);
  font-family: var(--font-mono, ui-monospace, monospace);
  font-size: var(--fz-caption);
  line-height: 1.6;
  resize: none;
}

.dlg-ft {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  margin-top: var(--sp-3);
}

.dlg-ft .spacer {
  flex: 1 1 auto;
}

.dlg.qr {
  width: min(360px, 100%);
  text-align: center;
}

.qr-box {
  display: flex;
  align-items: center;
  justify-content: center;
  margin: var(--sp-3) auto;
  width: 240px;
  height: 240px;
  border: 1px solid var(--line-2);
  border-radius: var(--r-6);
  background: #fff;
  overflow: hidden;
}

.qr-box img {
  width: 100%;
  height: 100%;
  object-fit: contain;
}

.qr-hold {
  color: var(--ink-3);
  font-size: 24px;
}

.dlg.qr .hint {
  min-height: 1.7em;
}

.grp li label {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 7px 8px;
  border-radius: var(--r-6);
  cursor: pointer;
  min-width: 0;
  flex: 1 1 auto;
}

.grp li label:hover {
  background: var(--surface-2);
}

.grp li input {
  accent-color: var(--accent);
  flex: none;
}

.nm {
  flex: 1 1 auto;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--ink);
  font-size: var(--fz-body-s);
}

.note {
  flex: none;
  color: var(--ink-3);
  font-size: var(--fz-caption);
  max-width: 40%;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* 已添加的行只把文字压灰，右边的「填 Cookie / 扫码登录」要照常清楚可点 */
.grp li.have label {
  opacity: 0.45;
  cursor: default;
}

.tag {
  flex: none;
  padding: 1px 6px;
  border-radius: var(--r-6);
  background: var(--surface-2);
  color: var(--ink-3);
  font-size: var(--fz-caption);
}

.ft {
  display: flex;
  align-items: center;
  gap: var(--sp-3);
  padding: var(--sp-3) var(--sp-5);
  border-top: 1px solid var(--line);
  flex-wrap: wrap;
}

.hint {
  margin: 0;
  color: var(--ink-3);
  font-size: var(--fz-caption);
  line-height: 1.7;
}

.hint.bad {
  color: var(--warn);
}

.hint code {
  font-size: 0.94em;
  padding: 1px 4px;
  border-radius: 4px;
  background: var(--surface-2);
}

@media (max-width: 620px) {
  .grp ul {
    grid-template-columns: minmax(0, 1fr);
  }
}
</style>