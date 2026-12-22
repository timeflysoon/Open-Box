<template>
  <div class="flex flex-col gap-0">
    <template v-if="isFailover">
      <FailoverStatusBar :group-name="name" />
      <FailoverLaneCards
        :group-name="name"
        :selected-lane-id="selectedLaneId"
        @select="(laneId) => (pickedLaneId = laneId)"
      />
      <div
        v-if="selectedLaneId"
        class="border-base-300/60 mt-[var(--app-card-space)] border-t pt-[var(--app-card-space)]"
      >
        <FailoverLaneDetail
          :group-name="name"
          :lane-id="selectedLaneId"
        />
      </div>
    </template>
    <template v-else>
      <ProxyChainLayers
        v-if="chainMembers.length"
        :group-name="name"
        :now="proxyGroup?.now ?? ''"
        :chain-members="chainMembers"
        :count="count"
        :flush-bottom="!normalMembers.length"
      />
      <div
        v-if="chainMembers.length && normalMembers.length"
        class="border-base-300/55 mb-[var(--app-card-space)] border-t"
      />
      <Component
        :is="groupProxiesByProvider ? ProxiesByProvider : ProxiesContent"
        v-if="normalMembers.length"
        :name="name"
        :now="proxyGroup?.now ?? ''"
        :render-all="renderAll"
        :render-proxies="normalMembers"
      />
    </template>
    <ProxyPenetrationSection :group-name="name" />
  </div>
</template>

<script setup lang="ts">
import {
  failoverCurrentLaneId,
  failoverLanesOf,
  isFailoverGroup,
} from '@/store/openboxFailover'
import { nodeUpstreams } from '@/store/openboxSiteSets'
import { proxyMap } from '@/store/proxies'
import { groupProxiesByProvider } from '@/store/settings'
import { computed, ref } from 'vue'
import FailoverLaneCards from './FailoverLaneCards.vue'
import FailoverLaneDetail from './FailoverLaneDetail.vue'
import FailoverStatusBar from './FailoverStatusBar.vue'
import ProxiesByProvider from './ProxiesByProvider.vue'
import ProxiesContent from './ProxiesContent.vue'
import ProxyChainLayers from './ProxyChainLayers.vue'
import ProxyPenetrationSection from './ProxyPenetrationSection.vue'

const props = defineProps<{
  name: string
  renderProxies: string[]
  count: string
  renderAll?: boolean
}>()

const proxyGroup = computed(() => proxyMap.value[props.name])
const isFailover = computed(() => isFailoverGroup(props.name))
const chainNodeNames = computed(() => new Set(nodeUpstreams.value.keys()))
const chainMembers = computed(() => {
  const now = proxyGroup.value?.now
  if (!now || !chainNodeNames.value.has(now) || !props.renderProxies.includes(now)) return []
  return props.renderProxies.filter((name) => chainNodeNames.value.has(name))
})
const normalMembers = computed(() =>
  chainMembers.value.length ? props.renderProxies.filter((name) => !chainNodeNames.value.has(name)) : props.renderProxies,
)
const pickedLaneId = ref<string | null>(null)
const selectedLaneId = computed(() => {
  const lanes = isFailover.value ? failoverLanesOf(props.name, proxyMap.value) ?? [] : []
  if (pickedLaneId.value && lanes.some((lane) => lane.id === pickedLaneId.value)) return pickedLaneId.value
  return failoverCurrentLaneId(props.name, lanes, proxyGroup.value?.now) ?? lanes[0]?.id ?? null
})
</script>
