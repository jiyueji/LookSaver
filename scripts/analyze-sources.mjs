/**
 * 统计 Legado 书源 JSON 的规则构成，用数据判断 L1（纯选择器）能覆盖多少。
 * 用法：node scripts/analyze-sources.mjs <file.json> [...]
 */
import { readFileSync } from 'node:fs'

const files = process.argv.slice(2)
if (!files.length) {
  console.error('用法: node scripts/analyze-sources.mjs <file.json> ...')
  process.exit(1)
}

const KEYS = [
  'bookSourceName',
  'bookSourceUrl',
  'bookSourceGroup',
  'bookSourceType',
  'enabled',
  'enabledExplore',
  'searchUrl',
  'exploreUrl',
  'header',
  'loginUrl',
  'coverDecodeJs',
  'bookUrlPattern',
  'ruleSearch',
  'ruleExplore',
  'ruleBookInfo',
  'ruleToc',
  'ruleContent',
  'ruleReview'
]

let all = []
for (const f of files) {
  const raw = readFileSync(f, 'utf8').replace(/^\uFEFF/, '')
  const data = JSON.parse(raw)
  const arr = Array.isArray(data) ? data : [data]
  console.log(`${f}: ${arr.length} 条, ${(raw.length / 1024 / 1024).toFixed(1)} MB`)
  all = all.concat(arr)
}

const VAR_PLACEHOLDER = /\{\{\s*(key|page|baseUrl|book\.[a-zA-Z]+|source\.[a-zA-Z]+|cookie\.[^\s}]+)\s*\}\}/g

const total = all.length
const pct = (n) => ((n / total) * 100).toFixed(1) + '%'

function flatRules(src) {
  const out = []
  for (const group of ['ruleSearch', 'ruleExplore', 'ruleBookInfo', 'ruleToc', 'ruleContent']) {
    const g = src[group]
    if (!g || typeof g !== 'object') continue
    for (const [k, v] of Object.entries(g)) {
      if (typeof v === 'string' && v.trim()) out.push([`${group}.${k}`, v])
    }
  }
  return out
}

const stat = {
  enabled: 0,
  disabled: 0,
  explore: 0,
  login: 0,
  header: 0,
  jsAny: 0,
  jsTag: 0,
  jsExpr: 0,
  xpath: 0,
  jsonpath: 0,
  css: 0,
  regex: 0,
  fallback: 0,
  nextToc: 0,
  nextContent: 0,
  missingGroup: {},
  keyCount: {},
  typeCount: {},
  perSourceJsRules: []
}

for (const s of all) {
  if (s.enabled === false) stat.disabled++
  else stat.enabled++
  if (s.enabledExplore) stat.explore++
  if ((s.loginUrl || '').trim()) stat.login++
  if ((s.header || '').trim()) stat.header++
  stat.typeCount[s.bookSourceType ?? 0] = (stat.typeCount[s.bookSourceType ?? 0] ?? 0) + 1

  for (const k of KEYS) if (s[k] !== undefined && s[k] !== null) stat.keyCount[k] = (stat.keyCount[k] ?? 0) + 1
  for (const g of ['ruleSearch', 'ruleBookInfo', 'ruleToc', 'ruleContent']) {
    if (!s[g]) stat.missingGroup[g] = (stat.missingGroup[g] ?? 0) + 1
  }

  const rules = flatRules(s)
  const joined = rules.map(([, v]) => v).join('\n') + '\n' + (s.searchUrl ?? '') + '\n' + (s.exploreUrl ?? '')

  // {{key}} / {{page}} / {{book.name}} 这类是 Legado 变量占位符，不是 JS 表达式
  const stripped = joined.replace(VAR_PLACEHOLDER, '')
  const hasJsTag = /@js:|<js>/.test(joined)
  const hasJsExpr = /\{\{/.test(stripped)
  const hasJs = hasJsTag || hasJsExpr
  if (hasJsTag) stat.jsTag++
  if (hasJsExpr) stat.jsExpr++
  if (hasJs) stat.jsAny++
  if (/@xpath:/.test(joined)) stat.xpath++
  if (/@json:|\$\./.test(joined)) stat.jsonpath++
  if (/@css:/.test(joined)) stat.css++
  if (/##/.test(joined)) stat.regex++
  if (/\|\|/.test(joined)) stat.fallback++
  if ((s.ruleToc?.nextTocUrl ?? '').trim()) stat.nextToc++
  if ((s.ruleContent?.nextContentUrl ?? '').trim()) stat.nextContent++
  if (hasJs) stat.perSourceJsRules.push(rules.filter(([, v]) => /@js:|<js>|\{\{/.test(v)).length)
}

console.log('\n=== 总量 ===')
console.log(`书源合计 ${total}，启用 ${stat.enabled}，禁用 ${stat.disabled}`)
console.log(`类型分布 ${JSON.stringify(stat.typeCount)}`)
console.log(`开启发现(explore) ${stat.explore} ${pct(stat.explore)}｜需要登录 ${stat.login} ${pct(stat.login)}｜带自定义 header ${stat.header} ${pct(stat.header)}`)

console.log('\n=== 规则语法依赖（按源计，可重叠）===')
console.log(`@js: / <js> 标签           ${stat.jsTag} ${pct(stat.jsTag)}`)
console.log(`{{ }} JS 表达式（已排除变量）${stat.jsExpr} ${pct(stat.jsExpr)}`)
console.log(`含任意 JS                  ${stat.jsAny} ${pct(stat.jsAny)}`)
console.log(`XPath                     ${stat.xpath} ${pct(stat.xpath)}`)
console.log(`JSONPath                  ${stat.jsonpath} ${pct(stat.jsonpath)}`)
console.log(`CSS                       ${stat.css} ${pct(stat.css)}`)
console.log(`正则清洗 ##               ${stat.regex} ${pct(stat.regex)}`)
console.log(`回退 ||                   ${stat.fallback} ${pct(stat.fallback)}`)

console.log('\n=== 分页/分段 ===')
console.log(`目录分页 nextTocUrl ${stat.nextToc} ${pct(stat.nextToc)}｜正文分段 nextContentUrl ${stat.nextContent} ${pct(stat.nextContent)}`)

console.log('\n=== 缺规则组 ===')
console.log(JSON.stringify(stat.missingGroup))

console.log('\n=== 只靠选择器就能跑（L1 估算）===')
const l1 = total - stat.jsAny
console.log(`${l1} / ${total} = ${pct(l1)}`)

const urls = new Set(all.map((s) => (s.bookSourceUrl ?? '').trim()).filter(Boolean))
const dupes = total - urls.size
console.log(`\n去重后站点 ${urls.size}，重复条目 ${dupes}`)

const complete = all.filter((s) => {
  const rules = flatRules(s).map(([, v]) => v).join('\n')
  const noJs = !/@js:|<js>/.test(rules) && !/\{\{/.test(rules.replace(VAR_PLACEHOLDER, ''))
  const has = (g) => s[g] && Object.keys(s[g]).length > 0
  return noJs && has('ruleSearch') && has('ruleBookInfo') && has('ruleToc') && has('ruleContent')
})
console.log(`四段规则齐全且不含 JS：${complete.length} 条（占 ${pct(complete.length)}）`)

if (stat.perSourceJsRules.length) {
  const avg = stat.perSourceJsRules.reduce((a, b) => a + b, 0) / stat.perSourceJsRules.length
  console.log(`含 JS 的源平均有 ${avg.toFixed(1)} 条 JS 规则`)
}
