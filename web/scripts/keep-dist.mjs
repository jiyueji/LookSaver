// go:embed all:dist 要求目录里至少有一个文件，而 vite 构建会先清空 dist。
// 每次 build 之后补一个占位，保证别人 clone 下来不编前端也能直接 go build。
//
// 顺手把 Service Worker 的缓存版本号换成这次构建的时间戳：
// sw.js 里写的是 'bs-__BUILD_ID__'，不替换的话每次发版缓存名都一样，
// 老用户那边的图标和壳资源永远不会更新。
import { readFileSync, writeFileSync } from 'node:fs'

writeFileSync(new URL('../../internal/web/dist/.gitkeep', import.meta.url), '')

const swURL = new URL('../../internal/web/dist/sw.js', import.meta.url)
try {
  const raw = readFileSync(swURL, 'utf8')
  const build = Date.now().toString(36)
  writeFileSync(swURL, raw.replaceAll('__BUILD_ID__', build))
} catch {
  // 没编前端（或没拷 sw.js）时不该让构建失败，继续走
}
