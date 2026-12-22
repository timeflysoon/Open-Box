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
      :bandwidth-only="!showLatency"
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
  // 511 ux():只给普通叶子节点挂延迟 / 带宽胶囊;找不到的节点(模块名、已删除出站)、组、内置出站都不挂
  if (!proxy?.type) return false
  if (proxy.all?.length) return false
  return !NON_NODE_TYPES.has(String(proxy.type || '').toLowerCase())
})
</script>
