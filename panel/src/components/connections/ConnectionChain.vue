<template>
  <div
    v-if="routingPolicy || ordered.length"
    class="flex min-w-0 max-w-full items-center gap-1 overflow-hidden"
    :class="wrap ? 'flex-wrap' : 'whitespace-nowrap'"
  >
    <template v-if="wrap">
      <div
        v-if="routingPolicy"
        class="flex min-w-0 max-w-full shrink-0 items-center gap-1"
      >
        <ProxyName
          :name="routingPolicy"
          wrap
          hide-bandwidth
        />
        <span
          v-if="ordered.length"
          class="text-base-content/60 shrink-0"
          aria-hidden="true"
        >·</span>
      </div>
      <div
        v-for="(name, index) in ordered"
        :key="`${index}-${name}`"
        class="flex min-w-0 max-w-full shrink-0 items-center gap-1"
      >
        <ArrowRightCircleIcon
          v-if="index > 0"
          class="size-4 shrink-0"
        />
        <ProxyName
          :name="name"
          wrap
          :show-latency="showLatency"
          :hide-bandwidth="!showLatency"
        />
      </div>
    </template>
    <template v-else>
      <template v-if="routingPolicy">
        <ProxyName
          :name="routingPolicy"
          hide-bandwidth
          class="overflow-hidden"
        />
        <span
          v-if="ordered.length"
          class="text-base-content/60 shrink-0"
          aria-hidden="true"
        >·</span>
      </template>
      <template
        v-for="(name, index) in ordered"
        :key="`${index}-${name}`"
      >
        <ArrowRightCircleIcon
          v-if="index > 0"
          class="size-4 shrink-0"
        />
        <ProxyName
          :name="name"
          hide-bandwidth
          class="overflow-hidden"
        />
        <LatencyTag
          v-if="showLatency && isLeafNode(name)"
          :name="name"
          test-bandwidth-on-click
        />
      </template>
    </template>
  </div>
  <span v-else>—</span>
</template>

<script setup lang="ts">
import LatencyTag from '@/components/proxies/LatencyTag.vue'
import ProxyName from '@/components/proxies/ProxyName.vue'
import { PROXY_CHAIN_DIRECTION } from '@/constant'
import { infoNodeOf } from '@/helper/nodeTip'
import { proxyChainDirection } from '@/store/settings'
import { ArrowRightCircleIcon } from '@heroicons/vue/24/outline'
import { computed } from 'vue'

const props = withDefaults(
  defineProps<{
    names: string[]
    routingPolicy?: string
    wrap?: boolean
    showLatency?: boolean
  }>(),
  { showLatency: true },
)

// 511 _L():按「代理链方向」设置排序(正向时倒过来)
const ordered = computed(() =>
  proxyChainDirection.value === PROXY_CHAIN_DIRECTION.REVERSE
    ? props.names
    : [...props.names].reverse(),
)
// 511 ux():只给普通叶子节点单独挂延迟标签(组 / 内置出站不挂)
const isLeafNode = (name: string) => Boolean(infoNodeOf(name))
</script>
