<template>
  <div
    ref="parentRef"
    class="flex h-full w-full flex-col overflow-y-auto [overflow-anchor:none]"
  >
    <slot name="before" />
    <div
      v-if="data.length > 0"
      ref="listRef"
      class="relative w-full"
      :style="{
        height: `${totalSize}px`,
      }"
    >
      <div
        class="app-card-inset absolute top-0 left-0 w-full"
        :style="{
          transform: `translateY(${virtualRows[0]?.start ?? 0}px)`,
        }"
      >
        <div
          v-for="row in virtualRows"
          :key="row.key.toString()"
          :data-index="row.index"
          :ref="(ref) => measureElement(ref as Element | null)"
          :style="spacingStyle(row.index)"
        >
          <slot
            :item="data[row.index]"
            :index="row.index"
          />
        </div>
      </div>
    </div>
    <div
      v-else
      class="card app-card-inset app-card-margin flex-row text-sm"
    >
      {{ $t('noContent') }}
    </div>
  </div>
</template>

<script setup lang="ts">
import { usePaddingForViews } from '@/composables/paddingViews'
import { preserveRowPosition } from '@/helper/cardScrollAnchor'
import { useVirtualizer } from '@tanstack/vue-virtual'
import { computed, nextTick, ref } from 'vue'

// 与 511 一致:列表底部多留 8px,抵消外面 app-card-padding 的安全边距
const { paddingBottom } = usePaddingForViews({
  offsetTop: 0,
  offsetBottom: -8,
})
const parentRef = ref<HTMLElement | null>(null)
const listRef = ref<HTMLElement | null>(null)
const props = withDefaults(
  defineProps<{
    // eslint-disable-next-line @typescript-eslint/no-explicit-any
    data: any[]
    size?: number
    overscan?: number
    // 条目有增删 / 重排时,用稳定的键让已经量好的行高跟着条目走(默认用下标)
    getItemKey?: (index: number) => string | number
    // 第 index 条和下一条之间的间距(CSS 长度),默认用卡片间距
    itemSpacing?: (index: number) => string
    // 最后一条是否额外让出底部安全区
    avoidDock?: boolean
  }>(),
  {
    data: () => [],
    size: 64,
    overscan: 24,
    avoidDock: true,
  },
)
const virutalOptions = computed(() => {
  return {
    count: props.data.length,
    getScrollElement: () => parentRef.value,
    estimateSize: () => props.size,
    overscan: props.overscan,
    ...(props.getItemKey ? { getItemKey: props.getItemKey } : {}),
  }
})

const rowVirtualizer = useVirtualizer(virutalOptions)
const virtualRows = computed(() => rowVirtualizer.value.getVirtualItems())
const totalSize = computed(() => rowVirtualizer.value.getTotalSize())

const marginBottom = (index: number) => {
  if (props.avoidDock && index === props.data.length - 1) return `${paddingBottom.value}px`

  return props.itemSpacing ? props.itemSpacing(index) : 'var(--app-card-space, 12px)'
}
const spacingStyle = (index: number) =>
  props.itemSpacing
    ? { paddingBottom: marginBottom(index) }
    : { marginBottom: marginBottom(index) }
const measureElement = (el: Element | null) => {
  if (!el) {
    return
  }

  nextTick(() => {
    rowVirtualizer.value.measureElement(el)
  })

  return undefined
}

const keyAt = (index: number) => {
  if (props.getItemKey) return props.getItemKey(index)
  return index
}
defineExpose({
  // 511 VirtualScroller.preserveRowPosition:按条目的稳定键记住它展开前在哪里,重排 / 增删后滚回原位
  preserveRowPosition: (key: string | number, fallbackEl?: Element | null) => {
    const findIndexByKey = (wanted: string | number) => {
      for (let index = 0; index < props.data.length; index += 1) {
        if (keyAt(index) === wanted) return index
      }
      return -1
    }
    const getRowElement = (index: number) =>
      parentRef.value?.querySelector<HTMLElement>(`[data-index="${index}"]`) ?? null
    const fallbackRow =
      fallbackEl ??
      (() => {
        const index = findIndexByKey(key)
        return index >= 0 ? getRowElement(index) : null
      })()
    return preserveRowPosition(
      {
        getScrollElement: () => parentRef.value,
        getListElement: () => listRef.value,
        findIndexByKey,
        getItemOffset: (index) => rowVirtualizer.value.getOffsetForIndex(index, 'start')?.[0],
        getRowElement,
      },
      key,
      fallbackRow,
    )
  },
})
</script>
