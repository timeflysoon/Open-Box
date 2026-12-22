<template>
  <!-- 四个站点延迟小卡(对齐 511):品牌图标 + 固定槽位小柱 + 站名 + 延迟 / 不通。
       点哪张就只重测哪一张;自动测速开关和 ⚡ 按钮在上面「网络状态」的标题栏里(PanelOverviewCard.vue) -->
  <div class="@container">
    <div class="grid grid-cols-2 app-card-gap @[800px]:grid-cols-4">
      <div
        v-for="card in cards"
        :key="card.id"
        class="bg-base-100 border-base-300/60 hover:border-base-content/20 active:bg-base-200/40 flex cursor-pointer items-center app-card-gap app-card-inset rounded-xl border transition-[color,background-color,border-color,scale] duration-150 ease-out select-none active:scale-[0.98]"
        role="button"
        tabindex="0"
        :aria-busy="card.loading"
        @click="runSiteLatencyTest(card.id)"
        @keydown.enter.prevent="runSiteLatencyTest(card.id)"
        @keydown.space.prevent="runSiteLatencyTest(card.id)"
      >
        <span
          v-if="showIcon"
          class="bg-base-200/60 flex h-11 w-11 shrink-0 items-center justify-center rounded-xl"
        >
          <ProxyIcon
            v-if="card.iconUrl"
            :icon="card.iconUrl"
            :size="28"
            :margin="0"
          />
          <GlobeAltIcon
            v-else
            class="text-base-content/50 h-6 w-6"
          />
        </span>
        <span
          :ref="(el) => observe(el, card.id)"
          class="flex h-[34px] min-w-0 flex-1 items-end justify-start gap-[3px]"
        >
          <span
            v-for="(slot, i) in card.slots"
            :key="i"
            class="relative h-full w-[6px] shrink-0 detection-bar"
            :class="!slot && 'bg-base-content/10'"
            :data-chart-slot="slot ? 'filled' : 'empty'"
            v-tip="slot?.tip"
          >
            <span
              v-if="slot"
              class="absolute inset-x-0 bottom-0 detection-bar"
              :class="slot.color"
              :style="{ height: slot.height }"
            />
          </span>
        </span>
        <span class="flex max-w-[55%] shrink-0 flex-col">
          <span class="text-base-content/60 mb-1 truncate text-xs">{{ card.label }}</span>
          <span class="leading-none">
            <span
              v-if="card.loading && card.ms === undefined"
              class="loading loading-dots loading-sm text-base-content/60 my-1"
            ></span>
            <span
              v-else-if="card.ms === undefined"
              class="text-base-content/40 text-xl leading-none tabular-nums"
              >—</span
            >
            <span
              v-else-if="card.ms === null"
              class="text-xl leading-none font-semibold text-red-500 transition-opacity"
              :class="card.loading && 'opacity-40'"
            >
              <span class="text-base leading-none">{{ $t('siteLatencyUnreachable') }}</span>
            </span>
            <span
              v-else
              class="text-xl leading-none font-semibold tabular-nums transition-opacity"
              :class="[card.color, card.loading && 'opacity-40']"
            >
              {{ card.ms }}<span class="text-base-content/50 ml-1 text-xs leading-none font-normal">ms</span>
            </span>
          </span>
        </span>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import ProxyIcon from '@/components/proxies/ProxyIcon.vue'
import {
  activeSites,
  autoSiteLatencyTest,
  isValidSiteUrl,
  loadSiteHistory,
  runSiteLatencyTest,
  siteHistory,
  siteLabel,
  siteResults,
  testingSiteIds,
} from '@/composables/siteLatency'
import { NOT_CONNECTED } from '@/constant'
import { getColorForLatency } from '@/helper'
import { iconUrlFor } from '@/helper/iconUrl'
import { GlobeAltIcon } from '@heroicons/vue/24/outline'
import dayjs from 'dayjs'
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'

const { locale, t } = useI18n()

// 类名要写全,Tailwind 只编它在源码里见过的类
const barColor = (delay: number) => {
  if (delay === NOT_CONNECTED) return 'bg-high-latency'
  switch (getColorForLatency(delay)) {
    case 'text-low-latency':
      return 'bg-low-latency'
    case 'text-medium-latency':
      return 'bg-medium-latency'
    case 'text-high-latency':
      return 'bg-high-latency'
    default:
      return 'bg-base-content/20'
  }
}

const BAR_W = 6
const BAR_GAP = 3
const BAR_EDGE = 1
const MIN_BARS = 8
const ICON_SPACE = 56
const MIN_PCT = 5

const barsWidth = ref<Record<string, number>>({})
const iconFits = ref<Record<string, boolean>>({})
const showIcon = ref(true)
const needed = (n: number) => n * BAR_W + (n - 1) * BAR_GAP + BAR_EDGE

const observers = new Map<string, { node: HTMLElement; ob: ResizeObserver }>()
const observe = (el: unknown, id: string) => {
  const node = (el as HTMLElement | null) ?? null
  const cur = observers.get(id)
  if (cur && cur.node === node) return
  cur?.ob.disconnect()
  observers.delete(id)
  if (!node || !('ResizeObserver' in window)) return
  const ob = new ResizeObserver(([entry]) => {
    const w = entry?.contentRect.width ?? 0
    if (w <= 0) return
    barsWidth.value = { ...barsWidth.value, [id]: w }
    const withIcon = w + (showIcon.value ? ICON_SPACE : 0)
    iconFits.value = { ...iconFits.value, [id]: withIcon - ICON_SPACE >= needed(MIN_BARS) }
    const all = Object.values(iconFits.value).every(Boolean)
    if (all !== showIcon.value) showIcon.value = all
  })
  ob.observe(node)
  observers.set(id, { node, ob })
}
onBeforeUnmount(() => {
  for (const { ob } of observers.values()) ob.disconnect()
  observers.clear()
})

const barCount = (id: string) => {
  const w = barsWidth.value[id]
  if (!w) return 10
  return Math.max(1, Math.floor((w - BAR_EDGE + BAR_GAP) / (BAR_W + BAR_GAP)))
}
const visibleSamples = (id: string) => (siteHistory.value[id] ?? []).slice(-barCount(id))
// 511 的最大值只算正数延时(0 表示不通,按 100% 画)
const maxValue = computed(() =>
  Math.max(
    1,
    ...activeSites.value.flatMap((site) => visibleSamples(site.id).map((s) => s.delay)).filter((v) => v > 0),
  ),
)
const barHeight = (delay: number) =>
  delay === NOT_CONNECTED ? 100 : Math.max(MIN_PCT, Math.round((delay / maxValue.value) * 100))
const barColorFor = (delay: number) => barColor(delay === NOT_CONNECTED ? Number.MAX_SAFE_INTEGER : delay)

const delayText = (delay: number) => (delay === NOT_CONNECTED ? t('siteLatencyUnreachable') : `${delay} ms`)
const barTip = (sample: { time: string | number; delay: number; node?: string }, fallbackNode: string) => {
  const node = sample.node || fallbackNode
  const box = document.createElement('div')
  if (node) {
    const head = document.createElement('div')
    head.className = 'text-xs opacity-70'
    head.textContent = node
    box.append(head)
  }
  const body = document.createElement('div')
  body.textContent = `${dayjs(sample.time).format('MM-DD HH:mm:ss')} · ${delayText(sample.delay)}`
  box.append(body)
  return box
}
const lastNode = (id: string) => {
  const list = siteHistory.value[id] || []
  for (let i = list.length - 1; i >= 0; i--) if (list[i].node) return list[i].node as string
  return ''
}

const cards = computed(() =>
  activeSites.value.map((site) => {
    const valid = isValidSiteUrl(site.url)
    const result = siteResults.value[site.id]?.url === site.url ? siteResults.value[site.id] : undefined
    const history = siteHistory.value[site.id] || []
    const last = history.length ? history[history.length - 1] : undefined
    const ms: number | null | undefined = !valid
      ? null
      : result
        ? result.ms
        : last
          ? last.delay === NOT_CONNECTED
            ? null
            : last.delay
          : undefined
    const fallbackNode = lastNode(site.id)
    const count = barCount(site.id)
    const bars = visibleSamples(site.id).map((sample) => ({
      color: barColorFor(sample.delay),
      height: `${barHeight(sample.delay)}%`,
      tip: barTip(sample, fallbackNode),
    }))
    return {
      id: site.id,
      label: siteLabel(site, locale.value),
      iconUrl: iconUrlFor(site.icon),
      ms,
      loading: testingSiteIds.value.has(site.id),
      color: typeof ms === 'number' ? getColorForLatency(ms) : '',
      slots: Array.from({ length: count }, (_, i) => bars[i]),
    }
  }),
)

onMounted(async () => {
  try {
    await loadSiteHistory()
  } catch {}
  if (autoSiteLatencyTest.value) void runSiteLatencyTest()
})
</script>
