<template>
  <div
    ref="cardRef"
    :class="['collapse', [isExpanded ? 'collapse-open' : 'collapse-close', fadeContent && 'collapse-fade-content']]"
  >
    <div
      class="app-card-inset collapse-title overflow-hidden"
      :class="[!disableCollapse && 'cursor-pointer']"
      @click="toggle"
    >
      <slot name="title" />
      <slot
        v-if="!isExpanded"
        name="preview"
      />
    </div>
    <div class="collapse-content !p-0">
      <div
        v-if="shouldRenderContent"
        ref="contentRef"
        class="app-collapse-inset"
        :class="[
          fadeContent
            ? 'motion-safe:animate-[ob-fade-in_160ms_ease-out]'
            : 'transition-opacity duration-200',
          contentScrollable && 'max-h-108 overflow-y-auto',
          contentScrollable && SCROLLABLE_PARENT_CLASS,
          !isExpanded && 'opacity-0',
        ]"
      >
        <slot name="content" />
      </div>
      <div
        v-else-if="delayedExpanded && !contentLoaded"
        aria-hidden="true"
        :style="{ height: `${cachedHeight}px` }"
      ></div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { anchorScroll } from '@/helper/cardScrollAnchor'
import { SCROLLABLE_PARENT_CLASS } from '@/helper/utils'
import { isWindowResizing } from '@/helper/windowResizeState'
import { collapseGroupMap } from '@/store/settings'
import { useElementVisibility, useResizeObserver } from '@vueuse/core'
import { computed, onBeforeUnmount, ref, watch } from 'vue'

const props = withDefaults(
  defineProps<{
    name: string
    contentScrollable?: boolean
    disableCollapse?: boolean
    fadeContent?: boolean
    lazyContent?: boolean
  }>(),
  {
    contentScrollable: true,
    disableCollapse: false,
    fadeContent: false,
    lazyContent: false,
  },
)

// 折叠展开后延迟 320ms 再卸载内容,收起动画期间内容还在;fade 模式不走这个延迟(511 的 Rt)
const DELAY_MS = 320
const showCollapse = computed({
  get() {
    return collapseGroupMap.value[props.name]
  },
  set(value) {
    collapseGroupMap.value[props.name] = value
  },
})
const isExpanded = computed(() => props.disableCollapse || showCollapse.value)
const delayedExpanded = ref(isExpanded.value)
let delayedTimer: ReturnType<typeof setTimeout> | undefined
watch(isExpanded, (value) => {
  clearTimeout(delayedTimer)
  if (value || props.fadeContent) {
    delayedExpanded.value = value
    return
  }
  delayedTimer = setTimeout(() => {
    if (!isExpanded.value) delayedExpanded.value = false
  }, DELAY_MS)
})
onBeforeUnmount(() => clearTimeout(delayedTimer))

const cardRef = ref<HTMLElement>()
const contentRef = ref<HTMLElement>()
const toggle = () => {
  if (props.disableCollapse) return
  anchorScroll(cardRef.value ?? null, { durationMs: props.fadeContent ? 180 : 320 })
  showCollapse.value = !showCollapse.value
}

// 可见后懒挂内容 + 记住每个卡片展开后的高度,收起再展开时先占位避免滚动条跳
const visible = useElementVisibility(cardRef, { rootMargin: '300px 0px' })
const contentLoaded = ref(
  !props.lazyContent || props.disableCollapse || typeof IntersectionObserver === 'undefined',
)
watch(
  [visible, isExpanded],
  ([isVisible, expanded]) => {
    if (isVisible && expanded) contentLoaded.value = true
  },
  { immediate: true },
)

const cardWidth = ref(0)
useResizeObserver(cardRef, (entries) => {
  const entry = entries[0]
  if (entry) cardWidth.value = entry.contentRect.width
})
const heightCache = new Map<string, { width: number; height: number }>()
useResizeObserver(contentRef, (entries) => {
  const entry = entries[0]
  if (!entry) return
  const height = entry.borderBoxSize?.[0]?.blockSize ?? entry.contentRect.height
  if (!isExpanded.value || !cardWidth.value || height <= 0) return
  heightCache.set(props.name, { width: cardWidth.value, height })
  if (heightCache.size > 200) heightCache.delete(heightCache.keys().next().value as string)
})
const cachedHeight = computed(() => {
  const cached = heightCache.get(props.name)
  return cached && Math.abs(cached.width - cardWidth.value) < 1 ? cached.height : 320
})
const shouldRenderContent = computed(
  () => (props.disableCollapse || delayedExpanded.value) && contentLoaded.value && !isWindowResizing.value,
)
</script>
