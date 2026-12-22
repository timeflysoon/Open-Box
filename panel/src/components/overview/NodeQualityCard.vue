<template>
  <!-- 节点质量:按订阅汇总可用率 / 延时 / 带宽 / 覆盖率,展开看每个节点(对齐上游 v0.1.511)。 -->
  <section
    class="card w-full"
    data-node-quality
  >
    <div class="flex flex-wrap items-center gap-2 app-card-header">
      <div class="flex min-w-0 flex-col gap-1">
        <div class="flex flex-wrap items-center gap-2">
          <h2 class="text-base font-semibold">{{ $t('qualityTitle') }}</h2>
          <HelpTrigger
            aria-haspopup="dialog"
            :aria-label="$t('qualityHelp')"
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
            <div class="quality-lead-group flex min-w-0 flex-wrap items-center justify-between app-card-gap">
              <div class="quality-lead-info flex min-w-0 shrink items-center gap-2">
                <ChevronUpIcon
                  v-if="openSub === sub.id"
                  class="size-4 shrink-0"
                />
                <ChevronDownIcon
                  v-else
                  class="size-4 shrink-0"
                />
                <div class="min-w-0">
                  <div class="flex items-center gap-2">
                    <span class="min-w-0 truncate text-sm font-normal">{{ sub.name }}</span>
                    <span class="badge badge-ghost badge-sm shrink-0">{{ $t(`qualityMode_${sub.mode}`) }}</span>
                  </div>
                  <p class="text-base-content/60 mt-1 truncate text-xs">
                    {{ $t('qualityUsable', { usable: sub.usable, total: sub.total }) }}
                    <template v-if="sub.failed > 0">
                      ·
                      <span class="text-high-latency">{{ $t('qualityFailedCount', { count: sub.failed }) }}</span>
                    </template>
                  </p>
                </div>
              </div>
              <div class="quality-score flex min-w-0 flex-1 items-center justify-end app-card-gap">
                <span
                  :ref="(el) => observeScoreBars(el, sub.id)"
                  class="quality-score-bars flex h-[34px] min-w-0 flex-1 items-end justify-end gap-[3px] overflow-hidden"
                  data-quality-score-bars
                  :data-score-bar-count="scoreBarCounts"
                >
                  <span
                    v-for="(slot, i) in scoreSlots(sub)"
                    :key="i"
                    class="detection-bar relative h-full w-[6px] shrink-0"
                    :class="!slot && 'bg-base-content/10'"
                    :data-chart-slot="slot ? 'filled' : 'empty'"
                    v-tip="slot ? scoreBarTip(slot) : undefined"
                  >
                    <span
                      v-if="slot"
                      class="detection-bar absolute inset-x-0 bottom-0"
                      :class="scoreBarClass(slot)"
                      :style="{ height: scoreBarHeight(slot) }"
                    />
                  </span>
                </span>
                <div
                  class="quality-score-value shrink-0 text-right"
                  data-quality-score-value
                >
                  <span class="quality-label text-base-content/60 mb-1 block text-xs">{{ $t('qualityOverall') }}</span>
                  <template v-if="sub.score !== null && (sub.scoreStale || sub.coverage >= 0.8)">
                    <div
                      class="text-lg font-bold whitespace-nowrap tabular-nums"
                      :class="gradeClass(sub)"
                    >
                      {{ sub.score }}<span class="ml-1 text-xs font-normal">{{ $t('qualityPoints') }}</span>
                    </div>
                    <div
                      class="mt-1 text-xs whitespace-nowrap"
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
                    <div class="text-sm font-medium whitespace-nowrap max-sm:text-xs">{{ $t('qualityGrade_pending') }}</div>
                    <div
                      v-if="sub.score !== null"
                      class="text-base-content/60 mt-1 text-xs whitespace-nowrap tabular-nums"
                    >
                      {{ $t('qualityMeasuredScore', { score: sub.score }) }}
                    </div>
                  </template>
                </div>
              </div>
            </div>
            <div class="quality-metrics grid w-full min-w-0 grid-cols-2 app-card-gap sm:grid-cols-3">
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
              class="border-base-300/60 overflow-hidden rounded-b-[inherit] border-t"
              data-quality-nodes
            >
              <div
                v-if="loading && !sub.nodes"
                class="flex justify-center py-4"
              >
                <span class="loading loading-spinner loading-sm"></span>
              </div>
              <div
                v-else
                role="table"
                class="min-w-0"
                data-quality-node-table
              >
                <div
                  v-if="sub.nodes?.length"
                  role="rowgroup"
                  class="divide-base-300/60 divide-y"
                >
                  <div
                    v-for="node in sub.nodes"
                    :key="node.tag"
                    role="row"
                    class="quality-node-row hover:bg-base-200/40 flex flex-wrap items-center gap-x-3 gap-y-1.5 px-[var(--app-card-space,12px)] py-2.5 text-sm transition-colors"
                    data-quality-node
                  >
                    <div class="quality-node-head flex w-full min-w-0 items-center justify-between gap-2">
                      <div
                        role="cell"
                        class="flex min-w-0 items-center gap-2"
                        data-quality-node-col="node"
                      >
                        <span
                          class="quality-node-indent hidden size-4 shrink-0"
                          aria-hidden="true"
                        ></span>
                        <CountryFlag
                          :code="node.region"
                          :size="20"
                        />
                        <span
                          class="min-w-0 truncate"
                          @mouseenter="checkTruncation"
                        >{{ node.tag }}</span>
                        <LatencyTag
                          :name="node.tag"
                          :disabled="node.inactive || !isKnownNode(node.tag)"
                          :bandwidth-estimate="node.download"
                          :score-estimate="{
                            score: node.score,
                            scoreStale: node.scoreStale,
                            provisional: node.provisional,
                            state: node.state,
                            downloadFailed: node.downloadFailed,
                          }"
                          known-node
                          class="bg-base-200! shrink-0"
                        />
                      </div>
                      <div
                        role="cell"
                        class="shrink-0 text-right tabular-nums"
                        data-quality-node-col="score"
                      >
                        <div
                          v-tip="nodeScoreTip(node)"
                          class="inline-flex items-baseline justify-end gap-1.5"
                        >
                          <span
                            v-if="nodeScoreHint(node)"
                            :data-quality-score-hint="nodeScoreHint(node)"
                            class="text-base-content/60 text-xs whitespace-nowrap"
                          >{{ nodeScoreHintLabel(node) }}</span>
                          <span
                            class="font-bold whitespace-nowrap"
                            :class="nodeScoreClass(node)"
                          >{{ node.score === null ? '—' : node.score }}<span
                            v-if="node.score !== null"
                            class="ml-0.5 text-xs font-normal"
                          >{{ $t('qualityPoints') }}</span></span>
                        </div>
                      </div>
                    </div>
                    <div
                      role="cell"
                      class="text-base-content/70 min-w-0 text-right whitespace-nowrap tabular-nums"
                      data-quality-node-col="availability"
                    >
                      <template v-if="node.availability === null">—</template>
                      <template v-else>{{ num(node.availability, 1) }}<span class="text-xs font-normal">%</span></template>
                    </div>
                    <div
                      role="cell"
                      class="text-base-content/70 min-w-0 text-right whitespace-nowrap tabular-nums"
                      data-quality-node-col="jitter"
                    >
                      <template v-if="node.jitter === null">—</template>
                      <template v-else>{{ num(node.jitter) }}<span class="ml-0.5 text-xs font-normal">ms</span></template>
                    </div>
                    <div
                      v-tip="nodeDownloadTip(node)"
                      role="cell"
                      class="min-w-0 text-right whitespace-nowrap tabular-nums"
                      data-quality-node-col="bandwidth"
                    >
                      <span
                        v-if="node.downloadFailed"
                        class="text-high-latency"
                      >{{ $t('qualityBandwidthFailed') }}</span>
                      <span
                        v-else
                        :class="node.download === null ? 'text-base-content/70' : getColorForBandwidth(node.download)"
                      ><template v-if="node.download === null">—</template><template v-else>{{ num(node.download) }}<span class="ml-0.5 text-xs font-normal">Mbps</span></template></span>
                    </div>
                    <div
                      role="cell"
                      class="min-w-0 text-right"
                      data-quality-node-col="state"
                    >
                      <div class="inline-flex items-center justify-end">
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
                    </div>
                    <div
                      role="cell"
                      class="text-base-content/60 ml-auto flex min-w-0 items-center justify-end text-right text-xs whitespace-nowrap tabular-nums"
                      data-quality-node-col="time"
                    >
                      {{ timeAt(node.lastAt) }}
                    </div>
                  </div>
                </div>
                <div
                  v-else
                  class="text-base-content/50 px-[var(--app-card-space,12px)] py-4 text-center text-xs"
                >
                  {{ $t('noData') }}
                </div>
              </div>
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
  type OpenboxQualitySubscription,
} from '@/api/openbox'
import CountryFlag from '@/components/common/CountryFlag.vue'
import DialogWrapper from '@/components/common/DialogWrapper.vue'
import ExpandTransition from '@/components/common/ExpandTransition.vue'
import HelpTrigger from '@/components/common/HelpTrigger.vue'
import StatusBadge from '@/components/common/StatusBadge.vue'
import TextInput from '@/components/common/TextInput.vue'
import LatencyTag from '@/components/proxies/LatencyTag.vue'
import { getBgColorForNodeScore, getColorForBandwidth, getColorForLatency, getColorForNodeScore, getNodeScoreGrade } from '@/helper'
import { anchorScroll } from '@/helper/cardScrollAnchor'
import { infoNodeOf } from '@/helper/nodeTip'
import { showNotification } from '@/helper/notification'
import { checkTruncation } from '@/helper/tooltip'
import { prettyBytesHelper } from '@/helper/utils'
import { applySubscriptionScores, loadNodeScores } from '@/store/nodeScore'
import { ChevronDownIcon, ChevronUpIcon, MagnifyingGlassIcon } from '@heroicons/vue/24/outline'
import dayjs from 'dayjs'
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'

const { t } = useI18n()

const data = ref<OpenboxNodeQuality | null>(null)
const search = ref('')
const openSub = ref('')
const loading = ref(false)
const helpOpen = ref(false)
const helpKeys = ['qualityHealthHelp', 'qualityModelHelp', 'qualityExampleHelp', 'qualityMeasurementHelp', 'qualityBandwidthHelp']

const num = (v: number | null | undefined, digits = 0) => (typeof v === 'number' && Number.isFinite(v) ? v.toFixed(digits) : '—')
const bytes = (v: number) => prettyBytesHelper(v, { maximumFractionDigits: 1 })
const timeText = (ms: number) => t('qualityTime', { hours: Math.floor(ms / 3_600_000), minutes: Math.floor((ms % 3_600_000) / 60_000) })
const timeAt = (v: number | string | null) => (v ? dayjs(v).format('YYYY-MM-DD HH:mm') : t('qualityNever'))
const isKnownNode = (name: string) => !!infoNodeOf(name)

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

const downloadWeight = ref<number | null>(null)
const downloadWeighted = computed(() => (downloadWeight.value ?? 30) > 0)
const nodeScoreHint = (n: OpenboxQualityNode): 'previous' | 'provisional' | null => {
  if (n.score === null) return null
  if (n.scoreStale) return 'previous'
  if (n.state !== 'healthy' || n.downloadFailed || !n.provisional) return null
  return 'provisional'
}
const nodeScoreHintLabel = (n: OpenboxQualityNode) => {
  switch (nodeScoreHint(n)) {
    case 'previous':
      return t('qualityPreviousScore')
    case 'provisional':
      return t('qualityProvisional')
    default:
      return ''
  }
}
const nodeScoreTip = (n: OpenboxQualityNode) => {
  if (n.score !== null) {
    if (n.scoreStale) return `${t('qualityPreviousScore')} · ${timeAt(n.scoreAt || 0)}`
    if (n.state === 'healthy') {
      if (n.downloadFailed) return t(downloadWeighted.value ? 'qualityBandwidthFailedTip' : 'qualityBandwidthFailedUnweightedTip')
      if (n.provisional) return n.download === null && downloadWeighted.value ? t('qualityBandwidthUnmeasuredTip') : t('qualityProvisionalTip')
    }
  }
  return undefined
}
const nodeDownloadTip = (n: OpenboxQualityNode) => {
  if (n.downloadFailed) return t(downloadWeighted.value ? 'qualityBandwidthFailedTip' : 'qualityBandwidthFailedUnweightedTip')
  if (n.download !== null && n.downloadAt) return timeAt(n.downloadAt)
  return undefined
}

// 订阅分数柱:按容器宽度算条数(每根 6px + 间隙 3px,最多 60 根),点开看历史
const scoreBarWidths = ref<Record<string, number>>({})
const scoreObservers = new Map<string, { node: HTMLElement; ob: ResizeObserver }>()
const observeScoreBars = (el: unknown, id: string) => {
  const node = (el as HTMLElement | null) ?? null
  const cur = scoreObservers.get(id)
  if (cur && cur.node === node) return
  cur?.ob.disconnect()
  scoreObservers.delete(id)
  if (!node) {
    if (id in scoreBarWidths.value) {
      const next = { ...scoreBarWidths.value }
      delete next[id]
      scoreBarWidths.value = next
    }
    return
  }
  if (typeof ResizeObserver === 'undefined') return
  const ob = new ResizeObserver(([entry]) => {
    if ((entry?.contentRect.height ?? 0) <= 0) return
    const width = Math.floor(entry?.contentRect.width ?? 0)
    if (scoreBarWidths.value[id] !== width) scoreBarWidths.value = { ...scoreBarWidths.value, [id]: width }
  })
  ob.observe(node)
  scoreObservers.set(id, { node, ob })
}
const scoreBarCounts = computed(() => {
  const ids = (data.value?.subscriptions || []).map((s) => s.id)
  if (!ids.length) return 0
  const widths = ids
    .map((id) => scoreBarWidths.value[id])
    .filter((w): w is number => typeof w === 'number' && Number.isFinite(w))
  if (!widths.length) return 10
  const width = Math.min(...widths)
  if (!Number.isFinite(width) || width < 7) return 0
  return Math.min(60, Math.floor((width - 1 + 3) / (6 + 3)))
})
watch(
  () => (data.value?.subscriptions || []).map((s) => s.id),
  (ids) => {
    const set = new Set(ids)
    const next: Record<string, number> = {}
    for (const key of Object.keys(scoreBarWidths.value)) if (set.has(key)) next[key] = scoreBarWidths.value[key]
    scoreBarWidths.value = next
  },
)
const scoreSlots = (sub: OpenboxQualitySubscription) => {
  const count = scoreBarCounts.value
  if (count <= 0) return []
  const list = (sub.scoreHistory || []).slice(-count)
  return list.length >= count ? list : [...Array(count - list.length).fill(null), ...list]
}
const scoreFailed = (s: { score?: number | null; failed?: boolean }) =>
  !!s.failed || s.score == null || !Number.isFinite(s.score) || s.score <= 0
const scoreBarClass = (s: { score?: number | null; failed?: boolean }) =>
  scoreFailed(s) ? 'bg-high-latency' : getBgColorForNodeScore(s.score)
const scoreBarHeight = (s: { score?: number | null; failed?: boolean }) => {
  if (scoreFailed(s)) return '2px'
  const score = Math.min(100, s.score as number)
  return `${Number(Math.max(3, 2 + (score / 100) * (34 - 2)).toFixed(2))}px`
}
const scoreBarTip = (s: { at: number | string; score?: number | null; failed?: boolean }) =>
  `${dayjs(s.at).format('MM-DD HH:mm:ss')} · ${s.failed ? t('qualityState_down') : `${Math.round(s.score ?? 0)}${t('nodeTipScoreUnit')}`}`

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
let disposed = false

const load = async () => {
  const mine = ++seq
  controller?.abort()
  controller = new AbortController()
  loading.value = true
  try {
    const res = await fetchNodeQuality(
      { allSubscriptions: true, search: search.value, details: openSub.value, allNodes: !!openSub.value },
      controller.signal,
    )
    if (mine !== seq) return
    data.value = res
    applySubscriptionScores(res.subscriptions, { replace: !search.value.trim() })
    void loadNodeScores(true)
    if (!res.subscriptions.some((s) => s.id === openSub.value)) openSub.value = ''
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

const toggleSub = (id: string, e?: Event) => {
  const article = (e?.currentTarget as HTMLElement | null)?.closest('article') ?? null
  const release = anchorScroll(article, { durationMs: 260 })
  openSub.value = openSub.value === id ? '' : id
  release?.()
  void load()
}

watch(search, () => {
  clearTimeout(debounce)
  debounce = setTimeout(() => {
    openSub.value = ''
    void load()
  }, 250)
})

const loadWeights = async () => {
  try {
    const p = await fetchProfile()
    if (disposed) return
    const w = p.nodeScoreWeights?.download
    downloadWeight.value = typeof w === 'number' && Number.isFinite(w) ? w : 30
  } catch {}
}

onMounted(() => {
  void load()
  void loadWeights()
  window.addEventListener('openbox:settings-saved', loadWeights)
  timer = setInterval(() => {
    if (!document.hidden && !loading.value) void load()
  }, 60_000)
})
onBeforeUnmount(() => {
  disposed = true
  seq++
  controller?.abort()
  window.removeEventListener('openbox:settings-saved', loadWeights)
  clearInterval(timer)
  clearTimeout(debounce)
  for (const { ob } of scoreObservers.values()) ob.disconnect()
  scoreObservers.clear()
})
</script>

<style scoped>
[data-node-quality].card {
  backdrop-filter: none;
}
@container (min-width: 800px) {
  .quality-summary,
  .quality-node-row {
    --quality-space: var(--app-card-space, 12px);
    display: grid;
    gap: var(--quality-space);
    align-items: center;
    grid-template-columns: minmax(0, 2.4fr) minmax(4.5rem, 1fr) minmax(4.5rem, 1fr) minmax(4.5rem, 1fr) minmax(5rem, 1fr) minmax(4.75rem, 1fr) minmax(6.25rem, 1fr);
  }
  .quality-lead-group {
    grid-column: 1 / 3;
    flex-wrap: nowrap;
  }
  .quality-lead-info {
    max-width: 48%;
  }
  .quality-score-value {
    min-width: 4.5rem;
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
  .quality-node-head {
    grid-column: 1 / 3;
    width: auto;
  }
  .quality-node-indent {
    display: block;
  }
  .quality-node-row > [data-quality-node-col='time'] {
    margin-left: 0;
  }
}
</style>
