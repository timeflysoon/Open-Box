<template>
  <component
    :is="rootTag"
    :type="rootTag === 'button' ? 'button' : undefined"
    :disabled="rootTag === 'button' ? latencyDisabled : undefined"
    :role="isTrueNode ? 'group' : undefined"
    :aria-label="testLabel || (isTrueNode ? name : undefined)"
    :aria-busy="(!isTrueNode && effectiveLoading) || undefined"
    :class="rootClass"
    :style="isTrueNode ? { minWidth: 'max-content' } : undefined"
    @mouseenter="onRootEnter"
    @click="onRootClick"
  >
    <!-- 延迟段:真节点里是单独一个可点的按钮,其余场合直接嵌在药丸里 -->
    <template v-if="!bandwidthOnly">
      <component
        :is="isTrueNode ? 'button' : 'span'"
        :type="isTrueNode ? 'button' : undefined"
        :disabled="isTrueNode ? latencyDisabled : undefined"
        :aria-label="isTrueNode ? `${$t('nodeTipLatency')} · ${name}` : undefined"
        :aria-busy="(isTrueNode && effectiveLoading) || undefined"
        :class="
          isTrueNode
            ? 'focus-visible:outline-primary flex h-full cursor-pointer items-center justify-center px-1.5 focus-visible:outline-2 disabled:cursor-default'
            : 'contents'
        "
        :data-node-test="isTrueNode ? 'latency' : undefined"
        :aria-description="fallbackLatency?.hint"
        @click="onLatencyClick"
      >
        <span
          v-if="effectiveLoading"
          class="loading loading-dots loading-xs text-base-content/80"
        ></span>
        <BoltIcon
          v-else-if="latency === NOT_CONNECTED || !latency"
          class="text-base-content size-3.5"
        />
        <span
          v-show="latency !== NOT_CONNECTED && !effectiveLoading"
          ref="latencyRef"
        >{{ latency }}</span>
      </component>
    </template>

    <!-- 真节点:延迟后面接「延迟 | 评分」(505+) 或带宽模式下的带宽实测(规则/路由页)。
         分隔竖线只在非 bandwidthOnly 的延迟段之后画,与上游 v0.1.511 一致 -->
    <template v-if="isTrueNode">
      <span
        v-if="!bandwidthOnly"
        class="text-base-content/40"
        aria-hidden="true"
      >|</span>
      <button
        v-if="bandwidthOnly"
        type="button"
        class="focus-visible:outline-primary flex h-full cursor-pointer items-center justify-center px-1.5 focus-visible:outline-2 disabled:cursor-default"
        :class="getColorForBandwidth(bandwidthFailText ? undefined : bandwidthValue) || 'text-base-content/60'"
        :aria-description="bandwidthFailText || (bandwidthValue != null ? `${Math.round(bandwidthValue)} Mbps` : undefined)"
        :aria-label="`${$t('nodeTipBandwidth')} · ${name}`"
        :aria-busy="bandwidthPending || undefined"
        data-node-test="bandwidth"
        @click.stop="onBandwidthClick"
      >
        <span
          v-if="bandwidthPending"
          class="loading loading-dots loading-xs"
        ></span>
        <ChartBarIcon
          v-else-if="bandwidthFailText || bandwidthValue == null"
          class="text-base-content h-3 w-3"
        />
        <template v-else>{{ Math.round(bandwidthValue) }}</template>
      </button>
      <button
        v-else
        type="button"
        class="focus-visible:outline-primary flex h-full cursor-pointer items-center justify-center px-1.5 focus-visible:outline-2 disabled:cursor-default"
        :class="scoreColor"
        :disabled="disabled || scoreBusy"
        :aria-label="`${$t('nodeScoreRefresh')} · ${name}`"
        :aria-busy="scoreBusy || undefined"
        data-node-test="score"
        @click.stop="onScoreClick"
      >
        <span
          v-if="scoreBusy"
          class="loading loading-dots loading-xs"
        ></span>
        <template v-else-if="roundedScore !== null">{{ roundedScore }}</template>
        <ScoreRefreshIcon
          v-else
          class="text-base-content h-3 w-3"
        />
      </button>
    </template>
  </component>
</template>

<script setup lang="ts">
import { NOT_CONNECTED } from '@/constant'
import { getColorForBandwidth, getColorForLatency, getColorForNodeScore } from '@/helper'
import { latencyReasonText } from '@/helper/latencyReason'
import { infoNodeOf, showNodeTip } from '@/helper/nodeTip'
import { getEffectiveTestUrl, getLatencyByName, proxyLatencyTest } from '@/store/proxies'
import { testNodeBandwidth, useBandwidth } from '@/store/bandwidth'
import { loadNodeScores, nodeScore, refreshNodeScore, scoreRefreshing, useNodeScores } from '@/store/nodeScore'
import { BoltIcon, ChartBarIcon } from '@heroicons/vue/24/outline'
import { CountUp } from 'countup.js'
import { twMerge } from 'tailwind-merge'
import { computed, getCurrentInstance, nextTick, onUnmounted, ref, watch } from 'vue'
import ScoreRefreshIcon from './ScoreRefreshIcon.vue'

type ScoreEstimate = {
  score?: number | null
  scoreStale?: boolean
  stale?: boolean
  provisional?: boolean
  state?: string
  downloadFailed?: boolean
}

const props = defineProps<{
  name?: string
  loading?: boolean
  testLabel?: string
  disabled?: boolean
  groupName?: string
  timelineName?: string
  knownNode?: boolean
  // 511:没有实时历史时用作兜底的延迟(节点质量行 / 节点信息),{ ms, hint }
  fallbackLatency?: { ms?: number; hint?: string } | null
  testBandwidthOnClick?: boolean
  bandwidthOnly?: boolean
  bandwidthEstimate?: number | null
  scoreEstimate?: ScoreEstimate | null
  // main 旧调用方(代理页 ProxyName / ProxyNodeCard)还在传这两个,等价于 scoreEstimate,保留兼容
  score?: number | null
  scoreStale?: boolean
}>()
const emit = defineEmits<{ click: [e: MouseEvent] }>()

const instance = getCurrentInstance()
const appContext = instance?.appContext ?? null

// 与上游一致:标签在页面上就订阅两份共享轮询(带宽 / 节点评分);延迟不在这里轮询
const { bandwidthMeasurements, bandwidthPendingNodes } = useBandwidth()
useNodeScores()

const infoNode = computed(() => (props.timelineName ? undefined : infoNodeOf(props.name ?? '')))
const bandwidth = computed(() => bandwidthMeasurements.value[props.name ?? ''])
const bandwidthValue = computed(() => bandwidth.value?.mbps ?? props.bandwidthEstimate ?? null)
const scoreFingerprint = computed(() => `${props.name ?? ''}|${props.score ?? ''}|${props.scoreStale ?? ''}|${props.scoreEstimate?.score ?? ''}|${props.scoreEstimate?.scoreStale ?? ''}`)
const scoreInfo = computed<ScoreEstimate | null>(() => {
  // 先读共享评分表(为保证响应性触发一次 nodeScore)
  void scoreFingerprint.value
  const shared = nodeScore(props.name)
  if (shared) {
    return {
      score: shared.score,
      scoreStale: shared.stale === true,
      provisional: shared.provisional,
      state: shared.state,
      downloadFailed: shared.downloadFailed,
    }
  }
  if (props.scoreEstimate != null) return props.scoreEstimate
  if (props.score !== undefined) return { score: props.score, scoreStale: props.scoreStale }
  return null
})
const roundedScore = computed(() =>
  scoreInfo.value?.score != null && Number.isFinite(scoreInfo.value.score)
    ? Math.round(scoreInfo.value.score)
    : null,
)
const scoreBusy = computed(
  () =>
    !!(
      scoreRefreshing.value[props.name ?? ''] ||
      bandwidth.value?.pending ||
      bandwidthPendingNodes.value[props.name ?? '']
    ),
)
const scoreColor = computed(() => {
  if (scoreBusy.value) return 'text-base-content/60'
  if (roundedScore.value !== null) {
    return getColorForNodeScore(roundedScore.value, scoreInfo.value?.scoreStale === true)
  }
  if (scoreInfo.value?.state === 'down' && !scoreInfo.value?.scoreStale) return 'text-high-latency'
  return 'text-base-content/60'
})

const isTrueNode = computed(() => !!(infoNode.value || props.knownNode))
const openTip = (e: Event, initialTab: 'latency' | 'bandwidth' | 'score') => {
  showNodeTip(
    e,
    { name: props.name ?? '', groupName: props.groupName, timelineName: props.timelineName },
    appContext,
    {
      rich: isTrueNode.value,
      initialTab,
      testable: !!infoNode.value && !props.disabled,
    },
  )
}
const onRootEnter = (e: Event) => {
  openTip(e, props.bandwidthOnly ? 'bandwidth' : 'latency')
}
const onRootClick = (e: MouseEvent) => {
  if (isTrueNode.value) {
    e.stopPropagation()
    return
  }
  if (!latencyDisabled.value) emit('click', e)
}

// 点内层延迟段:父组件自己接了 @click 就把事件交回去(OutboundPicker / 节点卡的手动测速),
// 否则就地重测这个节点的延迟,再强刷一次节点评分
const latencyBusy = ref(false)
const effectiveLoading = computed(() => props.loading || latencyBusy.value)
const fallbackMs = computed(() => {
  if (typeof props.fallbackLatency === 'number') return props.fallbackLatency
  return props.fallbackLatency?.ms
})
const latencyDisabled = computed(() => (props.disabled && !fallbackMs.value) || effectiveLoading.value)
const latency = computed(() => {
  if (props.fallbackLatency) return fallbackMs.value ?? NOT_CONNECTED
  return getLatencyByName(props.name ?? '', props.groupName)
})
const onLatencyClick = async (e: MouseEvent) => {
  if (!isTrueNode.value) return
  e.stopPropagation()
  if (latencyDisabled.value) return
  if (instance?.vnode.props?.onClick) {
    emit('click', e)
    return
  }
  latencyBusy.value = true
  try {
    await proxyLatencyTest(props.name ?? '', getEffectiveTestUrl(props.name ?? '', props.groupName), props.groupName)
    await loadNodeScores(true)
  } catch {
  } finally {
    latencyBusy.value = false
  }
}

const bandwidthPending = computed(
  () => !!bandwidth.value?.pending || !!bandwidthPendingNodes.value[props.name ?? ''],
)
const bandwidthFailText = computed(() =>
  !bandwidthPending.value && (bandwidth.value?.error || bandwidth.value?.failed)
    ? latencyReasonText(bandwidth.value?.reason || 'error')
    : '',
)
const pointerTypeOf = (e: MouseEvent) => (e as MouseEvent & { pointerType?: string }).pointerType
const onBandwidthClick = (e: MouseEvent) => {
  const show = props.bandwidthOnly || e.detail === 0 || pointerTypeOf(e) === 'touch'
  if (show) openTip(e, 'bandwidth')
  if (!show || props.testBandwidthOnClick) void testNodeBandwidth(props.name ?? '')
}
const onScoreClick = (e: MouseEvent) => {
  const show = e.detail === 0 || pointerTypeOf(e) === 'touch'
  if (show) openTip(e, 'score')
  if (!show || props.testBandwidthOnClick) void refreshNodeScore(props.name ?? '', props.groupName)
}

const latencyColor = computed(() => getColorForLatency(latency.value))
const rootTag = computed(() => (!isTrueNode.value && props.testLabel ? 'button' : 'div'))
const rootClass = computed(() =>
  twMerge(
    'latency-tag bg-base-100 flex h-5 w-10 cursor-pointer items-center justify-center rounded-xl text-xs select-none',
    latencyColor.value,
    isTrueNode.value && 'w-auto shrink-0 whitespace-nowrap',
    !isTrueNode.value &&
      props.testLabel &&
      'focus-visible:outline-primary shrink-0 focus-visible:outline-2 focus-visible:outline-offset-2 disabled:cursor-default [&>*]:pointer-events-none',
  ),
)

// 数值滚动动画(与上游一致 0.4s);bandwidthOnly 不显示延迟段,不启动
let countUp: CountUp | null = null
const latencyRef = ref<HTMLElement>()
watch(latency, (value, oldValue) => {
  if (props.bandwidthOnly) return
  if (countUp) {
    countUp.update(value)
  } else {
    nextTick(() => {
      if (!latencyRef.value) return
      countUp = new CountUp(latencyRef.value, value, {
        duration: 0.4,
        separator: '',
        enableScrollSpy: false,
        startVal: oldValue,
      })
      countUp.update(value)
    })
  }
})
onUnmounted(() => {
  countUp = null
})
</script>
