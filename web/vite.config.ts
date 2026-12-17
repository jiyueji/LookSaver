import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'

// 开发时把 API 代理到 Go 服务；构建产物直接写进 internal/web/dist，由 go:embed 打包。
export default defineConfig({
  plugins: [vue()],
  server: {
    port: 5173,
    proxy: {
      '/api': 'http://127.0.0.1:8080',
      '/healthz': 'http://127.0.0.1:8080'
    }
  },
  build: {
    outDir: '../internal/web/dist',
    emptyOutDir: true,
    // hls.js 本身就有 600KB 左右，它已经在播放页按需懒加载（单独一个 chunk），
    // 不会拖慢首屏。把阈值抬到 700KB，免得每次构建都报一条没意义的警告，
    // 真有别的东西也涨到这个量级时还能看见。
    chunkSizeWarningLimit: 700
  }
})
