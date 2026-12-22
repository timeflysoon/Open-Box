import { renderRoutes } from '@/helper'
import { swipeInPages } from '@/store/settings'
import { useSwipe } from '@vueuse/core'
import { computed, ref, watch, type Ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'

export const disableSwipe = ref(false)

const isEditableTarget = (target: EventTarget | null) =>
  target instanceof HTMLElement && (target.isContentEditable || !!target.closest('input, textarea, select'))

const hasHorizontalScrollWithin = (target: EventTarget | null, boundary: Element | null) => {
  for (let el = target instanceof Element ? target : null; el && el !== boundary; el = el.parentElement) {
    if (el.scrollWidth > el.clientWidth && /^(auto|scroll)$/.test(getComputedStyle(el).overflowX)) return true
  }
  return false
}

export const useProxySwipe = <T>(
  container: Ref<Element | null | undefined>,
  items: T[],
  current: Ref<T>,
  onChange: (value: T) => void,
) => {
  let active = false
  useSwipe(container, {
    threshold: 90,
    onSwipeStart(event) {
      active =
        swipeInPages.value &&
        !disableSwipe.value &&
        !isEditableTarget(event.target) &&
        !hasHorizontalScrollWithin(event.target, container.value ?? null)
    },
    onSwipeEnd(event, direction) {
      if (!active || event.type !== 'touchend' || event.touches.length || disableSwipe.value) return
      if (document.querySelector('dialog:modal')) return
      if (isEditableTarget(document.activeElement)) return
      if (window.getSelection()?.toString()) return
      const delta = direction === 'left' ? 1 : direction === 'right' ? -1 : 0
      const index = items.indexOf(current.value)
      if (delta && index >= 0) onChange(items[(index + delta + items.length) % items.length])
    },
  })
}

export const useSwipeRouter = () => {
  const swiperRef = ref()
  const route = useRoute()
  const router = useRouter()
  const { direction } = useSwipe(swiperRef, { threshold: 90 })

  const swipeList = computed(() =>
    renderRoutes.value.map(
      (r) => [() => route.name === r, () => router.push({ name: r })] as const,
    ),
  )

  const getNextIndexInSwipeList = () => {
    return swipeList.value.findIndex((s) => s[0]())
  }

  const getNextRouteName = () => {
    return swipeList.value[(getNextIndexInSwipeList() + 1) % swipeList.value.length]?.[1]?.()
  }
  const getPrevRouteName = () => {
    return swipeList.value[
      (getNextIndexInSwipeList() - 1 + swipeList.value.length) % swipeList.value.length
    ]?.[1]?.()
  }

  const isInputActive = () => {
    const activeEl = document.activeElement
    return activeEl && (activeEl.tagName === 'INPUT' || activeEl.tagName === 'TEXTAREA')
  }

  watch(direction, () => {
    if (!swipeInPages.value) return

    if (
      document.querySelector('dialog:modal') ||
      isInputActive() ||
      window.getSelection()?.toString()?.length ||
      disableSwipe.value
    )
      return
    if (direction.value === 'right') {
      getPrevRouteName()
    } else if (direction.value === 'left') {
      getNextRouteName()
    }
  })

  return {
    swiperRef,
  }
}
