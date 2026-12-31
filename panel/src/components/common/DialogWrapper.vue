<template>
  <Teleport to="#app-content">
    <Transition
      name="modal"
      @after-leave="rendered = false"
    >
      <div
        v-show="isOpen"
        ref="backdropRef"
        class="modal modal-open"
        :class="modalClass"
        :style="keyboardOffset ? { paddingBottom: keyboardOffset + 'px' } : undefined"
        role="dialog"
        aria-modal="true"
        :aria-labelledby="title ? titleId : undefined"
        @keydown.escape="close"
      >
        <!-- 遮罩层，点击关闭 -->
        <div
          class="modal-backdrop w-screen"
          aria-hidden="true"
          @click="close"
        />
        <!-- 弹层内容，阻止点击穿透 -->
        <div
          ref="modalBoxRef"
          class="modal-box bg-base-100 relative flex max-h-[90dvh] flex-col overflow-hidden p-0 max-md:max-h-[88dvh]"
          :class="[
            blurIntensity < 5 && 'backdrop-blur-sm!',
            mobileFullscreen &&
              'h-[90dvh] max-md:h-dvh max-md:max-h-dvh max-md:min-h-dvh max-md:w-screen max-md:max-w-none max-md:rounded-none max-md:m-0',
            drawerDragging && 'drawer-dragging',
            boxClass,
          ]"
          :style="drawerDragOffset ? { transform: `translateY(${drawerDragOffset}px)` } : undefined"
          @click.stop
        >
          <div
            class="drawer-handle flex shrink-0 cursor-grab touch-none items-center justify-center py-2 select-none md:hidden"
            aria-hidden="true"
            @touchstart.passive="onDrawerTouchStart"
            @touchmove="onDrawerTouchMove"
            @touchend="onDrawerTouchEnd"
            @touchcancel="onDrawerTouchEnd"
          >
            <span class="bg-base-content/30 h-1.5 w-10 rounded-full" />
          </div>
          <div
            v-if="(title || slots['title-left']) && rendered"
            :id="titleId"
            class="after:border-base-content/10 relative flex shrink-0 items-center gap-2 app-card-inset text-base font-semibold after:pointer-events-none after:absolute after:inset-x-[var(--app-card-space)] after:bottom-0 after:border-b"
            :class="headerClass"
          >
            <FrozenSlot :frozen="!isOpen">
              <slot name="title-left" />
            </FrozenSlot>
            <span v-if="title">
              {{ title }}
            </span>
            <FrozenSlot :frozen="!isOpen">
              <slot name="title-right" />
            </FrozenSlot>
            <button
              type="button"
              class="btn btn-circle btn-ghost btn-xs absolute top-1/2 right-[var(--app-card-space)] -translate-y-1/2"
              aria-label="close"
              @click="close"
            >
              <XMarkIcon class="h-4 w-4" />
            </button>
          </div>
          <!-- 工具栏(可选):页签这类要固定在内容区上面的东西,内容多了只滚下面的内容区 -->
          <div
            v-if="slots.toolbar && rendered"
            class="dialog-toolbar max-h-[40dvh] min-h-0 shrink-0 overflow-y-auto overscroll-contain px-[var(--app-card-space)] pt-[var(--app-card-space)]"
          >
            <FrozenSlot :frozen="!isOpen">
              <slot name="toolbar" />
            </FrozenSlot>
          </div>
          <div
            v-if="rendered"
            :class="[
              'dialog-content min-h-0 flex-1 overflow-y-auto overscroll-contain',
              noPadding ? 'p-0' : 'app-card-inset',
              contentClass,
            ]"
          >
            <FrozenSlot :frozen="!isOpen">
              <slot />
            </FrozenSlot>
          </div>
          <!-- 底栏(可选):取消 / 保存这类按钮固定在内容区下面,内容多了只滚内容 -->
          <div
            v-if="slots.footer && rendered"
            class="before:border-base-content/10 relative flex shrink-0 items-center justify-end gap-2 app-card-inset before:pointer-events-none before:absolute before:inset-x-[var(--app-card-space)] before:top-0 before:border-t"
            :class="footerClass"
          >
            <FrozenSlot :frozen="!isOpen">
              <slot name="footer" />
            </FrozenSlot>
          </div>
        </div>
      </div>
    </Transition>
  </Teleport>
</template>

<script lang="ts">
// 当前打开的弹窗栈:Esc 只关最上层,Tab 在弹窗内循环
const dialogStack: Array<() => void> = []
</script>

<script setup lang="ts">
import { blurIntensity } from '@/store/settings'
import { XMarkIcon } from '@heroicons/vue/24/outline'
import { defineComponent, nextTick, onBeforeUnmount, ref, useId, useSlots, watch } from 'vue'

const isOpen = defineModel<boolean>()
defineProps<{
  noPadding?: boolean
  modalClass?: string
  boxClass?: string
  contentClass?: string
  headerClass?: string
  footerClass?: string
  title?: string
  mobileFullscreen?: boolean
}>()
const slots = useSlots()
const titleId = useId()

// 关闭动画期间继续保留最后一次打开时的插槽内容(与 511 的 FrozenSlot 等价):
// 打开时随 isOpen 更新,开始关闭(!isOpen)后冻结到离场过渡结束渲染标记清零。
const rendered = ref(!!isOpen.value)
const modalBoxRef = ref<HTMLElement | null>(null)
let previouslyFocused: HTMLElement | null = null

// 移动端底部抽屉：只从拖拽把手开始纵向拖动，横向手势不拦截内容滚动，超过阈值下滑关闭。
const drawerDragOffset = ref(0)
const drawerDragging = ref(false)
let drawerStartY = 0
let drawerStartX = 0
let drawerAxis = ''
const onDrawerTouchStart = (e: TouchEvent) => {
  if (window.innerWidth >= 768 || e.touches.length !== 1) return
  const touch = e.touches[0]
  drawerStartY = touch.clientY
  drawerStartX = touch.clientX
  drawerAxis = ''
  drawerDragging.value = true
  drawerDragOffset.value = 0
}
const onDrawerTouchMove = (e: TouchEvent) => {
  if (!drawerDragging.value || e.touches.length !== 1) return
  const touch = e.touches[0]
  const dy = touch.clientY - drawerStartY
  const dx = touch.clientX - drawerStartX
  if (!drawerAxis && (Math.abs(dy) > 4 || Math.abs(dx) > 4)) {
    drawerAxis = Math.abs(dx) > Math.abs(dy) ? 'x' : 'y'
  }
  if (drawerAxis !== 'y') return
  drawerDragOffset.value = Math.max(0, dy)
}
const onDrawerTouchEnd = () => {
  if (!drawerDragging.value) return
  const shouldClose = drawerAxis === 'y' && drawerDragOffset.value > 96
  drawerDragging.value = false
  drawerDragOffset.value = 0
  drawerAxis = ''
  if (shouldClose) close()
}

// 软键盘弹出时 visualViewport 变矮；把底部抽屉抬到视口上方并保留原有滚动区。
const keyboardOffset = ref(0)
const updateViewport = () => {
  const viewport = window.visualViewport
  const height = viewport?.height ?? window.innerHeight
  const offsetTop = viewport?.offsetTop ?? 0
  keyboardOffset.value = Math.max(0, window.innerHeight - height - offsetTop)
}
const bindViewport = () => {
  window.addEventListener('resize', updateViewport)
  window.visualViewport?.addEventListener('resize', updateViewport)
  window.visualViewport?.addEventListener('scroll', updateViewport)
  updateViewport()
}
const unbindViewport = () => {
  window.removeEventListener('resize', updateViewport)
  window.visualViewport?.removeEventListener('resize', updateViewport)
  window.visualViewport?.removeEventListener('scroll', updateViewport)
  keyboardOffset.value = 0
}

const focusFirst = () => {
  const box = modalBoxRef.value
  if (!box) return
  const preferred = box.querySelector<HTMLElement>(
    'input:not([type="hidden"]):not([disabled]):not([readonly]), select:not([disabled]), textarea:not([disabled])',
  )
  const fallback = box.querySelector<HTMLElement>('button:not([disabled]), [href], [tabindex]:not([tabindex="-1"])')
  ;(preferred || fallback || box).focus?.()
}

const onKeydown = (e: KeyboardEvent) => {
  if (dialogStack[dialogStack.length - 1] !== close) return
  if (e.key === 'Escape') {
    e.preventDefault()
    e.stopPropagation()
    close()
    return
  }
  if (e.key !== 'Tab') return
  const box = modalBoxRef.value
  if (!box) return
  const items = Array.from(
    box.querySelectorAll<HTMLElement>('input:not([type="hidden"]):not([disabled]), select:not([disabled]), textarea:not([disabled]), button:not([disabled]), [href], [tabindex]:not([tabindex="-1"])'),
  ).filter((el) => el.offsetParent !== null || el === document.activeElement)
  if (!items.length) return
  const first = items[0]
  const last = items[items.length - 1]
  const active = document.activeElement as HTMLElement | null
  if (e.shiftKey) {
    if (!active || active === first || !box.contains(active)) {
      e.preventDefault()
      last.focus()
    }
  } else if (active === last || !box.contains(active)) {
    e.preventDefault()
    first.focus()
  }
}

watch(isOpen, async (value) => {
  if (value) {
    rendered.value = true
    previouslyFocused = document.activeElement instanceof HTMLElement ? document.activeElement : null
    if (!dialogStack.includes(close)) dialogStack.push(close)
    window.addEventListener('keydown', onKeydown, true)
    bindViewport()
    await nextTick()
    focusFirst()
  } else {
    const i = dialogStack.indexOf(close)
    if (i >= 0) dialogStack.splice(i, 1)
    window.removeEventListener('keydown', onKeydown, true)
    unbindViewport()
    drawerDragging.value = false
    drawerDragOffset.value = 0
    if (previouslyFocused?.isConnected) previouslyFocused.focus?.()
    previouslyFocused = null
  }
})
onBeforeUnmount(() => {
  const i = dialogStack.indexOf(close)
  if (i >= 0) dialogStack.splice(i, 1)
  window.removeEventListener('keydown', onKeydown, true)
  unbindViewport()
})

const FrozenSlot = defineComponent({
  props: { frozen: Boolean },
  setup(_, { slots: innerSlots }) {
    let cached: ReturnType<NonNullable<typeof innerSlots.default>> | undefined
    return () => {
      if (!_.frozen || !cached) cached = innerSlots.default?.()
      return cached
    }
  },
})

function close() {
  isOpen.value = false
}
</script>

<style scoped>
/* 进入/离开过渡 */
.modal-enter-active,
.modal-leave-active {
  transition: opacity 0.2s ease;
}
.modal-enter-active .modal-backdrop,
.modal-leave-active .modal-backdrop {
  transition: opacity 0.2s ease;
}
.modal-enter-from,
.modal-leave-to {
  opacity: 0;
}
.modal-enter-from .modal-backdrop,
.modal-leave-to .modal-backdrop {
  opacity: 0;
}
.modal-enter-active .modal-box,
.modal-leave-active .modal-box {
  transition: transform 0.2s ease;
}
.modal-enter-from .modal-box,
.modal-leave-to .modal-box {
  transform: scale(0.95);
}
.drawer-dragging {
  transition: none !important;
}
@media (max-width: 767px) {
  .modal {
    align-items: flex-end;
    touch-action: pan-y;
  }
  .modal-box {
    width: 100%;
    max-width: 100%;
    margin-top: 0;
    margin-right: 0;
    margin-left: 0;
    max-height: 88dvh;
    border-bottom-right-radius: 0;
    border-bottom-left-radius: 0;
    touch-action: pan-y;
    overscroll-behavior: contain;
    transition: transform 0.18s ease;
  }
  .modal-enter-active .modal-box,
  .modal-leave-active .modal-box {
    transition: transform 0.22s ease;
  }
  .modal-enter-from .modal-box,
  .modal-leave-to .modal-box {
    transform: translateY(100%) !important;
  }
}
</style>
