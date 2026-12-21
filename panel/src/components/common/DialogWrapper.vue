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
          class="modal-box bg-base-100 relative flex max-h-[90dvh] flex-col overflow-hidden p-0 max-md:max-h-[70dvh]"
          :class="[
            blurIntensity < 5 && 'backdrop-blur-sm!',
            mobileFullscreen &&
              'h-[90dvh] max-md:h-dvh max-md:max-h-dvh max-md:min-h-dvh max-md:w-screen max-md:max-w-none max-md:rounded-none max-md:m-0',
            boxClass,
          ]"
          @click.stop
        >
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

<script setup lang="ts">
import { blurIntensity } from '@/store/settings'
import { XMarkIcon } from '@heroicons/vue/24/outline'
import { defineComponent, ref, useId, useSlots, watch } from 'vue'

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
watch(isOpen, (value) => {
  if (value) rendered.value = true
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
</style>
