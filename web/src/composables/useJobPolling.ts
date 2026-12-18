import { onBeforeUnmount } from 'vue'

export type PollOutcome = 'done' | 'continue' | 'stop'

/**
 * 页面级任务轮询：固定间隔、单次在途、卸载自动停。
 *
 * 搜索页/详情页以前各自写 setInterval 或 while+sleep，最容易漏掉
 * 「组件卸载后还在打接口」；收口到这里，至少生命周期是统一的。
 * 需要退避的调用方在 poll 里自己 sleep，不要把退避塞进调度器。
 */
export function useJobPolling(
  poll: () => Promise<PollOutcome>,
  intervalMs = 2000,
  maxMs = 20 * 60 * 1000
) {
  let timer: number | undefined
  let active = false
  let startedAt = 0
  let generation = 0

  function stop() {
    active = false
    generation++
    if (timer) window.clearTimeout(timer)
    timer = undefined
  }

  async function tick(gen: number) {
    if (!active || gen !== generation) return
    let outcome: PollOutcome
    try {
      outcome = await poll()
    } catch {
      // 网络抖动：下一轮继续问；真正的任务失败由 poll 返回 stop。
      outcome = 'continue'
    }
    if (!active || gen !== generation) return
    if (outcome !== 'continue' || Date.now() - startedAt >= maxMs) {
      stop()
      return
    }
    timer = window.setTimeout(() => void tick(gen), intervalMs)
  }

  function start() {
    stop()
    active = true
    startedAt = Date.now()
    const gen = generation
    void tick(gen)
  }

  onBeforeUnmount(stop)

  return { start, stop }
}
