<template>
  <div
    ref="previewRef"
    class="flex flex-wrap"
    :class="[showDots ? 'gap-1' : 'app-card-gap', !flushTop && 'pt-[var(--app-card-space)]']"
    :style="deferred ? { minHeight: `${reservedHeight}px` } : undefined"
  >
    <template v-if="showDots">
      <!-- 511:折叠态圆点只做状态指示(静态 span,aria-hidden),不可点击/悬停;点卡片标题展开 -->
      <span
        v-for="node in deferred ? [] : nodesLatency"
        :key="node.name"
        aria-hidden="true"
        class="flex h-4 w-4 items-center justify-center rounded-full"
        :class="getBgColor(node.latency)"
      >
        <span
          v-if="isCurrent(node.name)"
          class="h-2 w-2 rounded-full bg-white"
        ></span>
      </span>
    </template>
    <div
      v-else
      class="flex flex-1 items-center justify-center overflow-hidden rounded-2xl *:h-2"
    >
      <div
        :class="getBgColor(lowLatency - 1)"
        :style="{
          width: `${(goodsCounts * 100) / nodes.length}%`,
        }"
      />
      <div
        :class="getBgColor(mediumLatency - 1)"
        :style="{
          width: `${(mediumCounts * 100) / nodes.length}%`,
        }"
      />
      <div
        :class="getBgColor(mediumLatency + 1)"
        :style="{
          width: `${(badCounts * 100) / nodes.length}%`,
        }"
      />
      <div
        :class="getBgColor(NOT_CONNECTED)"
        :style="{
          width: `${(notConnectedCounts * 100) / nodes.length}%`,
        }"
      />
    </div>
  </div>
</template>

<script setup lang="ts">
import { NOT_CONNECTED, PROXY_PREVIEW_TYPE } from '@/constant'
import { getLatencyByName, isLoadBalanceNodeInUse } from '@/store/proxies'
import { lowLatency, mediumLatency, proxyPreviewType } from '@/store/settings'
import { useElementVisibility, useResizeObserver } from '@vueuse/core'
import { computed, onMounted, ref, watch } from 'vue'

const props = defineProps<{
  nodes: string[]
  now?: string
  groupName?: string
  balanceGroupName?: string
  forceDots?: boolean
  relaxedDotsSpacing?: boolean
  flushTop?: boolean
}>()

const previewRef = ref<HTMLElement>()
const isCurrent = (node: string) =>
  isLoadBalanceNodeInUse(props.balanceGroupName ?? props.groupName, node) ?? props.now === node

const width = ref(0)
const rootFontSize = ref(16)
const visible = useElementVisibility(previewRef, { rootMargin: '200px 0px' })
const everVisible = ref(typeof IntersectionObserver === 'undefined')
watch(
  visible,
  (value) => {
    if (value) everVisible.value = true
  },
  { immediate: true },
)
const syncWidth = (value: number) => {
  width.value = value
  rootFontSize.value = Number.parseFloat(getComputedStyle(document.documentElement).fontSize) || 16
}
onMounted(() => syncWidth(previewRef.value?.clientWidth || 0))
useResizeObserver(previewRef, (entries) => {
  const entry = entries[0]
  if (entry) syncWidth(entry.contentRect.width)
})

// 511 的占位高度公式:圆点 1rem、间距 0.25rem,按容器宽度算行数,加上卡片顶部内边距(12px)
const reservedHeightFor = (
  count: number,
  containerWidth: number,
  rem: number,
  topPadding: number,
) => {
  const unit = Number.isFinite(rem) && rem > 0 ? rem : 16
  const gap = unit / 4
  const perRow = Math.max(1, Math.floor((Math.max(0, containerWidth) + gap) / (unit + gap)))
  const rows = Math.ceil(Math.max(0, count) / perRow)
  return rows * unit + Math.max(0, rows - 1) * gap + topPadding
}
const showDots = computed(
  () => Boolean(props.forceDots) || proxyPreviewType.value !== PROXY_PREVIEW_TYPE.BAR,
)
const deferred = computed(() => showDots.value && props.nodes.length > 64 && !everVisible.value)
const reservedHeight = computed(() =>
  reservedHeightFor(props.nodes.length, width.value, rootFontSize.value, props.flushTop ? 0 : 12),
)
const nodesLatency = computed(() =>
  props.nodes.map((name) => ({ latency: getLatencyByName(name, props.groupName), name })),
)
const getBgColor = (latency: number) => {
  if (latency === NOT_CONNECTED) return 'bg-base-content/60'
  if (latency < lowLatency.value) return 'bg-low-latency'
  if (latency <= mediumLatency.value) return 'bg-medium-latency'
  return 'bg-high-latency'
}
const goodsCounts = computed(
  () =>
    nodesLatency.value.filter(
      (node) => node.latency < lowLatency.value && node.latency > NOT_CONNECTED,
    ).length,
)
const mediumCounts = computed(
  () =>
    nodesLatency.value.filter(
      (node) => node.latency >= lowLatency.value && node.latency <= mediumLatency.value,
    ).length,
)
const badCounts = computed(
  () => nodesLatency.value.filter((node) => node.latency > mediumLatency.value).length,
)
const notConnectedCounts = computed(
  () => nodesLatency.value.filter((node) => node.latency === NOT_CONNECTED).length,
)
</script>
