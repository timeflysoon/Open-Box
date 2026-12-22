// 卡片展开时的滚动锚点(对齐上游 v0.1.495 的 cardScrollAnchor)。
//
// 要解决的问题:全站卡片(代理组、订阅、节点质量、连接与日志分组……)点开时内容突然变高,
// 浏览器会让滚动条「跳到底部」——用户点的那张卡会被推走,得重新找位置。
// 做法是在展开瞬间记下卡片相对滚动容器的位置,布局变化后再把它拉回原处。
//
// 与上游一致的三条约束:
//   1. 只在对用户可见/可用的滚动容器上生效(overflowY 为 auto/scroll/overlay,且内容确实溢出);
//   2. 有最小顶部留白(minTopOffset,默认 12px),免得卡片紧贴容器上沿;
//   3. 用户一旦自己滚动(滚轮/触摸/指针按下/翻页键),立刻放弃本次锚定——不能和用户抢滚动条。

const MIN_TOP_OFFSET = 12

// 可滚动的 overflowY 取值
const isScrollableOverflow = (v: string) => v === 'auto' || v === 'scroll' || v === 'overlay'

/**
 * 从元素向上找第一个「可滚动且内容溢出」的祖先。
 * 找不到返回 null。返回的可能是内容还没溢出的最近滚动祖先(作为回退),
 * 与上游行为一致:没有真正溢出的容器时,退一次到「有 overflow 设置」的那个。
 */
export const findScrollParent = (el: HTMLElement | null): HTMLElement | null => {
  if (!el || typeof window === 'undefined') return null
  let fallback: HTMLElement | null = null
  for (let p = el.parentElement; p; p = p.parentElement) {
    const { overflowY } = window.getComputedStyle(p)
    if (!isScrollableOverflow(overflowY)) continue
    if (p.scrollHeight > p.clientHeight + 1) return p
    if (!fallback) fallback = p
  }
  return fallback
}

// 同一个滚动容器只保留一个锚定器(新的一次替换旧的)
const activeAnchors = new WeakMap<HTMLElement, () => void>()

/**
 * 在布局变化期间把 el 固定在滚动容器里的原位。
 * 返回「取消锚定」的函数;调用后不再纠正滚动位置。
 *
 * @param el            要固定的元素(通常是卡片根节点)
 * @param options.minTopOffset 最小顶部留白,默认 12px
 * @param options.durationMs   布局变化的持续时间(展开动画),在这段时间内持续纠正
 */
export const anchorScroll = (el: HTMLElement | null, options: { minTopOffset?: number; durationMs?: number } = {}) => {
  const noop = () => {}
  if (!el || typeof window === 'undefined') return noop
  const container = findScrollParent(el)
  if (!container) return noop

  // 上一个锚定器先撤掉,避免两个同时纠正
  activeAnchors.get(container)?.()

  const beforeOffset = el.getBoundingClientRect().top - container.getBoundingClientRect().top
  const paddingTop = Number.parseFloat(window.getComputedStyle(container).paddingTop) || 0
  const minTop = Math.max(MIN_TOP_OFFSET, options.minTopOffset ?? paddingTop)
  const duration = Math.max(0, options.durationMs ?? 0)

  let cancelled = false
  let rafId = 0

  // 把新位置换算成 scrollTop:优先保证「最小顶部留白」,再尽量回到原位
  const targetScrollTop = (afterOffset: number) => {
    const base = beforeOffset < minTop ? minTop : beforeOffset
    const delta = afterOffset - base
    if (Math.abs(delta) < 0.5) return container.scrollTop
    const max = Math.max(0, container.scrollHeight - container.clientHeight)
    let next = Math.max(0, container.scrollTop + delta)
    if (Number.isFinite(max)) next = Math.min(Math.max(0, max), next)
    return next
  }

  const apply = () => {
    if (!el.isConnected || !container.isConnected) return false
    const afterOffset = el.getBoundingClientRect().top - container.getBoundingClientRect().top
    const next = targetScrollTop(afterOffset)
    if (Math.abs(next - container.scrollTop) >= 0.5) container.scrollTop = next
    return true
  }

  const cancel = () => {
    if (cancelled) return
    cancelled = true
    if (rafId) cancelAnimationFrame(rafId)
    rafId = 0
    container.removeEventListener('wheel', cancel)
    container.removeEventListener('touchstart', cancel)
    container.removeEventListener('pointerdown', cancel)
    window.removeEventListener('keydown', onKeydown)
    if (activeAnchors.get(container) === cancel) activeAnchors.delete(container)
  }

  const onKeydown = (e: KeyboardEvent) => {
    if (['ArrowDown', 'ArrowUp', 'PageDown', 'PageUp', 'Home', 'End', ' '].includes(e.key)) cancel()
  }

  activeAnchors.set(container, cancel)
  container.addEventListener('wheel', cancel, { passive: true })
  container.addEventListener('touchstart', cancel, { passive: true })
  container.addEventListener('pointerdown', cancel, { passive: true })
  window.addEventListener('keydown', onKeydown, { passive: true })

  // 布局变化是异步的:持续纠正到超过 durationMs,再多跑两帧确保动画收尾
  const started = performance.now()
  let settleFrames = 2
  const tick = () => {
    if (cancelled) return
    if (!apply()) {
      cancel()
      return
    }
    if (performance.now() - started < duration) {
      rafId = requestAnimationFrame(tick)
      return
    }
    if (settleFrames > 0) {
      settleFrames -= 1
      rafId = requestAnimationFrame(tick)
      return
    }
    cancel()
  }
  rafId = requestAnimationFrame(tick)

  return cancel
}
// ---- 511 p():列表里某一项展开 / 收起后保持它在滚动容器里的位置(卡片/日志/表格共用) ----
export interface PreservedRowPosition {
  getScrollElement: () => HTMLElement | null
  getListElement?: () => HTMLElement | null
  findIndexByKey: (key: string | number) => number
  getItemOffset: (index: number) => number | undefined
  getRowElement: (index: number) => HTMLElement | null
  minTopOffset?: number
}

const maxScrollTopOf = (el: HTMLElement) => Math.max(0, el.scrollHeight - el.clientHeight)
const clampScrollTop = (value: number, max: number) => Math.min(Math.max(0, max), value)

const scrollTopForOffset = (opts: {
  currentScrollTop: number
  beforeOffset: number
  afterOffset: number
  minTopOffset: number
  maxScrollTop: number
}) => {
  const anchor = opts.beforeOffset < opts.minTopOffset ? opts.minTopOffset : opts.beforeOffset
  const delta = opts.afterOffset - anchor
  if (Math.abs(delta) < 0.5) return opts.currentScrollTop
  return clampScrollTop(Math.max(0, opts.currentScrollTop + delta), opts.maxScrollTop)
}

const scrollTopForItemStart = (opts: {
  beforeOffset: number
  itemStart: number
  minTopOffset: number
  maxScrollTop: number
}) => {
  const anchor = opts.beforeOffset < opts.minTopOffset ? opts.minTopOffset : opts.beforeOffset
  return clampScrollTop(Math.max(0, opts.itemStart - anchor), opts.maxScrollTop)
}

const minTopOffsetFor = (el: HTMLElement, configured?: number) => {
  if (typeof configured === 'number' && Number.isFinite(configured)) return configured
  const padding = Number.parseFloat(getComputedStyle(el).paddingTop) || 0
  return Math.max(MIN_TOP_OFFSET, padding)
}

export const preserveRowPosition = (
  target: PreservedRowPosition,
  key: string | number,
  fallbackRow?: Element | null,
) => {
  const noop = () => {}
  if (typeof window === 'undefined') return noop
  const scrollEl = target.getScrollElement()
  if (!scrollEl) return noop
  const startIndex = target.findIndexByKey(key)
  if (startIndex < 0) return noop

  const scrollRect = scrollEl.getBoundingClientRect()
  const minTop = minTopOffsetFor(scrollEl, target.minTopOffset)
  const beforeOffset = fallbackRow
    ? fallbackRow.getBoundingClientRect().top - scrollRect.top
    : minTop

  return () => {
    requestAnimationFrame(() => {
      if (!scrollEl.isConnected) return
      const index = target.findIndexByKey(key)
      if (index < 0) return
      const maxScroll = maxScrollTopOf(scrollEl)
      const list = target.getListElement?.()
      const listOffset = list
        ? list.getBoundingClientRect().top - scrollEl.getBoundingClientRect().top + scrollEl.scrollTop
        : 0
      const itemStart = target.getItemOffset(index)
      if (
        typeof itemStart === 'number' &&
        Number.isFinite(itemStart) &&
        (index !== startIndex || beforeOffset < minTop)
      ) {
        const next = scrollTopForItemStart({
          beforeOffset,
          itemStart: listOffset + itemStart,
          minTopOffset: minTop,
          maxScrollTop: maxScroll,
        })
        if (Math.abs(next - scrollEl.scrollTop) >= 0.5) scrollEl.scrollTop = next
      }
      requestAnimationFrame(() => {
        if (!scrollEl.isConnected) return
        const row = target.getRowElement(index)
        if (!row || !row.isConnected) return
        const afterOffset = row.getBoundingClientRect().top - scrollEl.getBoundingClientRect().top
        const next = scrollTopForOffset({
          currentScrollTop: scrollEl.scrollTop,
          beforeOffset,
          afterOffset,
          minTopOffset: minTop,
          maxScrollTop: maxScrollTopOf(scrollEl),
        })
        if (Math.abs(next - scrollEl.scrollTop) >= 0.5) scrollEl.scrollTop = next
      })
    })
  }
}
