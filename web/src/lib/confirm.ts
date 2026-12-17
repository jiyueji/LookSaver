// 统一的确认框：全站不再用 window.confirm。
//
// 用法：
//   if (!(await confirm({ title: '删掉这个源？', message: '地址会从配置里移除。', danger: true }))) return
// 组件 ConfirmHost 挂在 App.vue 根上，一次只显示一个。
import { ref } from 'vue'

export interface ConfirmOptions {
  title: string
  /** 一句补充说明，说清后果 */
  message?: string
  /** 确认按钮文案，默认「确定」 */
  okText?: string
  /** 取消按钮文案，默认「取消」 */
  cancelText?: string
  /** 不可逆的动作用红色按钮 */
  danger?: boolean
}

interface Pending extends ConfirmOptions {
  resolve: (ok: boolean) => void
}

export const confirmState = ref<Pending | null>(null)

export function confirm(opts: ConfirmOptions): Promise<boolean> {
  // 上一个还没答就再来一个：先把上一个按取消收掉，避免回调永远悬着
  confirmState.value?.resolve(false)
  return new Promise<boolean>((resolve) => {
    confirmState.value = { okText: '确定', cancelText: '取消', ...opts, resolve }
  })
}

export function settleConfirm(ok: boolean) {
  const cur = confirmState.value
  confirmState.value = null
  cur?.resolve(ok)
}