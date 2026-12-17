<script setup lang="ts">
import { computed, onBeforeUnmount, ref } from 'vue'
import { useRouter } from 'vue-router'
import { createExport, downloadExport, fetchExport, type ExportJob } from '../api/client'

const props = defineProps<{ bookSourceId: number; title: string }>()
const emit = defineEmits<{ (e: 'close'): void }>()
const router = useRouter()

const job = ref<ExportJob | null>(null)
const format = ref<'txt' | 'epub'>('epub')
const busy = ref(false)
const errMsg = ref('')
let timer: number | undefined

const pct = computed(() => (job.value?.progress ?? 0))
const running = computed(() => job.value?.status === 'queued' || job.value?.status === 'running')
const sizeText = computed(() => {
  const bytes = job.value?.fileSize || 0
  if (!bytes) return ''
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(0)} KB`
  return `${(bytes / 1024 / 1024).toFixed(1)} MB`
})
const costText = computed(() => {
  const ms = job.value?.elapsedMs || 0
  if (!ms) return ''
  return ms < 60000 ? `${(ms / 1000).toFixed(0)} 秒` : `${(ms / 60000).toFixed(1)} 分钟`
})

function stopPolling() {
  if (timer) window.clearInterval(timer)
  timer = undefined
}

async function start() {
  if (busy.value || !props.bookSourceId) return
  busy.value = true
  errMsg.value = ''
  try {
    job.value = await createExport(props.bookSourceId, format.value)
    stopPolling()
    timer = window.setInterval(async () => {
      try {
        const j = await fetchExport(job.value!.jobId)
        job.value = j
        if (j.status === 'done' || j.status === 'failed') stopPolling()
      } catch (e: any) {
        stopPolling()
        errMsg.value = e?.message || '查询进度失败'
      }
    }, 1200)
  } catch (e: any) {
    errMsg.value = e?.message || '发起导出失败'
  } finally {
    busy.value = false
  }
}

async function save() {
  if (!job.value?.downloadUrl) return
  try {
    await downloadExport(job.value.jobId, job.value.fileName || `${props.title}.${format.value}`)
  } catch (e: any) {
    errMsg.value = e?.message || '下载失败'
  }
}

onBeforeUnmount(stopPolling)

function gotoTasks() {
  emit('close')
  void router.push('/tasks')
}
</script>

<template>
  <div class="scrim" @click="emit('close')" />
  <section class="panel" role="dialog">
    <header class="head">
      <h3>导出《{{ title }}》</h3>
      <button class="x" type="button" @click="emit('close')">✕</button>
    </header>

    <div v-if="!job" class="body">
      <p class="tip">
        用已缓存章节，缺的回源补抓。任务在后台跑，关闭窗口不影响。
      </p>
      <div class="formats">
        <button
          class="fmt"
          type="button"
          :class="{ on: format === 'epub' }"
          @click="format = 'epub'"
        >
          <strong>EPUB</strong>
          <span>带目录，可调字号</span>
        </button>
        <button class="fmt" type="button" :class="{ on: format === 'txt' }" @click="format = 'txt'">
          <strong>TXT</strong>
          <span>纯文本，体积小</span>
        </button>
      </div>
      <button class="cta" type="button" :disabled="busy" @click="start">
        {{ busy ? '提交中…' : '开始导出' }}
      </button>
    </div>

    <div v-else class="body">
      <div class="meta">
        <span class="fmt-tag">{{ job.format.toUpperCase() }}</span>
        <span class="num">{{ job.chapters || 0 }} 章</span>
        <span v-if="job.status === 'done'" class="num">{{ sizeText }} · {{ costText }}</span>
      </div>

      <div class="bar"><i :style="{ width: pct + '%' }" /></div>
      <p class="status">
        <template v-if="job.status === 'queued'">排队中…</template>
        <template v-else-if="job.status === 'running'">
          正在抓取并拼接：{{ pct }}%（可以先去看书，导出不受影响）
        </template>
        <template v-else-if="job.status === 'done'">已生成，点击下载</template>
        <template v-else>导出失败</template>
      </p>

      <div v-if="job.status === 'done'" class="mix">
        <p class="mix-line">
          写入 <b class="num">{{ job.written || 0 }}</b> 章<template v-if="job.stitched">
          ，其中 <b class="num accent">{{ job.stitched }}</b> 章是用其他来源补齐的</template
          ><template v-if="job.remaining">
          ，仍有 <b class="num warn">{{ job.remaining }}</b> 章没抓到</template
          >。
        </p>
        <p v-if="job.mixSources && job.mixSources.length" class="mix-src">
          缝合来源：{{ job.mixSources.join('、') }}
        </p>
      </div>

      <p v-if="job.status === 'failed'" class="err">{{ job.error || '未知错误' }}</p>
      <p v-if="errMsg" class="err">{{ errMsg }}</p>

      <div class="acts">
        <button
          v-if="job.status === 'done' || job.status === 'failed'"
          class="cta ghost"
          type="button"
          @click="gotoTasks"
        >
          去任务中心
        </button>
        <button v-if="job.status === 'done'" class="cta" type="button" @click="save">
          下载 {{ job.fileName }}
        </button>
        <button
          v-else-if="job.status === 'failed'"
          class="cta"
          type="button"
          @click="((job = null), (errMsg = ''))"
        >
          重新试一次
        </button>
        <button v-else class="cta ghost" type="button" @click="emit('close')">后台继续跑</button>
      </div>
    </div>
  </section>
</template>

<style scoped>
.scrim {
  position: fixed;
  inset: 0;
  background: rgba(20, 18, 15, 0.35);
  z-index: 60;
}

.panel {
  position: fixed;
  left: 50%;
  top: 18vh;
  transform: translateX(-50%);
  width: min(460px, 92vw);
  background: var(--surface);
  border: 1px solid var(--line);
  border-radius: var(--r-12);
  box-shadow: var(--shadow-md);
  z-index: 61;
  overflow: hidden;
}

.head {
  display: flex;
  align-items: center;
  gap: var(--sp-3);
  padding: var(--sp-4) var(--sp-4) var(--sp-3);
  border-bottom: 1px solid var(--line-2);
}

.head h3 {
  font-family: var(--font-serif);
  font-size: var(--fz-h3);
  margin: 0;
  flex: 1;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.x {
  border: 0;
  background: transparent;
  color: var(--ink-3);
  cursor: pointer;
  font-size: var(--fz-body);
}

.body {
  padding: var(--sp-4);
}

.tip {
  font-size: var(--fz-body-s);
  color: var(--ink-2);
  line-height: 1.7;
  margin: 0 0 var(--sp-4);
}

.formats {
  display: grid;
  gap: var(--sp-2);
  margin-bottom: var(--sp-4);
}

.fmt {
  display: flex;
  flex-direction: column;
  gap: 3px;
  padding: 10px 12px;
  border: 1px solid var(--line);
  border-radius: var(--r-8);
  background: var(--surface-2);
  text-align: left;
  cursor: pointer;
}

.fmt.on {
  border-color: var(--accent);
  background: var(--accent-soft);
}

.fmt strong {
  font-size: var(--fz-body);
  color: var(--ink);
  letter-spacing: 0.04em;
}

.fmt span {
  font-size: var(--fz-caption);
  color: var(--ink-3);
}

.meta {
  display: flex;
  gap: var(--sp-3);
  align-items: center;
  font-size: var(--fz-caption);
  color: var(--ink-2);
  margin-bottom: var(--sp-3);
}

.fmt-tag {
  border: 1px solid var(--accent);
  color: var(--accent);
  border-radius: 3px;
  padding: 1px 5px;
  font-size: 11px;
  letter-spacing: 0.06em;
}

.bar {
  height: 5px;
  background: var(--line-2);
  border-radius: 3px;
  overflow: hidden;
}

.bar i {
  display: block;
  height: 100%;
  background: var(--accent);
  transition: width 400ms ease;
}

.status {
  font-size: var(--fz-body-s);
  color: var(--ink-2);
  margin: var(--sp-3) 0;
  line-height: 1.6;
}

.err {
  color: var(--warn);
  font-size: var(--fz-body-s);
  margin: 0 0 var(--sp-3);
}

.mix {
  margin: 0 0 var(--sp-3);
  padding: var(--sp-3);
  background: var(--surface-2);
  border-radius: var(--r-6);
}

.mix-line {
  margin: 0;
  font-size: var(--fz-body-s);
  color: var(--ink-2);
  line-height: 1.8;
}

.mix-line .accent {
  color: var(--accent);
}

.mix-line .warn {
  color: var(--warn);
}

.mix-src {
  margin: 4px 0 0;
  font-size: var(--fz-caption);
  color: var(--ink-3);
}

.acts {
  display: flex;
  justify-content: flex-end;
  gap: var(--sp-2);
}

.cta {
  border: 1px solid var(--accent);
  background: var(--accent);
  color: var(--accent-ink);
  padding: 7px 16px;
  border-radius: var(--r-6);
  font-size: var(--fz-body-s);
  cursor: pointer;
}

.cta.ghost {
  background: transparent;
  color: var(--ink-2);
  border-color: var(--line);
}

.cta[disabled] {
  opacity: 0.55;
  cursor: not-allowed;
}
</style>
