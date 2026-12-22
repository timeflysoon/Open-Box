<template>
  <div class="flex flex-col gap-2">
    <div class="relative h-44 w-full">
      <div
        ref="chartEl"
        class="h-full w-full cursor-pointer"
      />
      <div
        ref="probe"
        class="bg-(--app-traffic-in) text-(--app-traffic-out) border-t-base-100/70 hidden"
      />
      <div
        ref="selectedProbe"
        class="hidden"
        :style="{
          backgroundColor: 'var(--app-traffic-in-selected)',
          color: 'var(--app-traffic-out-selected)',
          borderTopColor: 'var(--app-traffic-in-ring)',
          borderBottomColor: 'var(--app-traffic-out-ring)',
        }"
      />
    </div>
    <div
      class="text-base-content/70 flex min-h-4 flex-wrap items-center justify-center gap-x-4 gap-y-1 text-xs tabular-nums"
      :class="{ invisible: !legendVisible }"
      :aria-hidden="!legendVisible"
    >
      <template v-if="legendVisible">
        <span>
          <span
            v-if="shownPrefix"
            class="text-base-content/50"
          >{{ shownPrefix }}</span>
          {{ shown.label }}
        </span>
        <span class="inline-flex items-center gap-1.5">
          <i class="bg-(--app-traffic-in) inline-block h-2 w-2 rounded-full" />
          {{ $t('trafficIn') }} {{ fmt(shown.down) }}
        </span>
        <span class="inline-flex items-center gap-1.5">
          <i class="bg-(--app-traffic-out) inline-block h-2 w-2 rounded-full" />
          {{ $t('trafficOut') }} {{ fmt(shown.up) }}
        </span>
      </template>
    </div>
  </div>
</template>

<script setup lang="ts">
import type { OpenboxTrafficHour } from '@/api/openbox'
import { cssColorToRgb, prettyBytesHelper } from '@/helper/utils'
import { font, theme } from '@/store/settings'
import { useElementSize } from '@vueuse/core'
import { LineChart } from 'echarts/charts'
import { GridComponent, MarkLineComponent, MarkPointComponent, TooltipComponent } from 'echarts/components'
import * as echarts from 'echarts/core'
import { CanvasRenderer } from 'echarts/renderers'
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'

echarts.use([LineChart, GridComponent, MarkLineComponent, MarkPointComponent, TooltipComponent, CanvasRenderer])

const props = defineProps<{
  hours: OpenboxTrafficHour[]
  upToHour?: number
  selectedHour?: number | null
}>()
const emit = defineEmits<{ select: [hour: number] }>()

const { t } = useI18n()
const chartEl = ref<HTMLElement>()
const probe = ref<HTMLElement>()
const selectedProbe = ref<HTMLElement>()
const { width } = useElementSize(chartEl)
let chart: echarts.ECharts | undefined
let drawnSig = ''

const fmt = (n: number) => prettyBytesHelper(Math.max(0, Math.round(n || 0)), { maximumFractionDigits: 1 })
const HOUR_LABELS = Array.from({ length: 24 }, (_, h) => `${String(h).padStart(2, '0')}:00`)

const drawn = computed(() => {
  const last = Math.min(23, Math.max(0, props.upToHour ?? 23))
  return props.hours.filter((h) => h.hour <= last)
})
const peakIndex = computed(() => {
  let best = drawn.value.length - 1
  let max = -1
  drawn.value.forEach((h, i) => {
    const total = h.up + h.down
    if (total >= max) {
      max = total
      best = i
    }
  })
  return best
})
const hoverIndex = ref<number | null>(null)
const selectedIndex = computed(() =>
  props.selectedHour === null || props.selectedHour === undefined ? -1 : drawn.value.findIndex((h) => h.hour === props.selectedHour),
)
const shown = computed(() => {
  const list = drawn.value
  const i = hoverIndex.value !== null && hoverIndex.value < list.length ? hoverIndex.value : peakIndex.value
  const h = list[i]
  if (!h) return { label: '', up: 0, down: 0, total: 0 }
  const hh = String(h.hour).padStart(2, '0')
  return { label: `${hh}:00–${hh}:59`, up: h.up, down: h.down, total: h.up + h.down }
})
const shownPrefix = computed(() => {
  if (hoverIndex.value !== null) return ''
  return shown.value.total > 0 ? t('trafficPeakHour') : ''
})
const legendVisible = computed(() => {
  if (hoverIndex.value !== null && hoverIndex.value < drawn.value.length) return true
  if (selectedIndex.value >= 0) return false
  return shown.value.total > 0
})

const colors = () => {
  const s = probe.value ? getComputedStyle(probe.value) : null
  const p = selectedProbe.value ? getComputedStyle(selectedProbe.value) : null
  return {
    inbound: cssColorToRgb(s?.backgroundColor || '') || '#22c55e',
    outbound: cssColorToRgb(s?.color || '') || '#3b82f6',
    inboundSelected: cssColorToRgb(p?.backgroundColor || '') || '#047857',
    outboundSelected: cssColorToRgb(p?.color || '') || '#1d4ed8',
    inboundRing: cssColorToRgb(p?.borderTopColor || '') || '#ffffff',
    outboundRing: cssColorToRgb(p?.borderBottomColor || '') || '#ffffff',
    text: cssColorToRgb(s?.getPropertyValue('--color-base-content') || '') || '#000',
    tooltipBg: cssColorToRgb(s?.borderTopColor || '') || 'rgba(255, 255, 255, 0.7)',
    fontFamily: s?.fontFamily || '',
  }
}

const render = (force = false) => {
  if (!chart) return
  const hours = drawn.value
  const sig = JSON.stringify(hours)
  if (!force && sig === drawnSig) return
  drawnSig = sig
  const c = colors()
  const peak = Math.max(0, ...hours.map((h) => Math.max(h.up, h.down)))
  const selected = selectedIndex.value >= 0 ? hours[selectedIndex.value] : undefined
  const markPoint = (key: 'down' | 'up', color: string, borderColor: string) =>
    selected
      ? {
          silent: true,
          symbol: 'circle',
          symbolSize: 10,
          animation: false,
          z: 6,
          label: { show: false },
          itemStyle: { color, borderColor, borderWidth: 2 },
          emphasis: { disabled: true },
          data: [{ coord: [selectedIndex.value, selected[key]] }],
        }
      : { data: [] }
  const series = (name: string, key: 'down' | 'up', color: string, selectedColor: string, ringColor: string) => ({
    name,
    type: 'line',
    smooth: true,
    showSymbol: hours.length < 2,
    symbolSize: 6,
    data: hours.map((h) => h[key]),
    lineStyle: { color, width: 2 },
    itemStyle: { color },
    areaStyle: { color, opacity: 0.18 },
    markPoint: markPoint(key, selectedColor, ringColor),
  })
  const markLine = selected
    ? {
        silent: true,
        symbol: ['none', 'none'],
        animation: false,
        lineStyle: { color: c.text, type: 'dashed', width: 1, opacity: 0.5 },
        label: { show: false },
        data: [{ xAxis: selectedIndex.value }],
      }
    : { data: [] }
  chart.setOption({
    animationDuration: 300,
    grid: { left: 56, right: 12, top: 12, bottom: 24 },
    tooltip: {
      trigger: 'axis',
      confine: true,
      backgroundColor: c.tooltipBg,
      borderColor: c.tooltipBg,
      padding: [4, 8],
      textStyle: { color: c.text, fontFamily: c.fontFamily },
      axisPointer: { type: 'line', lineStyle: { color: c.text, opacity: 0.35 } },
      formatter: (params: { axisValue: string; seriesName: string; value: number; marker: string }[]) => {
        const p = (Array.isArray(params) ? params : [params]).filter((x) => x && x.value !== null && x.value !== undefined)
        if (!p.length) return ''
        const title = p[0] ? `${p[0].axisValue}–${p[0].axisValue.slice(0, 2)}:59` : ''
        return [title, ...p.map((x) => `${x.marker}${x.seriesName} ${fmt(x.value)}`)].join('<br/>')
      },
    },
    xAxis: {
      type: 'category',
      data: HOUR_LABELS,
      boundaryGap: false,
      axisLine: { show: false },
      axisTick: { show: false },
      axisLabel: { color: c.text, fontFamily: c.fontFamily, interval: 2 },
    },
    yAxis: {
      type: 'value',
      min: 0,
      max: peak > 0 ? null : 1048576,
      axisLabel: { color: c.text, fontFamily: c.fontFamily, formatter: (v: number) => prettyBytesHelper(v) },
      splitLine: { lineStyle: { color: c.text, opacity: 0.08 } },
    },
    series: [
      { ...series(t('trafficIn'), 'down', c.inbound, c.inboundSelected, c.inboundRing), markLine },
      series(t('trafficOut'), 'up', c.outbound, c.outboundSelected, c.outboundRing),
    ],
  })
  if (hoverIndex.value !== null) {
    chart.dispatchAction({ type: 'showTip', seriesIndex: 0, dataIndex: hoverIndex.value })
  }
}

onMounted(() => {
  if (!chartEl.value) return
  chart = echarts.init(chartEl.value)
  chart.on('updateAxisPointer', (e: unknown) => {
    const ev = e as { dataIndex?: number; axesInfo?: { value: number }[] }
    const v = ev.axesInfo?.length ? ev.axesInfo[0].value : ev.dataIndex
    hoverIndex.value = typeof v === 'number' && v >= 0 && v < drawn.value.length ? v : null
  })
  chart.on('globalout', () => {
    hoverIndex.value = null
  })
  chart.getZr().on('click', (e: { offsetX: number; offsetY: number }) => {
    if (!chart || !chart.containPixel('grid', [e.offsetX, e.offsetY])) return
    const [x] = chart.convertFromPixel({ seriesIndex: 0 }, [e.offsetX, e.offsetY])
    const i = Math.round(x)
    if (i >= 0 && i < drawn.value.length) emit('select', drawn.value[i].hour)
  })
  render()
})
onUnmounted(() => {
  chart?.dispose()
  chart = undefined
})
watch(drawn, () => render())
watch(() => props.selectedHour, () => render(true))
watch([theme, font], () => render(true), { flush: 'post' })
watch(width, () => chart?.resize())
</script>
