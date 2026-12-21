<template>
  <!-- 节点质量:按订阅汇总可用率 / 延时 / 带宽 / 覆盖率,展开看每个节点,再展开看历史柱状图和出口信息。
       对齐上游 v0.1.391。数据来自 /api/openbox/node-quality,每分钟刷新一次。 -->
  <section
    class="card w-full"
    data-node-quality
  >
    <div class="flex flex-wrap items-center gap-2 app-card-header">
      <div class="flex min-w-0 flex-col gap-1">
        <div class="flex flex-wrap items-center gap-2">
          <h2 class="text-base font-semibold">{{ $t('qualityTitle') }}</h2>
          <HelpTrigger
            @click="helpOpen = true"
          />
          <span class="text-base-content/60 text-xs">{{ $t('qualityScope') }}</span>
        </div>
        <p
          v-if="data"
          class="text-base-content/60 text-xs"
        >
          {{ $t('qualitySummary', summary) }}
        </p>
      </div>
      <TextInput
        v-model="search"
        class="ml-auto w-56 max-sm:w-full"
        :placeholder="$t('qualitySearch')"
        :aria-label="$t('qualitySearch')"
        clearable
      >
        <template #prefix>
          <MagnifyingGlassIcon class="size-4 opacity-60" />
        </template>
      </TextInput>
    </div>

    <div class="card-body app-card-gap">
      <div
        v-if="loading && !data"
        class="flex justify-center py-8"
      >
        <span class="loading loading-spinner loading-sm"></span>
      </div>

      <div
        class="grid grid-cols-1 app-card-gap"
        data-quality-subscriptions
      >
        <article
          v-for="sub in data?.subscriptions || []"
          :key="sub.id"
          class="bg-base-100 border-base-300/60 rounded-box min-w-0 border @container"
          data-quality-subscription
        >
          <button
            type="button"
            class="quality-summary quality-toggle flex w-full cursor-pointer flex-col app-card-gap app-card-inset text-left text-sm"
            :aria-label="$t(openSub === sub.id ? 'qualityCollapse' : 'qualityExpand', { name: sub.name })"
            :aria-expanded="openSub === sub.id"
            :aria-controls="`quality-nodes-${sub.id}`"
            @click="toggleSub(sub.id, $event)"
          >
            <div class="flex min-w-0 items-center gap-2">
              <ChevronUpIcon
                v-if="openSub === sub.id"
                class="size-4 shrink-0"
              />
              <ChevronDownIcon
                v-else
                class="size-4 shrink-0"
              />
              <div class="min-w-0">
                <div class="flex flex-wrap items-center gap-2">
                  <span class="text-sm font-normal break-all">{{ sub.name }}</span>
                  <span class="badge badge-ghost badge-sm">{{ $t(`qualityMode_${sub.mode}`) }}</span>
                </div>
                <p class="text-base-content/60 mt-1 text-xs">
                  {{ $t('qualityUsable', { usable: sub.usable, total: sub.total }) }}
                  <template v-if="sub.failed > 0">
                    ·
                    <span class="text-high-latency">{{ $t('qualityFailedCount', { count: sub.failed }) }}</span>
                  </template>
                </p>
              </div>
            </div>
            <div class="quality-metrics grid w-full min-w-0 grid-cols-2 app-card-gap sm:grid-cols-3">
              <div class="quality-score">
                <span class="quality-label text-base-content/60 mb-1 block text-xs">{{ $t('qualityOverall') }}</span>
                <template v-if="sub.score !== null && (sub.scoreStale || sub.coverage >= 0.8)">
                  <div
                    class="text-lg font-bold"
                    :class="gradeClass(sub)"
                  >
                    {{ sub.score }}<span class="ml-1 text-xs font-normal">{{ $t('qualityPoints') }}</span>
                  </div>
                  <div
                    class="mt-1 text-xs"
                    :class="gradeClass(sub)"
                  >
                    <span
                      v-if="sub.scoreStale"
                      v-tip="timeAt(sub.scoreAt || 0)"
                    >{{ $t('qualityPreviousScore') }}</span>
                    <template v-else>
                      {{ gradeLabel(sub) }}
                      <span
                        v-if="sub.provisional"
                        v-tip="$t('qualityProvisionalTip')"
                      > · {{ $t('qualityProvisional') }}</span>
                    </template>
                  </div>
                </template>
                <template v-else>
                  <div class="text-sm font-medium max-sm:text-xs">{{ $t('qualityGrade_pending') }}</div>
                  <div
                    v-if="sub.score !== null"
                    class="text-base-content/60 mt-1 text-xs"
                  >
                    {{ $t('qualityMeasuredScore', { score: sub.score }) }}
                  </div>
                </template>
              </div>
              <div>
                <span class="quality-label text-base-content/60 mb-1 block text-xs">{{ $t('qualityAvailability') }}</span>
                <div>
                  {{ num(sub.availability, 1) }}<span
                    v-if="sub.availability !== null"
                    class="text-base-content/60 text-xs"
                  >%</span>
                </div>
                <span class="text-base-content/60 text-xs">{{ $t('qualitySamples', { count: sub.checks || 0 }) }}</span>
              </div>
              <div>
                <span class="quality-label text-base-content/60 mb-1 block text-xs">{{ $t('qualityLatencyJitter') }}</span>
                <div>
                  <span :class="sub.latency === null ? '' : getColorForLatency(sub.latency)">{{ num(sub.latency) }}</span>
                  <span class="text-base-content/60 text-xs">ms</span>
                </div>
                <div class="text-base-content/60 text-xs">± {{ num(sub.jitter) }} ms</div>
              </div>
              <div>
                <span class="quality-label text-base-content/60 mb-1 block text-xs">{{ $t('qualityBandwidth') }}</span>
                <div>
                  <span :class="getColorForBandwidth(sub.download)">{{ num(sub.download) }}</span>
                  <span class="text-base-content/60 text-xs">Mbps</span>
                </div>
                <div class="text-base-content/60 text-xs">
                  {{ sub.upload === null ? $t('qualityUploadPending') : `↑ ${num(sub.upload)} Mbps` }}
                </div>
              </div>
              <div>
                <span class="quality-label text-base-content/60 mb-1 block text-xs">{{ $t('qualityCoverage') }}</span>
                <div :class="sub.coverage < 0.8 ? 'text-warning' : ''">{{ sub.assessed }} / {{ sub.total }}</div>
                <div class="text-base-content/60 text-xs">
                  {{ $t('qualityBandwidthSamples', { count: sub.bandwidthCount }) }}
                </div>
              </div>
              <div class="min-w-0">
                <span class="quality-label text-base-content/60 mb-1 block text-xs">{{ $t('qualityUsage') }}</span>
                <div>{{ timeText(sub.activeMs) }}</div>
                <div class="text-base-content/60 text-xs">{{ bytes(sub.up + sub.down) }}</div>
              </div>
            </div>
          </button>

          <ExpandTransition>
            <div
              v-if="openSub === sub.id"
              :id="`quality-nodes-${sub.id}`"
              class="app-card-content-margin grid grid-cols-1 app-card-gap"
              data-quality-nodes
            >
              <div
                v-if="loading && !sub.nodes"
                class="flex justify-center py-4"
              >
                <span class="loading loading-spinner loading-sm"></span>
              </div>
              <article
                v-for="node in (sub.nodes ?? [])"
                :key="node.tag"
                class="bg-base-100 border-base-300/60 rounded-box min-w-0 border app-card-inset"
                data-quality-node
              >
                <div
                  class="quality-node-row flex min-w-0 cursor-pointer flex-col gap-2 text-left text-sm"
                  @click="toggleNode(node.tag, $event)"
                >
                  <div class="quality-node-lead flex min-w-0 items-center gap-2">
                    <button
                      type="button"
                      class="quality-node-toggle flex min-w-0 cursor-pointer items-center gap-2 text-left text-sm"
                      :aria-expanded="openNode === node.tag"
                      :aria-label="$t(openNode === node.tag ? 'qualityCollapse' : 'qualityExpand', { name: node.tag })"
                      :aria-controls="`quality-chart-${sub.id}-${(sub.nodes || []).indexOf(node)}`"
                      @click.stop="toggleNode(node.tag, $event)"
                    >
                      <ChevronUpIcon
                        v-if="openNode === node.tag"
                        class="h-4 w-4 shrink-0"
                      />
                      <ChevronDownIcon
                        v-else
                        class="h-4 w-4 shrink-0"
                      />
                      <CountryFlag
                        :code="node.region"
                        :size="20"
                      />
                      <span class="min-w-0 truncate">{{ node.tag }}</span>
                    </button>
                    <div
                      class="quality-node-latency flex shrink-0 items-center"
                      @click.stop
                    >
                      <LatencyTag
                        :name="node.tag"
                        :score="node.score"
                        :score-stale="node.scoreStale"
                        class="bg-base-200!"
                      />
                    </div>
                  </div>
                  <div class="quality-node-metrics flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1.5">
                    <div
                      v-tip="nodeScoreTip(node)"
                      class="quality-node-score flex min-w-0 items-center gap-1.5"
                    >
                      <span
                        class="min-w-0 font-bold whitespace-nowrap tabular-nums"
                        :class="nodeScoreClass(node)"
                      >{{ node.score === null ? '—' : `${node.score} ${$t('qualityPoints')}` }}</span>
                      <span
                        v-if="bandwidthState(node)"
                        :data-quality-score-hint="bandwidthState(node)"
                        class="max-w-full min-w-0 truncate text-xs leading-tight whitespace-nowrap"
                        :class="bandwidthStateClass(node)"
                      >{{ bandwidthStateLabel(node) }}</span>
                    </div>
                    <div class="flex min-w-0 items-center">
                      <StatusBadge
                        v-if="node.state === 'healthy' || node.state === 'down'"
                        :on="node.state === 'healthy'"
                        :on-text="$t('qualityState_healthy')"
                        :off-text="$t('qualityState_down')"
                      />
                      <span
                        v-else
                        class="badge badge-ghost badge-sm shrink-0 whitespace-nowrap"
                      >{{ $t(`qualityState_${node.state}`) }}</span>
                    </div>
                    <span class="text-base-content/60 min-w-0 truncate text-xs whitespace-nowrap tabular-nums">{{ $t('qualityAvailability') }} {{ percent(node.availability) }}</span>
                    <span class="text-base-content/60 min-w-0 truncate text-xs whitespace-nowrap tabular-nums">{{ $t('nodeScoreWeightJitter') }} {{ ms(node.jitter) }}</span>
                    <span class="quality-node-time text-base-content/60 ml-auto min-w-0 text-xs whitespace-nowrap tabular-nums">{{ timeAt(node.lastAt) }}</span>
                  </div>
                </div>

                <ExpandTransition>
                  <div
                    v-if="openNode === node.tag"
                    :id="`quality-chart-${sub.id}-${(sub.nodes || []).indexOf(node)}`"
                    class="pt-[var(--app-card-space)]"
                  >
                    <div
                      v-if="loading && !node.charts"
                      class="flex justify-center py-3"
                    >
                      <span class="loading loading-spinner loading-sm"></span>
                    </div>
                    <div
                      v-else
                      class="grid grid-cols-1 app-card-gap md:grid-cols-2 xl:grid-cols-4"
                      data-quality-detail-cards
                    >
                      <section
                        v-for="item in detailItems"
                        :key="item.key"
                        class="bg-base-100 border-base-300/60 flex min-w-0 items-center app-card-gap app-card-inset rounded-xl border"
                        :data-quality-detail="item.key"
                      >
                        <QualityHistoryChart
                          v-if="item.key === 'latency' || item.key === 'bandwidth'"
                          :kind="item.key"
                          :samples="node.charts?.[item.key] || []"
                        />
                        <NodeInfoPanel
                          v-else
                          compact
                          :name="node.tag"
                          :risk-only="item.key === 'risk'"
                          :exit-state="exitState"
                        />
                      </section>
                    </div>
                  </div>
                </ExpandTransition>
              </article>
            </div>
          </ExpandTransition>
        </article>
      </div>

      <p
        v-if="data && !data.subscriptions.length"
        class="text-base-content/60 py-8 text-center text-sm"
      >
        {{ $t(search ? 'qualityNoResults' : 'qualityEmpty') }}
      </p>
    </div>

    <DialogWrapper
      v-model="helpOpen"
      :title="$t('qualityHelp')"
      box-class="w-full max-w-2xl"
      header-class="pr-10!"
    >
      <div class="flex flex-col app-card-gap text-sm leading-relaxed">
        <p
          v-for="k in helpKeys"
          :key="k"
        >
          {{ $t(k) }}
        </p>
      </div>
      <template #footer>
        <button
          type="button"
          class="btn btn-primary btn-sm"
          @click="helpOpen = false"
        >
          {{ $t('close') }}
        </button>
      </template>
    </DialogWrapper>
  </section>
</template>

<script setup lang="ts">
import {
  fetchNodeQuality,
  fetchProfile,
  type OpenboxNodeQuality,
  type OpenboxQualityNode,
  type OpenboxQualityStats,
  type OpenboxQualitySubscription,
} from '@/api/openbox'
import CountryFlag from '@/components/common/CountryFlag.vue'
import DialogWrapper from '@/components/common/DialogWrapper.vue'
import ExpandTransition from '@/components/common/ExpandTransition.vue'
import HelpTrigger from '@/components/common/HelpTrigger.vue'
import StatusBadge from '@/components/common/StatusBadge.vue'
import TextInput from '@/components/common/TextInput.vue'
import LatencyTag from '@/components/proxies/LatencyTag.vue'
import NodeInfoPanel from '@/components/proxies/NodeInfoPanel.vue'
import { useNodeExit } from '@/composables/nodeExit'
import { getColorForBandwidth, getColorForLatency, getColorForNodeScore, getNodeScoreGrade } from '@/helper'
import { anchorScroll } from '@/helper/cardScrollAnchor'
import { showNotification } from '@/helper/notification'
import { prettyBytesHelper } from '@/helper/utils'
import { ChevronDownIcon, ChevronUpIcon, MagnifyingGlassIcon } from '@heroicons/vue/24/outline'
import dayjs from 'dayjs'
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import QualityHistoryChart from './QualityHistoryChart.vue'

const { t } = useI18n()

const data = ref<OpenboxNodeQuality | null>(null)
const search = ref('')
const openSub = ref('')
const openNode = ref('')
const loading = ref(false)
const helpOpen = ref(false)
const exitState = computed(() => useNodeExit(openNode.value))

// 展开订阅后一次拿全部节点,展开的组把节点全画出来(上游 v0.1.511:511 已去掉「只画前 10 个」那套分页,
// 只保留分组 / 单节点的展开收起)
const openSubscription = computed(() => data.value?.subscriptions.find((s) => s.id === openSub.value))

const detailItems = [
  { key: 'latency', label: 'nodeTipLatency' },
  { key: 'bandwidth', label: 'nodeTipBandwidth' },
  { key: 'info', label: 'nodeInfo' },
  { key: 'risk', label: 'nodeRiskAssessment' },
] as const
const helpKeys = ['qualityHealthHelp', 'qualityModelHelp', 'qualityExampleHelp', 'qualityMeasurementHelp', 'qualityBandwidthHelp']

const num = (v: number | null | undefined, digits = 0) => (typeof v === 'number' && Number.isFinite(v) ? v.toFixed(digits) : '—')
const percent = (v: number | null | undefined) => (v === null || v === undefined ? '—' : `${num(v, 1)}%`)
const ms = (v: number | null | undefined) => (v === null || v === undefined ? '—' : `${num(v)} ms`)
const bytes = (v: number) => prettyBytesHelper(v, { maximumFractionDigits: 1 })
const timeText = (ms: number) => t('qualityTime', { hours: Math.floor(ms / 3_600_000), minutes: Math.floor((ms % 3_600_000) / 60_000) })
const timeAt = (v: number | string | null) => (v ? dayjs(v).format('YYYY-MM-DD HH:mm') : t('qualityNever'))
// 评分颜色和等级文案按「设置 → 前端面板 → 检测阈值」里的节点评分阈值分档(与上游 v0.1.486 一致);
// 没有分数时文案退回后端给的 grade
const gradeClass = (s: OpenboxQualitySubscription) => getColorForNodeScore(s.score, s.scoreStale)
const gradeLabel = (s: OpenboxQualitySubscription) => {
  const grade = getNodeScoreGrade(s.score)
  return t(grade ? `qualityGrade_${grade}` : `qualityGrade_${s.grade}`)
}
const nodeScoreClass = (n: OpenboxQualityNode) =>
  n.state === 'down'
    ? n.scoreStale
      ? 'text-base-content/70'
      : 'text-high-latency'
    : getColorForNodeScore(n.score, n.scoreStale)

// 带宽状态(上游 v0.1.500):测速失败 / 从未测过 / 只有暂估样本。
// 过期分数不再提示;带宽权重为 0% 时「未测」不算暂估缺口,按普通暂估显示。
// 权重来自档案的 nodeScoreWeights.download(默认 30)。
type QualityRow = OpenboxQualityStats & {
  state?: OpenboxQualityNode['state']
  score?: number | null
  scoreStale?: boolean
  scoreAt?: number | string | null
  provisional?: boolean
  downloadFailed?: boolean
}
const downloadWeight = ref<number | null>(null)
const downloadWeighted = computed(() => (downloadWeight.value ?? 30) > 0)
const bandwidthState = (s: QualityRow): 'bandwidthFailed' | 'bandwidthUnmeasured' | 'provisional' | null => {
  if (s.state !== 'healthy' || s.score === null || s.scoreStale) return null
  if (s.downloadFailed) return 'bandwidthFailed'
  if (s.provisional) return s.download === null && downloadWeighted.value ? 'bandwidthUnmeasured' : 'provisional'
  return null
}
const bandwidthStateLabel = (s: QualityRow) => {
  switch (bandwidthState(s)) {
    case 'bandwidthFailed':
      return t('qualityBandwidthFailed')
    // 上游 511:行内短标签只分「带宽失败 / 暂估」两种,没测过带宽也写「暂估」,
    // 具体为什么(未测 / 暂估)放在 tip 里(qualityBandwidthUnmeasuredTip)
    case 'bandwidthUnmeasured':
    case 'provisional':
      return t('qualityProvisional')
    default:
      return ''
  }
}
const nodeScoreTip = (s: QualityRow) => {
  if (s.scoreStale) return `${t('qualityPreviousScore')} · ${timeAt(s.scoreAt || 0)}`
  switch (bandwidthState(s)) {
    case 'bandwidthFailed':
      return downloadWeighted.value ? t('qualityBandwidthFailedTip') : t('qualityBandwidthFailedUnweightedTip')
    case 'bandwidthUnmeasured':
      return t('qualityBandwidthUnmeasuredTip')
    case 'provisional':
      return t('qualityProvisionalTip')
    default:
      return undefined
  }
}
const bandwidthStateClass = (s: QualityRow) =>
  bandwidthState(s) === 'bandwidthFailed' ? 'text-high-latency' : 'text-base-content/60'

const summary = computed(() => {
  const subs = data.value?.subscriptions || []
  return {
    subscriptions: subs.length,
    nodes: subs.reduce((n, s) => n + s.total, 0),
    failed: subs.reduce((n, s) => n + s.failed, 0),
    unknown: subs.reduce((n, s) => n + s.unknown, 0),
  }
})

let controller: AbortController | undefined
let timer: ReturnType<typeof setInterval> | undefined
let debounce: ReturnType<typeof setTimeout> | undefined
let seq = 0

const load = async () => {
  const mine = ++seq
  controller?.abort()
  controller = new AbortController()
  loading.value = true
  try {
    const res = await fetchNodeQuality(
      { allSubscriptions: true, search: search.value, details: openSub.value, allNodes: !!openSub.value, node: openNode.value },
      controller.signal,
    )
    if (mine !== seq) return
    data.value = res
    if (!res.subscriptions.some((s) => s.id === openSub.value)) openSub.value = ''
    if (!(openSubscription.value?.nodes ?? []).some((n) => n.tag === openNode.value)) openNode.value = ''
  } catch (err) {
    if (mine === seq && !controller.signal.aborted) {
      showNotification({
        content: 'qualityLoadFailed',
        params: { message: err instanceof Error ? err.message : String(err) },
        type: 'alert-error',
        key: 'node-quality-load',
      })
    }
  } finally {
    if (mine === seq) loading.value = false
  }
}

// 展开 / 收起时把这张卡片锚在原位,免得内容变高后滚动条跳走(上游 cardScrollAnchor)
const anchorCard = (e?: Event) => anchorScroll((e?.currentTarget as HTMLElement | null)?.closest('article') ?? null, { durationMs: 260 })
const toggleSub = (id: string, e?: Event) => {
  const release = anchorCard(e)
  openNode.value = ''
  openSub.value = openSub.value === id ? '' : id
  release?.()
  void load()
}
const toggleNode = (tag: string, e?: Event) => {
  const release = anchorCard(e)
  openNode.value = openNode.value === tag ? '' : tag
  release?.()
  void load()
}

watch(search, () => {
  clearTimeout(debounce)
  debounce = setTimeout(() => {
    openSub.value = ''
    openNode.value = ''
    void load()
  }, 250)
})

// 读一次档案里的带宽权重(只在「带宽失败」提示的措辞上用得到,失败就不改措辞)
const loadWeights = async () => {
  try {
    const p = await fetchProfile()
    const w = p.nodeScoreWeights
    if (w && typeof w.download === 'number') downloadWeight.value = w.download
  } catch {
    // 读不到就按「参与计分」的默认措辞
  }
}

onMounted(() => {
  void loadWeights()
  void load()
  timer = setInterval(() => {
    if (!document.hidden && !loading.value) void load()
  }, 60_000)
})
onBeforeUnmount(() => {
  seq++
  controller?.abort()
  clearInterval(timer)
  clearTimeout(debounce)
})
</script>

<style scoped>
[data-node-quality].card {
  backdrop-filter: none;
}
/* 宽度按卡片自己的容器宽度分栏(上游 v0.1.500):汇总行 = 名称 + 6 个指标列,节点行 = 名称 + 4 个指标列 + 时间列 */
@container (min-width: 800px) {
  .quality-summary,
  .quality-node-row {
    --quality-space: var(--app-card-space, 12px);
    --quality-node-inset: calc(var(--quality-space) + 1px);
    --quality-metric-col: calc((100cqi - 8 * var(--quality-space)) / 8.4);
    display: grid;
    gap: var(--quality-space);
    align-items: center;
  }
  .quality-summary {
    grid-template-columns: minmax(0, 1fr) repeat(6, var(--quality-metric-col));
  }
  .quality-metrics {
    display: contents;
  }
  .quality-metrics > div {
    min-width: 0;
    text-align: right;
  }
  .quality-label {
    display: none;
  }
  .quality-node-row {
    grid-template-columns:
      minmax(0, 1fr) repeat(4, var(--quality-metric-col))
      calc(2 * var(--quality-metric-col) + var(--quality-space) - var(--quality-node-inset));
  }
  .quality-node-metrics {
    display: contents;
  }
  .quality-node-metrics > * {
    min-width: 0;
    max-width: 100%;
    justify-self: end;
    text-align: right;
  }
  .quality-node-metrics > div {
    justify-content: flex-end;
  }
  .quality-node-metrics > .quality-node-score {
    flex-direction: column;
    align-items: flex-end;
    justify-content: center;
    gap: 0.125rem;
  }
  .quality-node-time {
    margin-left: 0;
  }
}
</style>
