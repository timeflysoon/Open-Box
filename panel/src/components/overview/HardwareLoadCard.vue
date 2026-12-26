<template>
  <!-- 硬件负载:一张大卡,四张实时图(CPU 总负载 / 空余内存 / 已用内存 / Open-Box 常驻内存)。
       多核时 CPU 卡片整行可点,展开后下面多一排每核负载;
       v0.1.523 起 Open-Box 卡片也可点,展开面板 / 内核 / 桥接三条常驻内存曲线。 -->
  <section class="card w-full">
    <div class="card-body app-card-gap @container">
      <h2 class="text-base font-semibold">{{ $t('hardwareLoad') }}</h2>
      <div class="app-card-gap grid grid-cols-2 @[800px]:grid-cols-4">
        <div
          v-for="{ metric: item, detail } in cards"
          :key="item.label"
          class="app-overview-chart-card bg-base-100 border-base-300/60 app-card-inset flex flex-col rounded-xl border"
        >
          <button
            v-if="detail"
            type="button"
            class="rounded-field flex w-full flex-wrap items-center justify-between gap-x-1.5 text-left focus-visible:outline-2 focus-visible:outline-offset-2 enabled:cursor-pointer @max-[334px]:flex-col"
            :aria-expanded="detail.expanded"
            :aria-controls="detail.id"
            :data-cpu-expand="detail.kind === 'cpu' ? '' : undefined"
            :data-openbox-expand="detail.kind === 'memory' ? '' : undefined"
            @click="detail.expanded = !detail.expanded"
          >
            <span class="text-base-content/60 inline-flex min-w-0 items-center gap-1 text-xs">
              {{ item.label }}
              <component
                :is="detail.expanded ? ChevronUpIcon : ChevronDownIcon"
                aria-hidden="true"
                class="size-3 shrink-0"
              />
            </span>
            <span
              class="shrink-0 text-right text-lg font-bold whitespace-nowrap tabular-nums lg:text-xl"
              :class="item.currentColor"
            >
              <ValueUnit
                :text="item.current"
                unit-class="text-xs"
              />
            </span>
          </button>
          <div
            v-else
            class="flex flex-wrap items-center justify-between gap-x-1.5 @max-[334px]:flex-col"
          >
            <div class="text-base-content/60 text-xs">{{ item.label }}</div>
            <div
              class="shrink-0 text-right text-lg font-bold whitespace-nowrap tabular-nums lg:text-xl"
              :class="item.currentColor"
            >
              <ValueUnit
                :text="item.current"
                unit-class="text-xs"
              />
            </div>
          </div>
          <div class="app-overview-chart-plot mt-[var(--app-card-space)]">
            <BasicCharts
              :data="item.series"
              :value-thresholds="item.thresholds"
              :min="item.scale"
              :label-formatter="item.axis"
              :tool-tip-formatter="item.tooltip"
              :legend="false"
              :pausable="false"
            />
          </div>
        </div>
      </div>
      <ExpandTransition>
        <div
          v-if="coresOpen || memoryOpen"
          class="app-card-gap border-base-300/60 grid grid-cols-2 border-t pt-[var(--app-card-space)] @[480px]:grid-cols-4 @[800px]:grid-cols-8"
        >
          <div
            v-for="row in openRows"
            :id="row.id"
            :key="row.id"
            :class="
              row.kind === 'cpu'
                ? 'contents'
                : 'app-card-gap col-span-full grid grid-cols-2 @[420px]:grid-cols-3 @[552px]:col-start-2 @[800px]:col-start-5 @[1120px]:col-start-6'
            "
            :data-cpu-cores="row.kind === 'cpu' ? '' : undefined"
            :data-openbox-memory-breakdown="row.kind === 'memory' ? '' : undefined"
          >
            <div
              v-for="core in row.items"
              :key="core.id"
              class="app-overview-chart-card-compact bg-base-100 border-base-300/60 app-card-inset flex flex-col rounded-xl border"
              :aria-label="core.label"
            >
              <div class="flex items-center justify-between gap-1">
                <div class="text-base-content/60 min-w-0 truncate text-[11px] leading-4">
                  {{ core.shortLabel }}
                </div>
                <div
                  class="shrink-0 text-right text-[13px] leading-4 font-bold whitespace-nowrap tabular-nums"
                  :class="core.currentColor"
                >
                  <ValueUnit
                    :text="core.current"
                    unit-class="text-[10px]"
                  />
                </div>
              </div>
              <div class="app-overview-chart-plot mt-1.5">
                <BasicCharts
                  :data="core.series"
                  :value-thresholds="core.thresholds"
                  :min="core.scale"
                  :label-formatter="core.axis"
                  :tool-tip-formatter="core.tooltip"
                  :legend="false"
                  :pausable="false"
                  compact
                />
              </div>
            </div>
          </div>
        </div>
      </ExpandTransition>
    </div>
  </section>
</template>

<script setup lang="ts">
import type { SystemResources } from '@/api/openbox'
import ExpandTransition from '@/components/common/ExpandTransition.vue'
import BasicCharts from '@/components/overview/BasicCharts.vue'
import {
  cpuCores,
  cpuLoadClass,
  hasMultipleCores,
  systemResources,
  systemResourcesHistory,
  useSystemResources,
} from '@/composables/systemResources'
import { prettyBytesHelper } from '@/helper/utils'
import { cpuLoadThresholds } from '@/store/settings'
import { ChevronDownIcon, ChevronUpIcon } from '@heroicons/vue/24/outline'
import dayjs from 'dayjs'
import { computed, reactive, useId } from 'vue'
import { useI18n } from 'vue-i18n'
import ValueUnit from './ValueUnit.vue'

useSystemResources()

const { t } = useI18n()
const cpuDetail = reactive({ id: useId(), kind: 'cpu' as const, expanded: false })
const memoryDetail = reactive({ id: useId(), kind: 'memory' as const, expanded: false })

type Tone = 'cpu' | 'warning' | 'info' | undefined

const percent = (value: number) => `${value.toFixed(1)}%`
const bytes = (value: number) => prettyBytesHelper(value, { binary: true })
const memoryAxis = (value: number) =>
  prettyBytesHelper(value, { binary: true, maximumFractionDigits: 0 })

// 一张图:当前值 + 历史曲线;pick 从快照里取这一项的值,取不到(没这个字段)就跳过那个点
const makeCard = (
  label: string,
  pick: (snapshot: SystemResources) => number | null | undefined,
  format: (value: number) => string,
  axis: (value: number) => string,
  scale: number,
  tone?: Tone,
) => {
  const snapshot = systemResources.value
  const current = snapshot ? pick(snapshot) : undefined
  const data = systemResourcesHistory.value.flatMap(({ at, snapshot: item }) => {
    const value = pick(item)
    return value == null ? [] : [{ name: at, value }]
  })
  return {
    label,
    current: current == null ? '—' : format(current),
    currentColor: tone === 'cpu' ? cpuLoadClass(current) : undefined,
    thresholds: tone === 'cpu' ? cpuLoadThresholds.value : undefined,
    scale,
    axis,
    series: [
      {
        name: label,
        data,
        tone: tone === 'cpu' ? undefined : tone,
        solidStroke: tone === 'warning' || tone === 'info',
      },
    ],
    tooltip: (params: ToolTipParams[]) =>
      params
        .map(({ data: item }) => `${dayjs(item.name).format('HH:mm:ss')} · ${format(item.value)}`)
        .join('<br>'),
  }
}

const cpuCard = (label: string, pick: (snapshot: SystemResources) => number | null | undefined) =>
  makeCard(label, pick, percent, (value) => `${value}%`, 100, 'cpu')

const memoryBreakdown = [
  { id: 'openboxPanel', label: 'systemMemoryOpenboxPanel' },
  { id: 'openboxKernel', label: 'systemMemoryOpenboxKernel' },
  { id: 'openboxBridge', label: 'systemMemoryOpenboxBridge' },
] as const

const hasMemoryBreakdown = computed(() =>
  memoryBreakdown.some(({ id }) => systemResources.value?.memory?.[id] != null),
)
const coresOpen = computed(() => cpuDetail.expanded && hasMultipleCores.value)
const memoryOpen = computed(() => memoryDetail.expanded && hasMemoryBreakdown.value)

const cards = computed(() => {
  const total = systemResources.value?.memory?.total ?? 0
  return [
    {
      metric: cpuCard(t('systemCpuTotal'), (snapshot) => snapshot.cpu.usage),
      detail: hasMultipleCores.value ? cpuDetail : null,
    },
    {
      metric: makeCard(
        t('systemMemoryRemaining'),
        (snapshot) => snapshot.memory?.available,
        bytes,
        memoryAxis,
        total,
      ),
      detail: null,
    },
    {
      metric: makeCard(
        t('systemMemoryUsedFull'),
        (snapshot) => snapshot.memory?.used,
        bytes,
        memoryAxis,
        total,
        'warning',
      ),
      detail: null,
    },
    {
      metric: makeCard(
        t('systemMemoryOpenbox'),
        (snapshot) => snapshot.memory?.openbox,
        bytes,
        memoryAxis,
        total,
        'info',
      ),
      detail: hasMemoryBreakdown.value ? memoryDetail : null,
    },
  ]
})

const coreCards = computed(() =>
  cpuCores.value.map(({ id }) => ({
    id,
    shortLabel: id.toUpperCase(),
    ...cpuCard(
      t('systemCpuCoreLoad', { core: id.toUpperCase() }),
      (snapshot) => snapshot.cpu.cores.find((core) => core.id === id)?.usage,
    ),
  })),
)

const memoryCards = computed(() => {
  const maxOpenbox = systemResourcesHistory.value.reduce(
    (max, { snapshot }) => Math.max(max, snapshot.memory?.openbox ?? 0),
    systemResources.value?.memory?.openbox ?? 0,
  )
  return memoryBreakdown.map(({ id, label }) => ({
    id,
    shortLabel: t(label),
    ...makeCard(
      t(label),
      (snapshot) => snapshot.memory?.[id],
      bytes,
      memoryAxis,
      maxOpenbox,
      'info',
    ),
  }))
})

const openRows = computed(() => [
  ...(coresOpen.value ? [{ id: cpuDetail.id, kind: 'cpu' as const, items: coreCards.value }] : []),
  ...(memoryOpen.value
    ? [{ id: memoryDetail.id, kind: 'memory' as const, items: memoryCards.value }]
    : []),
])
</script>
