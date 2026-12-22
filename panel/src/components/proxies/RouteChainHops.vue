<template>
  <template
    v-for="(item, index) in split.hops"
    :key="`${item}-${index}`"
  >
    <ArrowRightCircleIcon
      v-if="index > 0"
      :class="arrowClass"
    />
    <ProxyName
      :name="item"
      :wrap="wrap"
      :class="nameClass"
      :hide-bandwidth="plain"
      :show-latency="showLatency"
    />
  </template>
  <template v-if="split.target">
    <ArrowRightCircleIcon
      v-if="split.hops.length"
      :class="arrowClass"
    />
    <span
      v-tip="plain ? undefined : $t('chainUpstreamLayerTip')"
      class="badge badge-ghost badge-xs shrink-0"
    >{{ $t('chainUpstreamLayer') }}</span>
    <template
      v-for="(item, index) in split.upstream"
      :key="`up-${item}-${index}`"
    >
      <ArrowRightCircleIcon
        v-if="index > 0"
        :class="arrowClass"
      />
      <ProxyName
        :name="item"
        :wrap="wrap"
        :class="nameClass"
        :hide-bandwidth="plain"
        :show-latency="showLatency"
      />
    </template>
    <template v-if="!hideTarget">
      <ArrowRightCircleIcon
        v-tip="plain ? undefined : $t('chainTargetTip')"
        :class="arrowClass"
      />
      <ProxyName
        :name="split.target"
        :wrap="wrap"
        :class="nameClass"
        :hide-bandwidth="plain"
        :show-latency="showLatency"
      />
    </template>
  </template>
</template>

<script setup lang="ts">
import { splitChainHops } from '@/store/proxies'
import { ArrowRightCircleIcon } from '@heroicons/vue/24/outline'
import { computed } from 'vue'
import ProxyName from './ProxyName.vue'

const props = withDefaults(
  defineProps<{
    chain: string[]
    nameClass?: string
    arrowClass?: string
    plain?: boolean
    showLatency?: boolean
    wrap?: boolean
    hideTarget?: boolean
  }>(),
  { nameClass: '', arrowClass: 'h-4 w-4 shrink-0', hideTarget: false, plain: false, showLatency: false, wrap: false },
)
const split = computed(() => splitChainHops(props.chain))
</script>
