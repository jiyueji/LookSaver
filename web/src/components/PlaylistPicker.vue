<script setup lang="ts">
// 选歌单：把一首歌放进哪个歌单。带搜索、可现场新建。
//
// 三处用到它：搜索结果入库后、音乐详情入库后、音仓行内「加歌单」。
import { computed, onMounted, ref } from 'vue'
import AppButton from './AppButton.vue'
import AppDialog from './AppDialog.vue'
import {
  listPlaylists,
  createPlaylist,
  addPlaylistTrack,
  removePlaylistTrack,
  ApiError,
  type PlaylistRow
} from '../api/client'

const props = defineProps<{
  /** 要加进去的库内条目 id */
  itemId: number
  /** 当前所在歌单（在歌单页里加歌时高亮它） */
  current?: number | 'all'
  title?: string
  /** 「全部音乐」里的曲目数，用于把虚拟歌单也显示成一项 */
  allCount?: number
  /** 选「全部音乐」时向用户解释一句 */
  allHint?: string
}>()

const emit = defineEmits<{ close: []; added: [id: number, name: string] }>()

const list = ref<PlaylistRow[]>([])
const loading = ref(true)
const err = ref('')
const kw = ref('')
const picked = ref<number>(0)
const busy = ref(false)

// 新建歌单：同一个弹窗里换个状态，不叠第二个弹窗
const creating = ref(false)
const newName = ref('')
const createErr = ref('')

const filtered = computed(() => {
  const k = kw.value.trim().toLowerCase()
  if (!k) return list.value
  return list.value.filter((p) => p.name.toLowerCase().includes(k))
})

// 「全部音乐」是音仓的默认归属，不是数据库里的一张表：永远排在第一项，
// 选中它等于「不加进任何自定义歌单」（在歌单里操作时就是移出这个歌单）。
const ALL_ID = 0
const allChecked = computed(() => picked.value === ALL_ID)
/** 在某个歌单里操作是「移出」，刚入库或在全部音乐里就是「本来就放着」 */
const inRealList = computed(() => typeof props.current === 'number' && props.current > 0)
const allLabel = computed(() => (inRealList.value ? '只留在全部音乐' : '就放全部音乐'))
const allHintText = computed(
  () =>
    props.allHint ||
    (inRealList.value
      ? '选它会把这首歌从当前歌单里移出，仍然留在全部音乐'
      : '不选歌单也没关系，歌本来就留在全部音乐里')
)
/** 选中的就是这首歌现在所在的歌单：再点一次没意义，说清楚比悄悄忽略好 */
const sameAsCurrent = computed(
  () => typeof props.current === 'number' && props.current > 0 && picked.value === props.current
)

async function load() {
  loading.value = true
  err.value = ''
  try {
    const r = await listPlaylists()
    list.value = r.items ?? []
    const here = list.value.find((p) => p.id === props.current)
    // 当前就在「全部音乐」里的话，默认选中它，语义和侧栏一致
    picked.value = here?.id ?? (props.current === 'all' ? ALL_ID : (list.value[0]?.id ?? ALL_ID))
  } catch (e: any) {
    err.value = e instanceof ApiError ? e.message : '读取歌单失败'
  } finally {
    loading.value = false
  }
}

async function confirm() {
  // 选中的就是所在歌单：没有可做的事，直接收起，不重复加一遍
  if (sameAsCurrent.value) {
    emit('close')
    return
  }
  // 选「全部音乐」：不写库，只把这条从当前歌单里移出去（如果确实在某个歌单里）
  if (picked.value === ALL_ID) {
    busy.value = true
    err.value = ''
    try {
      if (typeof props.current === 'number' && props.current > 0) {
        await removePlaylistTrack(props.current, props.itemId)
      }
      emit('added', ALL_ID, '全部音乐')
      emit('close')
    } catch (e: any) {
      err.value = e instanceof ApiError ? e.message : '操作失败'
    } finally {
      busy.value = false
    }
    return
  }
  const p = list.value.find((x) => x.id === picked.value)
  if (!p) return
  busy.value = true
  err.value = ''
  try {
    await addPlaylistTrack(p.id, props.itemId)
    emit('added', p.id, p.name)
    emit('close')
  } catch (e: any) {
    err.value = e instanceof ApiError ? e.message : '加入失败'
  } finally {
    busy.value = false
  }
}

async function createAndPick() {
  const name = newName.value.trim()
  if (!name) {
    createErr.value = '给歌单起个名字'
    return
  }
  busy.value = true
  createErr.value = ''
  try {
    const r = await createPlaylist(name)
    const row: PlaylistRow = { id: r.id, name, kind: 'local', tracks: 0, externalRef: '' }
    list.value = [row, ...list.value]
    picked.value = r.id
    creating.value = false
    newName.value = ''
  } catch (e: any) {
    createErr.value = e instanceof ApiError ? e.message : '建歌单失败'
  } finally {
    busy.value = false
  }
}

onMounted(load)
</script>

<template>
  <AppDialog
    :title="props.title || '加入歌单'"
    subtitle="「全部音乐」是默认归属；想单独归类就选下面的歌单，也可以现在新建"
    :width="480"
    @close="emit('close')"
  >
    <template v-if="creating">
      <label class="field">
        <span>歌单名字</span>
        <input
          v-model="newName"
          class="inp"
          maxlength="40"
          autofocus
          placeholder="例如：夜里开车听"
          @keydown.enter.prevent="createAndPick"
        />
      </label>
      <p v-if="createErr" class="bad">{{ createErr }}</p>
      <div class="row">
        <AppButton size="sm" @click="creating = false">返回</AppButton>
        <span class="spacer" />
        <AppButton size="sm" variant="primary" :disabled="busy" @click="createAndPick">
          {{ busy ? '创建中…' : '创建并选中' }}
        </AppButton>
      </div>
    </template>

    <template v-else>
      <div class="tools">
        <input v-model="kw" class="inp search" placeholder="筛选歌单" />
        <button class="mini" type="button" @click="creating = true">新建歌单</button>
      </div>

      <p v-if="loading" class="hint">正在读歌单…</p>
      <p v-else-if="err && !list.length" class="bad">{{ err }}</p>

      <template v-else>
        <ul class="pls">
          <!-- 全部音乐：默认归属，永远第一项 -->
          <li
            class="all"
            :class="{ on: allChecked }"
            role="button"
            tabindex="0"
            @click="picked = ALL_ID"
            @keydown.enter="picked = ALL_ID"
          >
            <span class="dot" />
            <span class="nm">全部音乐</span>
            <span v-if="props.allCount" class="cnt num">{{ props.allCount }}</span>
            <span v-else class="cnt">默认</span>
          </li>

          <li
            v-for="p in filtered"
            :key="p.id"
            :class="{ on: picked === p.id }"
            role="button"
            tabindex="0"
            @click="picked = p.id"
            @keydown.enter="picked = p.id"
          >
            <span class="dot" />
            <span class="nm" :title="p.name">{{ p.name }}</span>
            <span class="cnt num">{{ p.tracks }}</span>
          </li>
        </ul>

        <p v-if="!filtered.length && kw" class="hint">没有匹配「{{ kw }}」的歌单。</p>

        <p v-if="allChecked" class="hint all-hint">{{ allHintText }}</p>
        <p v-if="err" class="bad">{{ err }}</p>

        <div class="row">
          <AppButton size="sm" @click="emit('close')">取消</AppButton>
          <span class="spacer" />
          <AppButton size="sm" variant="primary" :disabled="busy" @click="confirm">
            {{ busy ? '处理中…' : sameAsCurrent ? '已在这个歌单' : allChecked ? allLabel : '加入选中的歌单' }}
          </AppButton>
        </div>
      </template>
    </template>
  </AppDialog>
</template>

<style scoped>
.inp {
  width: 100%;
  box-sizing: border-box;
  height: 34px;
  padding: 0 10px;
  border: 1px solid var(--line);
  border-radius: var(--r-6);
  background: var(--surface-2);
  color: var(--ink);
  font-size: var(--fz-body-s);
}

.inp:focus {
  outline: none;
  border-color: var(--accent);
}

.field {
  display: block;
  margin-bottom: var(--sp-3);
}

.field span {
  display: block;
  margin-bottom: 6px;
  color: var(--ink-3);
  font-size: var(--fz-caption);
}

.tools {
  display: flex;
  gap: var(--sp-2);
  margin-bottom: var(--sp-3);
}

.tools .search {
  flex: 1 1 auto;
}

.mini {
  flex: none;
  height: 34px;
  padding: 0 12px;
  border: 1px solid var(--accent);
  border-radius: var(--r-6);
  background: var(--accent-soft);
  color: var(--accent);
  font-size: var(--fz-caption);
  cursor: pointer;
}

.pls {
  list-style: none;
  margin: 0 0 var(--sp-3);
  padding: 0;
  max-height: 260px;
  overflow-y: auto;
}

.pls li {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 9px 10px;
  border: 1px solid transparent;
  border-radius: var(--r-6);
  cursor: pointer;
}

.pls li:hover {
  background: var(--surface-2);
}

.pls li.on {
  border-color: var(--accent);
  background: var(--accent-soft);
}

/* 全部音乐跟自定义歌单之间画一条虚线，说明它不是同一类东西 */
.pls li.all {
  margin-bottom: 6px;
  padding-bottom: 9px;
  /* 只要一条虚线，别把整圈实线描出来，看着像个输入框 */
  border: 0;
  border-bottom: 1px dashed var(--line-2);
  border-radius: 0;
  background: transparent;
}

.pls li.all:hover {
  background: var(--surface-2);
}

.pls li.all.on {
  border-bottom-color: var(--accent);
  background: var(--accent-soft);
  border-radius: var(--r-6);
}

.pls li.all .nm {
  color: var(--ink-2);
}

.all-hint {
  margin-top: 0;
}

.dot {
  flex: none;
  width: 7px;
  height: 7px;
  border-radius: 50%;
  background: var(--line);
}

.pls li.on .dot {
  background: var(--accent);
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

.cnt {
  flex: none;
  color: var(--ink-3);
  font-size: var(--fz-caption);
}

.row {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  margin-top: var(--sp-3);
}

.spacer {
  flex: 1 1 auto;
}

.hint {
  margin: 0 0 var(--sp-3);
  color: var(--ink-3);
  font-size: var(--fz-caption);
  line-height: 1.7;
}

.bad {
  margin: 0 0 var(--sp-2);
  color: var(--warn);
  font-size: var(--fz-caption);
}
</style>