// 网盘识别：能转存的只有夸克 / 百度 / 115，但「认识」的盘要多得多。
// 其它盘（123、UC、天翼、微云……）搜到之后照样展示，给链接和提取码，
// 用户自己复制去保存——不能因为咱们没接驱动就把资源筛掉。
const HOSTS: [string, string][] = [
  ['pan.quark.cn', 'quark'],
  ['pan.baidu.com', 'baidu'],
  ['eyun.baidu.com', 'baidu'],
  ['115.com', '115'],
  ['115cdn.com', '115'],
  ['aliyundrive.com', 'aliyun'],
  ['alipan.com', 'aliyun'],
  ['123pan.com', '123pan'],
  ['123684.com', '123pan'],
  ['123865.com', '123pan'],
  ['drive.uc.cn', 'uc'],
  ['weiyun.com', 'weiyun'],
  ['189.cn', '189'],
  ['139.com', 'caiyun'],
  ['lanzou', 'lanzou'],
  ['xunlei.com', 'xunlei'],
  ['pikpak.com', 'pikpak'],
  ['jianguoyun.com', 'jianguoyun'],
  ['ctfile.com', 'ctfile']
]

const LABELS: Record<string, string> = {
  quark: '夸克',
  baidu: '百度',
  '115': '115',
  aliyun: '阿里云盘',
  '123pan': '123 云盘',
  uc: 'UC 网盘',
  weiyun: '微云',
  '189': '天翼云盘',
  caiyun: '移动云盘',
  lanzou: '蓝奏云',
  xunlei: '迅雷云盘',
  pikpak: 'PikPak',
  jianguoyun: '坚果云',
  ctfile: '城通网盘',
  tgfile: '频道附件',
  mock: '模拟盘'
}

/** 链接属于哪个网盘，返回类型标识；认不出来就是空 */
export function platformOf(url: string): string {
  if (!url) return ''
  let host = ''
  try {
    host = new URL(url).hostname.toLowerCase()
  } catch {
    return ''
  }
  for (const [key, type] of HOSTS) {
    if (host === key || host.endsWith('.' + key) || host.includes(key)) return type
  }
  return ''
}

/** 网盘类型的中文名，报错和提示里统一用它 */
export function driveLabel(type: string): string {
  return LABELS[type] || (type && type !== 'others' ? type : '网盘')
}

/** 能一键转存的网盘（别的盘只有链接，没有驱动） */
export const TRANSFERABLE = ['quark', 'baidu', '115']

/** 全站认识的所有网盘 */
export const KNOWN = [
  'quark', 'baidu', '115', 'aliyun',
  '123pan', 'uc', 'weiyun', '189', 'caiyun',
  'lanzou', 'xunlei', 'pikpak', 'jianguoyun', 'ctfile'
]

/** 有链接、但没接驱动、只能复制去保存的平台 */
export function unsupportedPlatforms(
  offers?: { driveType: string }[],
  shareUrl?: string
): string[] {
  const set = new Set<string>()
  for (const o of offers || []) {
    if (KNOWN.includes(o.driveType) && !TRANSFERABLE.includes(o.driveType)) set.add(o.driveType)
  }
  const p = platformOf(shareUrl || '')
  if (KNOWN.includes(p) && !TRANSFERABLE.includes(p)) set.add(p)
  return KNOWN.filter((x) => set.has(x))
}

/** 这本书到底能存到哪几个网盘：卡片标签和转存弹窗的账号下拉都按这个口径 */
export function transferablePlatforms(
  offers?: { driveType: string }[],
  shareUrl?: string
): string[] {
  const set = new Set<string>()
  for (const o of offers || []) {
    if (TRANSFERABLE.includes(o.driveType)) set.add(o.driveType)
  }
  const p = platformOf(shareUrl || '')
  if (TRANSFERABLE.includes(p)) set.add(p)
  return TRANSFERABLE.filter((x) => set.has(x))
}

export function driveOf(url: string): string {
  const p = platformOf(url)
  return p ? driveLabel(p) : ''
}

export function canTransfer(url: string): boolean {
  return TRANSFERABLE.includes(platformOf(url))
}

/** 复制用的一行文本：带提取码一起给，用户粘到网盘里就能开 */
export function shareCopyText(url: string, code?: string): string {
  if (!url) return ''
  return code ? `${url}  提取码：${code}` : url
}