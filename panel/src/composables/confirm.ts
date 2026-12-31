import { reactive } from 'vue'

// 全站确认框(上游 confirm-BVF6oc9j 的同一套):一个全局状态 + 一个挂在根组件上的弹窗,
// 调用处 await confirm({ message }) 就能拿到 true / false。浏览器原生 window.confirm 会
// 阻塞渲染、样式也不跟面板走,上游从 v0.1.481 起统一换成了这个。
export const confirmState = reactive({
  open: false,
  title: '',
  message: '',
  danger: true,
  confirmText: '',
  confirmClass: '',
  boxClass: '',
  busy: false,
  action: null as null | (() => unknown),
})

let resolver: ((ok: boolean) => void) | undefined

export const confirm = (opts: {
  title?: string
  message: string
  danger?: boolean
  required?: boolean
  confirmText?: string
  confirmClass?: string
  boxClass?: string
  action?: () => unknown
}) => {
  // required: false 表示「不需要确认」,直接放行(上游同款:卸载/输入框场景可以传)
  if (opts.required === false) return Promise.resolve(true)
  // 上一句还没答又来了下一句:旧的那句按「取消」收口,不能让它永远挂着
  resolver?.(false)
  confirmState.title = opts.title || ''
  confirmState.message = opts.message
  confirmState.danger = opts.danger !== false
  confirmState.confirmText = opts.confirmText || ''
  confirmState.confirmClass = opts.confirmClass || ''
  confirmState.boxClass = opts.boxClass || ''
  confirmState.action = opts.action || null
  confirmState.busy = false
  confirmState.open = true
  return new Promise<boolean>((resolve) => {
    resolver = resolve
  })
}

// 关闭并回答当前这句;没有在等的时候什么都不做
export const resolveConfirm = (ok: boolean) => {
  const done = resolver
  resolver = undefined
  confirmState.open = false
  done?.(ok)
}
