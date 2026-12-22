<template>
  <div class="flex min-w-0 items-center select-text">
    <ProxyIcon
      v-if="icon"
      :icon="icon"
      :margin="iconMargin"
      :size="iconSize"
      :scale="node?.iconScale"
    />
    <span
      class="min-w-0"
      :class="wrap ? 'whitespace-normal [overflow-wrap:anywhere]' : 'truncate'"
    >{{ displayName }}</span>
    <LatencyTag
      v-if="showPill && !hideBandwidth"
      class="ml-1"
      :name="name"
      :group-name="groupName"
      :bandwidth-only="tagBandwidthOnly"
      :test-bandwidth-on-click="showLatency"
    />
  </div>
</template>

<script setup lang="ts">
import { outboundDisplayName, proxyMap } from '@/store/proxies'
import { computed } from 'vue'
import LatencyTag from './LatencyTag.vue'
import ProxyIcon from './ProxyIcon.vue'

const props = withDefaults(
  defineProps<{
    name: string
    iconSize?: number
    iconMargin?: number
    hideBandwidth?: boolean
    showLatency?: boolean
    // main 旧调用方(规则页)的写法:按带宽模式显示延迟药丸;511 新写法用 showLatency 取反
    bandwidthOnly?: boolean
    wrap?: boolean
    groupName?: string
  }>(),
  { iconSize: 16, iconMargin: 4 },
)

const node = computed(() => proxyMap.value[props.name])
const displayName = computed(() => outboundDisplayName(props.name))
const icon = computed(() => node.value?.icon)
const NON_NODE_TYPES = new Set(['direct', 'reject', 'block', 'dns', 'pass', 'compatible', 'rejectdrop', 'selector', 'urltest', 'fallback', 'loadbalance', 'smart'])
const showPill = computed(() => {
  const proxy = proxyMap.value[props.name]
  if (!proxy) return true
  if (proxy.all?.length) return false
  return !NON_NODE_TYPES.has(String(proxy.type || '').toLowerCase())
})
const tagBandwidthOnly = computed(() => (props.bandwidthOnly !== undefined ? props.bandwidthOnly : !props.showLatency))
</script>
