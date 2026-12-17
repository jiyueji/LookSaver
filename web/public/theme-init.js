// 首屏配色要在 CSS 之前定下来，否则深色用户会看到一帧白闪。
// 单独成文件而不是内联：CSP 的 script-src 'self' 不放行行内脚本。
;(function () {
  try {
    var t = localStorage.getItem('looksaver.theme')
    if (t !== 'dark' && t !== 'light') {
      t = window.matchMedia && window.matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light'
    }
    document.documentElement.dataset.theme = t
    var meta = document.querySelector('meta[name="theme-color"]')
    if (meta) meta.setAttribute('content', t === 'dark' ? '#14161a' : '#f7f4ef')
  } catch (e) {
    /* 存储被禁时按浅色渲染 */
  }
})()
