<template>
  <!-- 延迟标签悬停浮层(对齐上游 v0.1.511):六个页签(延时 / 带宽 / 评分 / 解锁 / 节点 / 风险),
       评分页签读节点评分历史(最多 10 条),第一次点开才拉,之后随节点评分更新而刷新。 -->
  <div :class="['app-card-gap flex max-w-[calc(100dvw-var(--app-card-space)*4)] flex-col', widthClass]">
    <div class="flex min-w-0 items-center justify-between gap-2">
      <div class="flex min-w-0 items-center gap-2">
        <span
          class="min-w-0 truncate text-sm font-semibold"
          data-node-tip-title
        >{{ $t(currentTitle) }}</span>
        <button
          type="button"
          class="btn btn-ghost btn-circle btn-xs shrink-0"
          :disabled="refreshing || (!testable && (tab === 'bandwidth' || tab === 'latency' || tab === 'score'))"
          :aria-label="`${$t(currentTitle)} · ${$t('refresh')}`"
          :aria-busy="refreshing || undefined"
          :data-node-tip-action="tab"
          @click.stop="refresh"
        >
          <span
            v-if="refreshing"
            class="loading loading-spinner loading-xs"
          ></span>
          <component
            :is="tab === 'latency' ? BoltIcon : tab === 'bandwidth' ? ChartBarIcon : tab === 'score' ? ScoreRefreshIcon : ArrowPathIcon"
            v-else
            class="h-4 w-4"
          />
        </button>
      </div>
      <div class="flex shrink-0 items-center gap-2">
        <span
          class="flex items-center text-xs whitespace-nowrap tabular-nums"
          data-node-tip-score
        >
          <span class="text-base-content/60">{{ $t('nodeScoreTipLabel') }}</span>
          <span :class="['font-semibold', headerScoreClass]">{{ headerScoreText }}</span>
        </span>
        <button
          type="button"
          class="btn btn-ghost btn-circle btn-xs"
          :aria-label="$t('close')"
          @click.stop="emit('close')"
        >
          <XMarkIcon class="h-4 w-4" />
        </button>
      </div>
    </div>
    <!-- 点圆点弹出来时没有别的地方写着是哪个节点,标题下面多一行节点名与带宽实测 -->
    <div
      v-if="showName"
      class="flex min-w-0 items-center justify-between gap-2 text-xs"
    >
      <span class="truncate">{{ name }}</span>
      <span class="text-base-content/60 flex shrink-0 items-center gap-1">
        <ChartBarIcon
          class="size-3"
          :aria-label="$t('nodeTipBandwidth')"
        />
        <template v-if="measurement?.mbps != null && !measurement.failed && !measurement.error">{{ Math.round(measurement.mbps) }} Mbps</template>
      </span>
    </div>
    <div
      v-tab-content="tab"
      class="h-[16.5rem] max-h-[60dvh] w-full overflow-hidden"
    >
      <!-- 测速延时:时间线由 LatencyTag 拼好 DOM 传进来,刷新时重拼 -->
      <div
        v-show="tab === 'latency'"
        ref="historyHost"
        class="flex h-full items-start justify-center"
      >
        <span
          v-if="!hasHistory"
          class="self-center opacity-60"
        >
          {{ $t('noData') }}
        </span>
      </div>
      <!-- 节点信息 / 风险评估 -->
      <div
        v-show="tab === 'info' || tab === 'risk'"
        class="h-full"
      >
        <NodeInfoPanel
          v-if="infoOpened"
          ref="infoPanel"
          class="h-full"
          :name="name"
          :udp="udp"
          :risk-only="tab === 'risk'"
        />
      </div>
      <!-- 带宽实测时间线(最多 10 条,新的在下) -->
      <div
        v-show="tab === 'bandwidth'"
        class="flex h-full items-start justify-center"
      >
        <div
          v-if="bandwidthRawRows.length"
          data-node-detection-history="bandwidth"
          class="mx-auto grid h-full w-fit max-w-full grid-cols-[auto_1rem_auto] grid-rows-[repeat(10,minmax(0,1fr))] items-stretch gap-x-2 pt-3 pb-1"
        >
          <template
            v-for="(item, i) in bandwidthRows"
            :key="item?.at ?? `empty-${i}`"
          >
            <div class="flex flex-col items-end justify-center">
              <span
                class="text-xs leading-tight tabular-nums"
                :class="!item && 'text-base-content/30'"
              >{{ item ? dayjs(item.at).format('YYYY-MM-DD HH:mm:ss') : '—' }}</span>
            </div>
            <div class="relative flex min-h-6 items-center justify-center">
              <span
                class="absolute bottom-0 left-1/2 w-px -translate-x-1/2"
                :style="{ background: 'color-mix(in srgb, currentColor 45%, transparent)', top: i === 0 ? '-0.3rem' : '0' }"
              ></span>
              <span
                v-if="i === 0"
                class="absolute left-1/2 -translate-x-1/2 border-x-[4px] border-b-[7px] border-x-transparent"
                style="top: -0.45rem; border-bottom-color: color-mix(in srgb, currentColor 55%, transparent)"
              ></span>
              <span
                class="relative z-10 h-2.5 w-2.5 rounded-full"
                style="background-color: var(--color-base-100)"
              >
                <span
                  class="block h-full w-full rounded-full"
                  :class="bandwidthDotClass(item)"
                ></span>
              </span>
            </div>
            <span
              class="flex min-w-0 items-center gap-2 text-xs tabular-nums"
              :class="item ? (bandwidthFailed(item) ? 'text-high-latency' : getColorForBandwidth(item.mbps)) : 'text-base-content/30'"
            >
              <span
                class="flex h-[6px] w-12 shrink-0 items-center"
                data-detection-value-bar="bandwidth"
                :data-detection-slot="item ? 'filled' : 'empty'"
                aria-hidden="true"
              >
                <span
                  class="detection-bar h-full"
                  :class="item ? (bandwidthFailed(item) ? 'bg-high-latency' : getBgColorForBandwidth(item.mbps)) : 'bg-base-content/10'"
                  :style="{ width: bandwidthBarWidth(item) }"
                ></span>
              </span>
              <span class="min-w-0 wrap-break-word">{{ item ? (item.failed ? $t('qualityState_down') : `${Math.round(item.mbps)} Mbps`) : '— Mbps' }}</span>
            </span>
          </template>
        </div>
        <div
          v-else
          class="text-base-content/60 flex items-center gap-2 self-center"
        >
          <ChartBarIcon
            class="size-4"
            aria-hidden="true"
          />
          {{ $t('noData') }}
        </div>
      </div>
      <!-- 节点评分历史(最多 10 条) -->
      <div
        v-show="tab === 'score'"
        class="flex h-full items-start justify-center"
      >
        <span
          v-if="scoreLoading && !scoreLoaded"
          class="loading loading-spinner loading-sm self-center"
        ></span>
        <div
          v-else-if="scoreRawRows.length"
          data-node-detection-history="score"
          class="mx-auto grid h-full w-fit max-w-full grid-cols-[auto_1rem_auto] grid-rows-[repeat(10,minmax(0,1fr))] items-stretch gap-x-2 pt-3 pb-1"
        >
          <template
            v-for="(item, i) in scoreRows"
            :key="item?.at ?? `empty-score-${i}`"
          >
            <div class="flex flex-col items-end justify-center">
              <span
                class="text-xs leading-tight tabular-nums"
                :class="!item && 'text-base-content/30'"
              >{{ item ? dayjs(item.at).format('YYYY-MM-DD HH:mm:ss') : '—' }}</span>
            </div>
            <div class="relative flex min-h-6 items-center justify-center">
              <span
                class="absolute bottom-0 left-1/2 w-px -translate-x-1/2"
                :style="{ background: 'color-mix(in srgb, currentColor 45%, transparent)', top: i === 0 ? '-0.3rem' : '0' }"
              ></span>
              <span
                v-if="i === 0"
                class="absolute left-1/2 -translate-x-1/2 border-x-[4px] border-b-[7px] border-x-transparent"
                style="top: -0.45rem; border-bottom-color: color-mix(in srgb, currentColor 55%, transparent)"
              ></span>
              <span
                class="relative z-10 h-2.5 w-2.5 rounded-full"
                style="background-color: var(--color-base-100)"
              >
                <span
                  class="block h-full w-full rounded-full"
                  :class="scoreDotClass(item)"
                ></span>
              </span>
            </div>
            <span
              class="flex min-w-0 items-center gap-2 text-xs tabular-nums"
              :class="item ? (scorePointFailed(item) ? 'text-high-latency' : getColorForNodeScore(item.score)) : 'text-base-content/30'"
            >
              <span
                class="flex h-[6px] w-12 shrink-0 items-center"
                data-detection-value-bar="score"
                :data-detection-slot="item ? 'filled' : 'empty'"
                aria-hidden="true"
              >
                <span
                  class="detection-bar h-full"
                  :class="item ? (scorePointFailed(item) ? 'bg-high-latency' : getBgColorForNodeScore(item.score)) : 'bg-base-content/10'"
                  :style="{ width: scoreBarWidth(item) }"
                ></span>
              </span>
              <span class="min-w-0 wrap-break-word">{{ item ? (item.failed ? $t('qualityState_down') : `${Math.round(item.score ?? 0)}${$t('nodeTipScoreUnit')}`) : `—${$t('nodeTipScoreUnit')}` }}</span>
            </span>
          </template>
        </div>
        <div
          v-else
          class="text-base-content/60 flex items-center gap-2 self-center"
        >
          <ScoreRefreshIcon
            class="size-4"
            aria-hidden="true"
          />
          {{ $t('noData') }}
        </div>
      </div>
      <!-- 解锁检测 -->
      <div
        v-show="tab === 'unlock'"
        class="h-full"
      >
        <NodeUnlockPanel
          v-if="unlockOpened"
          ref="unlockPanel"
          class="h-full"
          :name="name"
        />
      </div>
    </div>
    <div
      role="tablist"
      v-segmented
      class="node-tip-tabs tabs-box tabs tabs-xs flex-nowrap"
    >
      <button
        v-for="item in allTabs"
        :key="item.key"
        type="button"
        role="tab"
        :aria-selected="tab === item.key"
        :data-node-tip-tab="item.key"
        class="tab min-w-0! flex-auto cursor-pointer px-1! whitespace-nowrap"
        :class="tab === item.key && 'tab-active'"
        @click="select(item.key)"
      >
        {{ $t(item.label) }}
      </button>
    </div>
  </div>
</template>

<script setup lang="ts">
import {
  fetchNodeQualityScoreHistory,
  type OpenboxBandwidthSample,
  type OpenboxNodeScorePoint,
} from '@/api/openbox'
import NodeInfoPanel from '@/components/proxies/NodeInfoPanel.vue'
import NodeUnlockPanel from '@/components/proxies/NodeUnlockPanel.vue'
import ScoreRefreshIcon from '@/components/proxies/ScoreRefreshIcon.vue'
import { getBgColorForBandwidth, getBgColorForNodeScore, getColorForBandwidth, getColorForNodeScore } from '@/helper'
import { showNotification } from '@/helper/notification'
import { testNodeBandwidth, useBandwidth } from '@/store/bandwidth'
import { latencyHistoryVersion } from '@/store/latencyHistory'
import { loadNodeScores, nodeScore as sharedNodeScore, refreshNodeScore, scoreRefreshing, useNodeScores } from '@/store/nodeScore'
import { failoverGroupByTag } from '@/store/openboxFailover'
import { getEffectiveTestUrl, getLatencyByName, proxyLatencyTest } from '@/store/proxies'
import { ArrowPathIcon, BoltIcon, ChartBarIcon, XMarkIcon } from '@heroicons/vue/24/outline'
import dayjs from 'dayjs'
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'

const props = defineProps<{
  name: string
  udp?: boolean
  initialTab?: 'latency' | 'bandwidth' | 'score' | 'unlock' | 'info' | 'risk'
  testable?: boolean
  // 原来的时间线(LatencyTag 里用 DOM 拼好的),没有历史就是 null
  history?: HTMLElement | null
  groupName?: string
  // 重测延迟以后重新拼一份时间线
  makeHistory?: () => HTMLElement
  showName?: boolean
}>()
const emit = defineEmits<{ close: [] }>()
const { t, locale } = useI18n()

// 与上游一致:浮层打开期间订阅共享评分轮询
useNodeScores()

// 各页签等大:中文窄一点,英文标签长要宽一点
const widthClass = computed(() => (locale.value.startsWith('zh') ? 'w-80' : 'w-84'))
const { bandwidthMeasurements, bandwidthPendingNodes } = useBandwidth()
const measurement = computed(() => bandwidthMeasurements.value[props.name])

const sharedScore = computed(() => sharedNodeScore(props.name))
const roundedScore = computed(() =>
  sharedScore.value?.score != null && Number.isFinite(sharedScore.value.score)
    ? Math.round(sharedScore.value.score)
    : null,
)
const headerScoreText = computed(() => (roundedScore.value !== null ? String(roundedScore.value) : '—'))
const headerScoreClass = computed(() =>
  sharedScore.value?.state === 'down' && !sharedScore.value?.stale && roundedScore.value === null
    ? 'text-high-latency'
    : getColorForNodeScore(roundedScore.value, sharedScore.value?.stale === true),
)

// 上游 v0.1.511 的顺序与写法:title 是标题栏上的字,label 是页签上的字(短)
const allTabs = [
  { key: 'latency', title: 'nodeTipLatency', label: 'nodeTipTabLatency' },
  { key: 'bandwidth', title: 'nodeTipBandwidth', label: 'nodeTipTabBandwidth' },
  { key: 'score', title: 'nodeTipScore', label: 'nodeTipTabScore' },
  { key: 'unlock', title: 'nodeTipUnlock', label: 'nodeTipTabUnlock' },
  { key: 'info', title: 'nodeInfo', label: 'nodeTipTabInfo' },
  { key: 'risk', title: 'nodeRiskAssessment', label: 'nodeTipTabRisk' },
] as const
type TabKey = (typeof allTabs)[number]['key']
const initialTab: TabKey = (['latency', 'bandwidth', 'score', 'unlock', 'info', 'risk'] as TabKey[]).includes(props.initialTab as TabKey)
  ? (props.initialTab as TabKey)
  : 'latency'
const tab = ref<TabKey>(initialTab)
const infoOpened = ref(initialTab === 'info' || initialTab === 'risk')
const unlockOpened = ref(initialTab === 'unlock')
const historyHost = ref<HTMLElement>()
const infoPanel = ref<InstanceType<typeof NodeInfoPanel>>()
const unlockPanel = ref<InstanceType<typeof NodeUnlockPanel>>()
const hasHistory = ref(!!props.history)
const latencyBusy = ref(false)
const currentTitle = computed(() => allTabs.find((item) => item.key === tab.value)?.title ?? 'nodeTipLatency')

// ===== 带宽历史(最多 10 条,新的在后;不足的槽留在最上面) =====
const bandwidthFailed = (item: OpenboxBandwidthSample) =>
  !!item.failed || item.mbps == null || !Number.isFinite(item.mbps) || item.mbps <= 0
const bandwidthRawRows = computed(() => (measurement.value?.history || []).slice(-10).reverse())
const bandwidthRows = computed<(OpenboxBandwidthSample | null)[]>(() => [
  ...Array(Math.max(0, 10 - bandwidthRawRows.value.length)).fill(null),
  ...bandwidthRawRows.value,
])
const maxMbps = computed(() =>
  Math.max(1, ...bandwidthRawRows.value.filter((row) => !bandwidthFailed(row)).map((row) => row.mbps)),
)
const bandwidthDotClass = (item: OpenboxBandwidthSample | null) =>
  !item ? 'bg-base-content/10' : bandwidthFailed(item) ? 'bg-high-latency' : getBgColorForBandwidth(item.mbps)
// 511 的进度条宽度直接算 px:最长 48px(整条 w-12),最短 3px(失败 2px)
const bandwidthBarWidth = (item: OpenboxBandwidthSample | null) => {
  if (!item) return '100%'
  if (bandwidthFailed(item)) return '2px'
  const max = maxMbps.value
  if (!Number.isFinite(max) || max <= 0) return '2px'
  const ratio = Math.min(1, Math.max(0, item.mbps / max))
  return `${Number(Math.max(3, 2 + ratio * (48 - 2)).toFixed(2))}px`
}

// ===== 节点评分历史(511 的 /node-quality/scores/history) =====
const scoreRawRows = ref<OpenboxNodeScorePoint[]>([])
const scoreRowsRaw = computed(() => scoreRawRows.value.slice(-10).reverse())
const scoreRows = computed<(OpenboxNodeScorePoint | null)[]>(() => [
  ...Array(Math.max(0, 10 - scoreRowsRaw.value.length)).fill(null),
  ...scoreRowsRaw.value,
])
const scoreLoading = ref(false)
const scoreLoaded = ref(false)
let scoreSeq = 0
let scoreAbort: AbortController | undefined
let disposed = false
const loadScoreHistory = async () => {
  const seq = ++scoreSeq
  scoreAbort?.abort()
  scoreAbort = new AbortController()
  scoreLoading.value = true
  try {
    const res = await fetchNodeQualityScoreHistory(props.name, 10, scoreAbort.signal)
    if (disposed || seq !== scoreSeq) return
    scoreRawRows.value = Array.isArray(res?.history) ? res.history : []
    scoreLoaded.value = true
  } catch {
    if (disposed || seq !== scoreSeq || scoreAbort.signal.aborted) return
    scoreLoaded.value = true
  } finally {
    if (!disposed && seq === scoreSeq) scoreLoading.value = false
  }
}
const scorePointFailed = (item: OpenboxNodeScorePoint | null) =>
  !!item && (!!item.failed || item.score == null || !Number.isFinite(item.score) || item.score <= 0)
const scoreDotClass = (item: OpenboxNodeScorePoint | null) =>
  !item ? 'bg-base-content/10' : scorePointFailed(item) ? 'bg-high-latency' : getBgColorForNodeScore(item.score)
const scoreBarWidth = (item: OpenboxNodeScorePoint | null) => {
  if (!item) return '100%'
  if (scorePointFailed(item)) return '2px'
  const score = Math.min(100, item.score as number)
  return `${Number(Math.max(3, 2 + (score / 100) * (48 - 2)).toFixed(2))}px`
}
// 共享评分表 / 带宽状态变化时,评分页签已打开且已加载过就重拉历史
watch(
  () => [sharedScore.value?.score, sharedScore.value?.state, measurement.value?.at],
  () => {
    if (tab.value === 'score' && scoreLoaded.value && !scoreLoading.value) void loadScoreHistory()
  },
)

const scoreBusy = computed(
  () =>
    !!(
      scoreRefreshing.value[props.name] ||
      measurement.value?.pending ||
      bandwidthPendingNodes.value[props.name] ||
      scoreLoading.value
    ),
)
const refreshing = computed(() => {
  if (tab.value === 'latency') return latencyBusy.value
  if (tab.value === 'bandwidth') return !!(measurement.value?.pending || bandwidthPendingNodes.value[props.name])
  if (tab.value === 'score') return scoreBusy.value
  if (tab.value === 'unlock') return !!unlockPanel.value?.loading
  return !!infoPanel.value?.loading
})
// 521:历史版本/当前延迟/故障转移组最近一轮变化时,浮层里的时间线跟着重建,
// 不用关掉重开或再点一次刷新。
const rebuildHistory = () => {
  if (!props.makeHistory || !historyHost.value) return
  historyHost.value.replaceChildren(props.makeHistory())
  hasHistory.value = true
}
watch(
  () => [
    latencyHistoryVersion.value,
    getLatencyByName(props.name, props.groupName),
    props.groupName ? failoverGroupByTag.value.get(props.groupName)?.lastRoundAt : undefined,
  ],
  rebuildHistory,
)

const refresh = async () => {
  if (refreshing.value) return
  if (tab.value === 'bandwidth') {
    await testNodeBandwidth(props.name)
    if (scoreLoaded.value) void loadScoreHistory()
    return
  }
  if (tab.value === 'score') {
    await refreshNodeScore(props.name, props.groupName)
    rebuildHistory()
    await loadScoreHistory()
    return
  }
  if (tab.value === 'unlock') return unlockPanel.value?.refresh()
  if (tab.value === 'info' || tab.value === 'risk') return infoPanel.value?.refresh()
  latencyBusy.value = true
  try {
    await proxyLatencyTest(props.name, getEffectiveTestUrl(props.name, props.groupName), props.groupName)
    rebuildHistory()
    await loadNodeScores(true)
    if (scoreLoaded.value) void loadScoreHistory()
  } catch (err) {
    showNotification({
      content: 'testRequestFailedTip',
      params: { name: props.name, message: err instanceof Error ? err.message : String(err) },
      type: 'alert-error',
    })
  } finally {
    latencyBusy.value = false
  }
}

const select = (key: TabKey) => {
  tab.value = key
  if (key === 'info' || key === 'risk') infoOpened.value = true
  if (key === 'unlock') unlockOpened.value = true
  if (key === 'score' && !scoreLoaded.value) void loadScoreHistory()
}

onMounted(() => {
  if (props.history) {
    if (props.makeHistory) rebuildHistory()
    else historyHost.value?.append(props.history)
  }
  if (tab.value === 'score') void loadScoreHistory()
})
onBeforeUnmount(() => {
  disposed = true
  scoreSeq++
  scoreAbort?.abort()
})
</script>

<style scoped>
.node-tip-tabs {
  background: color-mix(in srgb, currentColor 12%, transparent) !important;
  box-shadow: none;
}
.node-tip-tabs .tab:not(.tab-active) {
  color: color-mix(in srgb, currentColor 65%, transparent);
}
.node-tip-tabs .tab:not(.tab-active):hover {
  color: inherit;
}
</style>
