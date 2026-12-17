// LRC 解析：把 [mm:ss.xx] 行拆成带时间轴的行，供歌词滚动用。
//
// 兼容这些写法：[00:12.34]、[00:12.340]、[00:12]、一行多个时间标签、
// 以及 [ti:] [ar:] 这类元信息（直接丢掉）。

export interface LyricLine {
  /** 秒 */
  t: number
  text: string
}

const TAG = /\[(\d{1,3}):(\d{1,2})(?:[.:](\d{1,3}))?\]/g

export function parseLrc(raw: string): LyricLine[] {
  if (!raw) return []
  const out: LyricLine[] = []
  for (const line of raw.split(/\r?\n/)) {
    if (!line.trim()) continue
    TAG.lastIndex = 0
    const stamps: number[] = []
    let m: RegExpExecArray | null
    let lastEnd = 0
    while ((m = TAG.exec(line)) !== null) {
      const min = Number(m[1])
      const sec = Number(m[2])
      const frac = m[3] ? Number(`0.${m[3]}`) : 0
      stamps.push(min * 60 + sec + frac)
      lastEnd = TAG.lastIndex
    }
    if (!stamps.length) continue
    const text = line.slice(lastEnd).trim()
    // 纯时间戳的空行是间奏，保留成空行让节奏对得上
    for (const t of stamps) out.push({ t, text })
  }
  out.sort((a, b) => a.t - b.t)
  return out
}

/** 找出当前时间对应的行号；没有则返回 -1 */
export function activeLine(lines: LyricLine[], cur: number): number {
  if (!lines.length) return -1
  let lo = 0
  let hi = lines.length - 1
  let ans = -1
  while (lo <= hi) {
    const mid = (lo + hi) >> 1
    if (lines[mid].t <= cur + 0.15) {
      ans = mid
      lo = mid + 1
    } else {
      hi = mid - 1
    }
  }
  return ans
}