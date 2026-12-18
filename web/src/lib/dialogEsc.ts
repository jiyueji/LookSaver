// 全局弹窗 Esc 栈：同一时刻只有「最晚打开的那一层」响应 Esc。
//
// 以前 AppDialog / TransferDialog / DirPicker / DownloadDialog 各自监听
// window 的 keydown，互相不感知——转存弹窗里打开目录浏览器再按一次 Esc，
// 两层会一起关掉，用户勾好的文件清单直接丢了。这里用栈把打开顺序记下来：
// 弹窗打开时 push、关掉时 pop，Esc 只派发给栈顶；栈空时移除监听，不占常驻开销。
type EscHandler = () => void

const stack: EscHandler[] = []
let listening = false

function onKeydown(e: KeyboardEvent) {
  if (e.key !== 'Escape' || stack.length === 0) return
  stack[stack.length - 1]()
}

/** 注册一层弹窗的 Esc 处理，返回撤销函数（组件卸载 / 子弹窗关闭时调用）。 */
export function pushDialogEsc(onEsc: EscHandler): () => void {
  if (!listening) {
    window.addEventListener('keydown', onKeydown)
    listening = true
  }
  stack.push(onEsc)
  return () => {
    const i = stack.lastIndexOf(onEsc)
    if (i >= 0) stack.splice(i, 1)
    if (stack.length === 0 && listening) {
      window.removeEventListener('keydown', onKeydown)
      listening = false
    }
  }
}

/** 页面级浮层（阅读器目录抽屉这类）判断：有弹窗开着时别抢 Esc。 */
export function hasDialogEsc(): boolean {
  return stack.length > 0
}
