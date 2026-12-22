<template>
  <ConnectionChain
    :names="nodeChains"
    :routing-policy="policy"
    :wrap="!singleLine"
    :class="singleLine && 'w-max max-w-none!'"
  />
</template>

<script setup lang="ts">
import ConnectionChain from '@/components/connections/ConnectionChain.vue'
import { getConnectionNodeChains, getConnectionRoutingPolicy } from '@/helper'
import type { Connection } from '@/types'
import { computed } from 'vue'

// 511 LogOutboundChain:日志里只有出站链数组,节点链 / 分流策略的拆分规则与连接页一致
const props = defineProps<{ chains?: string[]; singleLine?: boolean }>()
const fake = computed(() => ({ chains: props.chains ?? [] }) as Connection)
const nodeChains = computed(() => getConnectionNodeChains(fake.value))
const policy = computed(() => getConnectionRoutingPolicy(fake.value))
</script>
