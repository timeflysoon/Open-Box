<template>
  <!-- 网络状态:一张大卡,从上到下是站点延迟小卡、六项汇总、四张实时图(连接数 / 活跃终端 / 进站速率 / 出站速率) -->
  <div class="card w-full">
    <div class="card-body app-card-gap @container">
      <div class="flex flex-wrap items-center justify-between gap-2">
        <div class="flex flex-wrap items-center gap-2">
          <h2 class="text-base font-semibold">{{ $t('overviewCardTitle') }}</h2>
          <label
            class="text-base-content/70 flex cursor-pointer items-center gap-1.5 text-xs font-normal"
            v-tip="$t('siteLatencyAutoTestHint')"
          >
            <span>{{ $t('siteLatencyAutoTest') }}</span>
            <input
              v-model="autoSiteLatencyTest"
              type="checkbox"
              class="toggle toggle-xs toggle-primary"
            />
          </label>
        </div>
        <button
          type="button"
          class="btn btn-ghost btn-square btn-sm shrink-0"
          :disabled="siteLatencyLoading"
          :aria-label="$t('siteLatencyTestAll')"
          v-tip="$t('siteLatencyTestAll')"
          @click="() => runSiteLatencyTest()"
        >
          <span
            v-if="siteLatencyLoading"
            class="loading loading-spinner loading-xs"
          />
          <BoltIcon class="h-4 w-4" />
        </button>
      </div>
      <SiteLatencyTiles />
      <StatisticsStats type="overview" />
      <!-- 四张实时图:每张是一张小卡,标题在左上、暂停键在右上;图本身不画图例、不带自己的暂停键
           (和上游 v0.1.500 一样,绘图区高度由卡片最小高度撑出来) -->
      <div class="app-card-gap grid grid-cols-2 @[800px]:grid-cols-4">
        <div
          v-for="card in chartCards"
          :key="card.key"
          class="app-overview-chart-card bg-base-100 border-base-300/60 app-card-inset flex flex-col rounded-xl border"
        >
          <div class="text-base-content/60 flex items-center justify-between text-xs">
            <span>{{ card.title }}</span>
            <button
              type="button"
              class="btn btn-ghost btn-square btn-xs -my-1 -mr-1"
              :aria-label="$t(chartPaused[card.key] ? 'chartResume' : 'chartPause')"
              v-tip="$t(chartPaused[card.key] ? 'chartResume' : 'chartPause')"
              @click="chartPaused[card.key] = !chartPaused[card.key]"
            >
              <component
                :is="chartPaused[card.key] ? PlayCircleIcon : PauseCircleIcon"
                class="h-4 w-4"
              />
            </button>
          </div>
          <div class="app-overview-chart-plot mt-[var(--app-card-space)]">
            <BasicCharts
              :data="card.data"
              :tone="card.tone"
              :label-formatter="card.label"
              :tool-tip-formatter="card.tip"
              :min="card.min"
              :legend="false"
              :pausable="false"
              :paused="chartPaused[card.key]"
            />
          </div>
        </div>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import BasicCharts from '@/components/overview/BasicCharts.vue'
import SiteLatencyTiles from '@/components/overview/SiteLatencyTiles.vue'
import StatisticsStats from '@/components/overview/StatisticsStats.vue'
import { systemResourcesHistory, useSystemResources } from '@/composables/systemResources'
import { autoSiteLatencyTest, runSiteLatencyTest, siteLatencyLoading } from '@/composables/siteLatency'
import { getToolTipForParams } from '@/helper'
import { prettyBytesHelper } from '@/helper/utils'
import {
  connectionsHistory,
  downloadSpeedHistory,
  timeSaved,
  uploadSpeedHistory,
} from '@/store/overview'
import { BoltIcon, PauseCircleIcon, PlayCircleIcon } from '@heroicons/vue/24/outline'
import dayjs from 'dayjs'
import { computed, reactive } from 'vue'
import { useI18n } from 'vue-i18n'

const { t } = useI18n()

useSystemResources()

const dlData = computed(() => [{ name: t('dlSpeed'), data: downloadSpeedHistory.value }])
const ulData = computed(() => [{ name: t('ulSpeed'), data: uploadSpeedHistory.value }])
const connectionsData = computed(() => [{ name: t('statConnections'), data: connectionsHistory.value }])
// 活跃终端的曲线取自系统资源快照的历史,没带这个字段的采样点跳过
const devicesData = computed(() => [
  {
    name: t('statActiveTerminals'),
    data: systemResourcesHistory.value.flatMap(({ at, snapshot }) =>
      snapshot.activeTerminals == null ? [] : [{ name: at, value: snapshot.activeTerminals }],
    ),
  },
])

// 四张图各自的暂停状态(键 = 卡片 key)
const chartPaused = reactive<Record<string, boolean>>({})

const speedLabel = (value: number) =>
  `${prettyBytesHelper(value, { maximumFractionDigits: 0, binary: false })}/s`
const speedTip = (value: ToolTipParams[]) =>
  value.map((item) => getToolTipForParams(item, { binary: false, suffix: '/s' })).join('')

const connectionsLabel = (value: number) => `       ${value}`
const connectionsTip = (value: ToolTipParams[]) =>
  value
    .map((item) => {
      // fake data
      if (item.data.name < timeSaved + 1) {
        return
      }
      return `
    <div class="flex items-center my-2 gap-1">
      <div class="w-4 h-4 rounded-full" style="background-color: ${item.color}"></div>
      ${item.seriesName}
      (${dayjs(item.data.name).format('HH:mm:ss')}): ${item.data.value}
    </div>`
    })
    .join('\n')

// 四张卡的数据:连接数 / 活跃终端 / 进站速率 / 出站速率
const chartCards = computed(() => [
  {
    key: 'connections',
    title: t('statConnections'),
    tone: 'primary' as const,
    data: connectionsData.value,
    label: connectionsLabel,
    tip: connectionsTip,
    min: 100,
  },
  {
    key: 'devices',
    title: t('statActiveTerminals'),
    tone: 'primary' as const,
    data: devicesData.value,
    label: connectionsLabel,
    tip: connectionsTip,
    min: 4,
  },
  {
    key: 'download',
    title: t('dlSpeed'),
    tone: 'primary' as const,
    data: dlData.value,
    label: speedLabel,
    tip: speedTip,
    min: 60 * 1000,
  },
  {
    key: 'upload',
    title: t('ulSpeed'),
    tone: 'info' as const,
    data: ulData.value,
    label: speedLabel,
    tip: speedTip,
    min: 60 * 1000,
  },
])
</script>
