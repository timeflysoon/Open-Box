<template>
  <div
    v-if="currentNode || isLoadBalance"
    class="flex min-w-0 items-center gap-1"
    :class="wrap ? 'flex-wrap' : 'overflow-hidden whitespace-nowrap'"
  >
    <template v-if="currentNode">
      <LockClosedIcon
        v-if="isFixed"
        class="h-4 w-4 shrink-0 outline-none"
        @mouseenter="onFixedEnter"
      />
      <RouteChainHops
        :chain="routeNames"
        :hide-target="embedded"
        :plain="plain"
        :wrap="wrap"
        name-class="text-base-content/80 text-xs md:text-sm"
      />
      <span
        v-if="lbUsage?.recent"
        class="text-base-content/60 shrink-0 text-xs"
        >{{ $t('loadBalanceRecentConnection') }}</span
      >
      <span
        v-else-if="lbUsage && lbUsage.activeNodes > 1"
        class="text-base-content/60 shrink-0 text-xs"
        >{{ $t('loadBalanceActiveNodes', { count: lbUsage.activeNodes }) }}</span
      >
      <ExclamationTriangleIcon
        v-if="isStale"
        class="text-warning h-4 w-4 shrink-0"
        @mouseenter="onStaleEnter"
      />
    </template>
    <template v-else>
      <CheckCircleIcon class="h-4 w-4 shrink-0" />
      <span class="text-base-content/80 text-xs md:text-sm">{{ $t('loadBalance') }}</span>
    </template>
  </div>
</template>

<script setup lang="ts">
import { groupTypeLabelKey } from '@/helper/proxyGroupType'
import { useTooltip } from '@/helper/tooltip'
import { isFailoverGroup } from '@/store/openboxFailover'
import {
  getLoadBalanceUsage,
  getProxyCurrentNode,
  getProxyRouteChain,
  isUrlTestGroupStale,
  proxyMap,
} from '@/store/proxies'
import { CheckCircleIcon, ExclamationTriangleIcon, LockClosedIcon } from '@heroicons/vue/24/outline'
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import RouteChainHops from './RouteChainHops.vue'

const props = defineProps<{
  name: string
  plain?: boolean
  wrap?: boolean
  includeSelf?: boolean
  embedded?: boolean
  nowOverride?: string
  blocked?: boolean
  balanceGroupName?: string
}>()
const { t } = useI18n()
const { showTip } = useTooltip()
const proxyGroup = computed(() => proxyMap.value[props.name])
const isLoadBalance = computed(
  () => !props.blocked && proxyGroup.value?.type?.toLowerCase() === 'loadbalance',
)
const currentNode = computed(() =>
  props.nowOverride !== undefined ? (props.nowOverride ?? '') : getProxyCurrentNode(props.name),
)
const lbUsage = computed(() => {
  if (props.blocked) return undefined
  const group = props.balanceGroupName !== undefined ? props.balanceGroupName : props.name
  return group ? getLoadBalanceUsage(group) : undefined
})
const isFixed = computed(() =>
  Boolean(proxyGroup.value?.fixed && proxyGroup.value.fixed === proxyGroup.value.now),
)
const routeNames = computed(() => {
  const current = currentNode.value
  if (!current) return []
  const chain = props.embedded ? [current] : getProxyRouteChain(props.name)
  const base = chain.length > 0 ? chain : [current]
  if (!props.includeSelf || base[0] === props.name) return base
  return [props.name, ...base]
})
const isStale = computed(() => {
  if (props.blocked) return false
  const group = props.balanceGroupName !== undefined ? props.balanceGroupName : props.name
  return group ? isUrlTestGroupStale(group) : false
})
const typeName = computed(() => {
  const type = proxyGroup.value?.type || ''
  const key = groupTypeLabelKey(type, isFailoverGroup(props.name))
  return key ? t(key) : type
})
const onStaleEnter = (e: Event) => {
  if (!props.plain) showTip(e, t('urlTestStaleTip'), { delay: [300, 0] })
}
const onFixedEnter = (e: Event) => {
  if (!props.plain) showTip(e, t('tipForFixed', { type: typeName.value }), { delay: [500, 0] })
}
</script>
