// 挂在触发元素旁边、但渲染在弹层外面的下拉面板。
//
// 起因:daisyUI 的 dropdown 是绝对定位的兄弟节点,放在弹窗里会被 modal-box 的
// overflow-hidden 和内容区的 overflow-y-auto 裁掉——面板一长就只剩露在弹窗里的那截
// (真机上就是这个样子:搜索框看得见,列表被切掉)。
//
// 所以面板 Teleport 到 #app-content,用 fixed 定位对齐触发元素;开合自己管
// (focus-within 那套跨不过 Teleport,teleport 出去的节点不是触发元素的后代)。
//
// 对齐上游 v0.1.530:窄屏(<=768px)不再贴着触发按钮弹小浮层,而是变成底部 sheet:
// 全宽(左右 12px)、底部留 12px + safe-area/IME 间距、带抓杆和遮罩,支持下拉关闭。
import { nextTick, onBeforeUnmount, ref, type Ref } from 'vue'

export interface AnchoredDropdown {
  open: Ref<boolean>
  triggerRef: Ref<HTMLElement | null>
  panelRef: Ref<HTMLElement | null>
  style: Ref<Record<string, string>>
  toggle: () => void
  close: () => void
  // 打开之后把光标放进搜索框、把选中项滚到中间;有的下拉框要先把选中项渲染出来再调
  focusAndReveal: () => void
}

const MOBILE_BREAKPOINT = 768
const isCompactMobile = () =>
  typeof window !== 'undefined' && window.innerWidth <= MOBILE_BREAKPOINT

let sheetViewportUsers = 0
let cleanupSheetViewport: (() => void) | null = null

const updateSheetViewport = () => {
  if (typeof document === 'undefined') return
  const root = document.getElementById('app-content') ?? document.documentElement
  const viewport = window.visualViewport
  if (!viewport) {
    root.style.removeProperty('--mobile-sheet-ime')
    root.style.removeProperty('--mobile-sheet-vh')
    return
  }
  const offset = Math.max(0, Math.round(window.innerHeight - viewport.height - viewport.offsetTop))
  const ime = offset >= 60 ? offset : 0
  root.style.setProperty('--mobile-sheet-ime', `${ime}px`)
  root.style.setProperty('--mobile-sheet-vh', `${Math.max(240, Math.round(viewport.height))}px`)
}

export const acquireSheetViewport = () => {
  sheetViewportUsers += 1
  if (!cleanupSheetViewport) {
    updateSheetViewport()
    const viewport = window.visualViewport
    viewport?.addEventListener('resize', updateSheetViewport)
    viewport?.addEventListener('scroll', updateSheetViewport)
    window.addEventListener('resize', updateSheetViewport)
    cleanupSheetViewport = () => {
      viewport?.removeEventListener('resize', updateSheetViewport)
      viewport?.removeEventListener('scroll', updateSheetViewport)
      window.removeEventListener('resize', updateSheetViewport)
      const root = document.getElementById('app-content') ?? document.documentElement
      root.style.removeProperty('--mobile-sheet-ime')
      root.style.removeProperty('--mobile-sheet-vh')
      cleanupSheetViewport = null
    }
  }
  let released = false
  return () => {
    if (released) return
    released = true
    sheetViewportUsers = Math.max(0, sheetViewportUsers - 1)
    if (sheetViewportUsers === 0) cleanupSheetViewport?.()
  }
}

interface SheetScrim {
  el: HTMLElement
  destroy: (immediate?: boolean) => void
}

const createSheetScrim = (zIndex: number, onDismiss: () => void): SheetScrim => {
  const host = document.getElementById('app-content') ?? document.documentElement
  const el = document.createElement('div')
  el.className = 'mobile-sheet-scrim'
  el.setAttribute('aria-hidden', 'true')
  el.style.zIndex = String(zIndex)
  const click = (event: Event) => {
    event.preventDefault()
    event.stopPropagation()
    onDismiss()
  }
  el.addEventListener('click', click)
  host.appendChild(el)
  let destroyed = false
  let timer: number | null = null
  return {
    el,
    destroy(immediate = false) {
      if (destroyed) return
      destroyed = true
      el.removeEventListener('click', click)
      if (timer !== null) {
        window.clearTimeout(timer)
        timer = null
      }
      if (immediate) {
        el.remove()
        return
      }
      el.classList.add('mobile-sheet-scrim-leaving')
      timer = window.setTimeout(() => {
        timer = null
        el.remove()
      }, 200)
    },
  }
}

interface SheetDrag {
  detach: () => void
  reset: () => void
}

export const attachSheetDrag = (panel: HTMLElement, onDismiss: () => void): SheetDrag => {
  let listening = false
  let dragging = false
  let active = false
  let startX = 0
  let startY = 0
  let lastY = 0
  let dragY = 0
  let snapTimer: number | null = null
  let samples: Array<{ t: number; y: number }> = []

  const clearSnap = () => {
    if (snapTimer !== null) {
      window.clearTimeout(snapTimer)
      snapTimer = null
    }
  }
  const reset = () => {
    clearSnap()
    dragging = false
    active = false
    dragY = 0
    samples = []
    panel.classList.remove('is-sheet-dragging', 'is-sheet-snapping')
    panel.style.removeProperty('--sheet-drag-y')
  }
  const excluded = (target: EventTarget | null) =>
    target instanceof Element &&
    !!target.closest(
      '[data-sheet-no-drag], input[type="range"], .range, textarea, [contenteditable="true"]',
    )

  const onStart = (event: TouchEvent) => {
    if (event.touches.length !== 1 || !isCompactMobile() || excluded(event.target)) return
    if (!(event.target instanceof Element) || !event.target.closest('[data-sheet-drag-handle]')) {
      return
    }
    const touch = event.touches[0]
    if (!touch) return
    clearSnap()
    panel.classList.remove('is-sheet-snapping')
    dragging = true
    active = false
    startX = touch.clientX
    startY = touch.clientY
    lastY = touch.clientY
    dragY = 0
    samples = [{ t: Date.now(), y: touch.clientY }]
  }

  const onMove = (event: TouchEvent) => {
    if (!dragging || event.touches.length !== 1) return
    const touch = event.touches[0]
    if (!touch) return
    const dx = touch.clientX - startX
    const delta = touch.clientY - startY
    if (!active) {
      if (Math.abs(dx) > Math.abs(delta) && Math.abs(dx) > 6) {
        dragging = false
        return
      }
      if (Math.abs(delta) < 6) return
      active = true
      lastY = touch.clientY
      panel.classList.add('is-sheet-dragging')
    }
    if (event.cancelable) event.preventDefault()
    const raw = touch.clientY - lastY
    dragY = raw >= 0 ? raw : Math.max(-36, raw * 0.25)
    panel.style.setProperty('--sheet-drag-y', `${Math.round(dragY)}px`)
    const now = Date.now()
    samples.push({ t: now, y: touch.clientY })
    while (samples.length > 2 && samples[0].t < now - 90) samples.shift()
  }

  const onEnd = () => {
    if (!dragging && !active) return
    const wasActive = active
    dragging = false
    active = false
    if (!wasActive) return
    panel.classList.remove('is-sheet-dragging')
    let velocity = 0
    if (samples.length >= 2) {
      const first = samples[0]
      const last = samples[samples.length - 1]
      const seconds = (last.t - first.t) / 1000
      if (seconds > 0.004) velocity = (last.y - first.y) / seconds
    }
    const height = Math.max(panel.getBoundingClientRect().height, 1)
    if (dragY > height * 0.25 || (dragY > 24 && velocity > 1200)) {
      reset()
      onDismiss()
      return
    }
    panel.classList.add('is-sheet-snapping')
    panel.style.setProperty('--sheet-drag-y', '0px')
    dragY = 0
    snapTimer = window.setTimeout(() => {
      snapTimer = null
      panel.classList.remove('is-sheet-snapping')
      panel.style.removeProperty('--sheet-drag-y')
    }, 260)
  }

  const bind = () => {
    if (listening) return
    listening = true
    panel.addEventListener('touchstart', onStart, { passive: true })
    panel.addEventListener('touchmove', onMove, { passive: false })
    panel.addEventListener('touchend', onEnd, { passive: true })
    panel.addEventListener('touchcancel', onEnd, { passive: true })
  }
  const unbind = () => {
    if (!listening) return
    listening = false
    panel.removeEventListener('touchstart', onStart)
    panel.removeEventListener('touchmove', onMove)
    panel.removeEventListener('touchend', onEnd)
    panel.removeEventListener('touchcancel', onEnd)
  }
  bind()
  return {
    detach() {
      unbind()
      reset()
    },
    reset,
  }
}

export const useAnchoredDropdown = (
  options: {
    minWidth?: number
    maxHeight?: number
    ignoreRefs?: Ref<HTMLElement | null>[]
    // 上游 v0.1.530 的 KernelSelect 在窄屏仍用贴底全宽定位,但不加抓杆、遮罩和拖动关闭。
    mobileSheet?: boolean
  } = {},
): AnchoredDropdown => {
  const minWidth = options.minWidth ?? 288
  const maxHeight = options.maxHeight ?? 320
  const ignoreRefs = options.ignoreRefs ?? []

  const open = ref(false)
  const triggerRef = ref<HTMLElement | null>(null)
  const panelRef = ref<HTMLElement | null>(null)
  const style = ref<Record<string, string>>({})

  let mobileSheet = false
  let releaseViewport: (() => void) | null = null
  let scrim: SheetScrim | null = null
  let sheetDrag: SheetDrag | null = null
  let grabber: HTMLElement | null = null

  const closeMobileSheet = (immediate = false) => {
    const panel = panelRef.value
    panel?.classList.remove('mobile-sheet-popover', 'is-sheet-dragging', 'is-sheet-snapping')
    panel?.style.removeProperty('--sheet-drag-y')
    grabber?.remove()
    grabber = null
    sheetDrag?.detach()
    sheetDrag = null
    scrim?.destroy(immediate)
    scrim = null
    releaseViewport?.()
    releaseViewport = null
    mobileSheet = false
  }

  const setupMobileSheet = () => {
    if (!open.value || !mobileSheet) return
    const panel = panelRef.value
    if (!panel) return
    const computedZ = Number.parseInt(window.getComputedStyle(panel).zIndex, 10)
    const baseZ = Number.isFinite(computedZ) && computedZ >= 1000 ? computedZ : 1000
    panel.classList.add('mobile-sheet-popover')
    style.value = { ...style.value, zIndex: String(baseZ + 1) }
    if (!grabber && typeof document !== 'undefined') {
      grabber = document.createElement('div')
      grabber.className = 'mobile-sheet-grabber mobile-sheet-popover-grabber'
      grabber.setAttribute('data-sheet-drag-handle', '')
      grabber.setAttribute('aria-hidden', 'true')
      const bar = document.createElement('span')
      bar.className = 'mobile-sheet-grabber-bar'
      grabber.appendChild(bar)
      panel.insertBefore(grabber, panel.firstChild)
    }
    if (!releaseViewport) releaseViewport = acquireSheetViewport()
    if (!scrim) scrim = createSheetScrim(baseZ, () => close())
    if (!sheetDrag) sheetDrag = attachSheetDrag(panel, () => close())
  }

  // 位置在每次开合、滚动、改窗口大小时重算:触发元素本身可能跟着页面滚走了。
  const place = () => {
    if (isCompactMobile()) {
      const useSheet = options.mobileSheet !== false
      style.value = {
        position: 'fixed',
        left: '12px',
        right: '12px',
        width: 'calc(100vw - 24px)',
        maxWidth: 'calc(100vw - 24px)',
        bottom:
          'calc(12px + max(env(safe-area-inset-bottom, 0px), var(--mobile-sheet-ime, 0px)))',
        maxHeight:
          'calc(var(--mobile-sheet-vh, 100dvh) * 0.85 - 12px - max(env(safe-area-inset-bottom, 0px), var(--mobile-sheet-ime, 0px)))',
        zIndex: '1001',
        animation: 'ob-sheet-in 300ms var(--ease-drawer)',
      }
      if (useSheet) {
        mobileSheet = true
        if (!releaseViewport) releaseViewport = acquireSheetViewport()
      }
      return
    }
    if (mobileSheet) closeMobileSheet(true)
    const el = triggerRef.value
    if (!el) return
    const rect = el.getBoundingClientRect()
    const maxWidth = Math.max(240, window.innerWidth - 16)
    const width = Math.min(Math.max(rect.width, minWidth), maxWidth)
    const gapBelow = window.innerHeight - rect.bottom - 8
    const gapAbove = rect.top - 8
    // 下面放不下、上面更宽敞时翻上去——总比给一个 100px 高的列表强
    const above = gapBelow < 200 && gapAbove > gapBelow
    const height = Math.max(160, Math.min(maxHeight, above ? gapAbove : gapBelow))
    const left = Math.max(8, Math.min(rect.left, window.innerWidth - width - 8))
    style.value = {
      position: 'fixed',
      left: `${left}px`,
      width: `${width}px`,
      maxHeight: `${height}px`,
      transformOrigin: `${Math.round(rect.left + rect.width / 2 - left)}px ${above ? 'bottom' : 'top'}`,
      animation: 'ob-pop-in 150ms var(--ease-out)',
      ...(above
        ? { bottom: `${window.innerHeight - rect.top + 4}px` }
        : { top: `${rect.bottom + 4}px` }),
    }
  }

  const onDocumentDown = (event: MouseEvent) => {
    const target = event.target as Node | null
    if (!target) return
    if (
      triggerRef.value?.contains(target) ||
      panelRef.value?.contains(target) ||
      scrim?.el.contains(target) ||
      ignoreRefs.some((r) => r.value?.contains(target))
    )
      return
    close()
  }
  const onKeydown = (event: KeyboardEvent) => {
    if (event.key !== 'Escape') return
    event.preventDefault()
    event.stopPropagation()
    close()
    triggerRef.value?.focus({ preventScroll: true })
  }

  function close() {
    if (!open.value && !mobileSheet) return
    open.value = false
    closeMobileSheet(false)
    document.removeEventListener('mousedown', onDocumentDown, true)
    document.removeEventListener('keydown', onKeydown, true)
    window.removeEventListener('resize', place, true)
    window.removeEventListener('scroll', place, true)
  }

  // 打开之后:光标落进面板里的搜索框,列表滚到当前选中的那条并居中。
  // 选中的那条由各个下拉框自己标 data-active="true"。名单动辄上千条(geosite 有一千九),
  // 打开就停在最顶上等于每次都要重新搜一遍。窄屏不自动聚焦输入框(避免弹键盘)。
  const focusAndReveal = () => {
    nextTick(() => {
      const panel = panelRef.value
      if (!panel) return
      if (!isCompactMobile()) panel.querySelector<HTMLInputElement>('input')?.focus()
      panel.querySelector<HTMLElement>('[data-active="true"]')?.scrollIntoView({ block: 'center' })
    })
  }

  const toggle = () => {
    if (open.value) {
      close()
      return
    }
    place()
    open.value = true
    if (mobileSheet) nextTick(setupMobileSheet)
    focusAndReveal()
    document.addEventListener('mousedown', onDocumentDown, true)
    document.addEventListener('keydown', onKeydown, true)
    // 捕获阶段:滚动的是弹窗内部那个容器,事件不会冒泡到 window
    window.addEventListener('resize', place, true)
    window.addEventListener('scroll', place, true)
  }

  onBeforeUnmount(() => {
    document.removeEventListener('mousedown', onDocumentDown, true)
    document.removeEventListener('keydown', onKeydown, true)
    window.removeEventListener('resize', place, true)
    window.removeEventListener('scroll', place, true)
    open.value = false
    closeMobileSheet(true)
  })

  return { open, triggerRef, panelRef, style, toggle, close, focusAndReveal }
}
