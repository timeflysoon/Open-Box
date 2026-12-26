<template>
  <div
    v-if="lane"
    ref="rootRef"
    class="pb-0"
    @contextmenu.prevent.stop="handlerLatencyTest"
  >
    <div
      class="cursor-pointer overflow-hidden"
      @click="toggleCollapsed"
    >
      <div
        v-if="largeProxyGroupIcon"
        class="relative flex items-center gap-[var(--app-card-space)]"
      >
        <div
          v-if="iconUrl"
          class="flex shrink-0 items-center justify-center overflow-visible"
        >
          <ProxyIcon
            :icon="iconUrl"
            :size="titleIconSize"
            :scale="lane.iconScale"
            :margin="0"
          />
        </div>
        <div class="flex min-w-0 flex-1 flex-col gap-1">
          <div class="flex min-w-0 items-center gap-1">
            <span class="shrink-0 text-base">{{ lane.label }}</span>
            <span class="text-base-content/60 min-w-0 truncate text-xs"
              >{{ modeText }} ({{ nodeStats.valid }}/{{ nodeStats.total }})</span
            >
          </div>
          <div class="text-base-content/80 flex w-full items-center">
            <div class="flex min-w-0 flex-1 items-center gap-1 truncate pr-3 text-sm">
              <ProxyName
                v-if="lane.kernelNow"
                :name="lane.kernelNow"
                hide-bandwidth
                class="text-base-content/80 text-xs md:text-sm"
              />
              <span
                v-else
                class="text-base-content/50 text-xs"
                >{{ $t('failoverLaneEmpty') }}</span
              >
            </div>
          </div>
        </div>
        <div class="flex w-16 shrink-0 flex-col items-end gap-2 self-stretch">
          <LatencyTag
            :class="twMerge('bg-base-200/50 hover:bg-base-200 z-10')"
            :loading="isLatencyTesting"
            :name="lane.kernelNow ?? undefined"
            :group-name="lane.subTag ?? groupName"
            @click.stop="handlerLatencyTest"
          />
          <div class="text-base-content/80 mt-auto w-full text-right text-xs">
            {{ prettyBytesHelper(downloadTotal) }}/s
          </div>
        </div>
      </div>
      <template v-else>
        <div class="relative flex items-center gap-2">
          <div class="flex min-w-0 flex-1 items-center gap-1">
            <div class="flex shrink-0 items-center">
              <ProxyIcon
                v-if="iconUrl"
                :icon="iconUrl"
                :size="proxyGroupIconSize"
                :scale="lane.iconScale"
                :margin="proxyGroupIconMargin"
              />
              <span>{{ lane.label }}</span>
            </div>
            <span class="text-base-content/60 ml-1 min-w-0 truncate text-xs"
              >{{ modeText }} ({{ nodeStats.valid }}/{{ nodeStats.total }})</span
            >
          </div>
          <LatencyTag
            :class="twMerge('bg-base-200/50 hover:bg-base-200 z-10')"
            :loading="isLatencyTesting"
            :name="lane.kernelNow ?? undefined"
            :group-name="lane.subTag ?? groupName"
            @click.stop="handlerLatencyTest"
          />
        </div>
        <div class="text-base-content/80 mt-1.5 flex items-center gap-2">
          <div class="flex min-w-0 flex-1 items-center gap-1 truncate text-sm">
            <ProxyName
              v-if="lane.kernelNow"
              :name="lane.kernelNow"
              hide-bandwidth
              class="text-base-content/80 text-xs md:text-sm"
            />
            <span
              v-else
              class="text-base-content/50 text-xs"
              >{{ $t('failoverLaneEmpty') }}</span
            >
          </div>
          <div class="min-w-12 shrink-0 text-right text-xs">
            {{ prettyBytesHelper(downloadTotal) }}/s
          </div>
        </div>
      </template>
      <div v-if="!expanded && renderProxies.length">
        <ProxyPreview
          :nodes="renderProxies"
          :now="lane.kernelNow ?? ''"
          :group-name="lane.subTag ?? groupName"
          :relaxed-dots-spacing="true"
        />
      </div>
    </div>
    <div
      v-if="expanded && renderProxies.length"
      v-ease-height="[expanded]"
      class="pt-[var(--app-card-space)]"
    >
      <ProxyNodeList
        :nodes="renderProxies"
        :member-count="renderProxies.length"
        :selected="lane.kernelNow ?? ''"
      >
        <template #default="{ node, autoScroll }">
          <ProxyNodeCard
            :auto-scroll="autoScroll"
            :name="node"
            :group-name="lane.subTag ?? groupName"
            :active="node === lane.kernelNow"
            @click="handlerSelectNode(node)"
          />
        </template>
      </ProxyNodeList>
    </div>
  </div>
</template>

<script setup lang="ts">
import { useGroupNodeStats } from '@/composables/groupNodeStats'
import { useRenderProxies } from '@/composables/renderProxies'
import { vEaseHeight } from '@/directives/easeHeight'
import { anchorScroll } from '@/helper/cardScrollAnchor'
import { iconUrlFor } from '@/helper/iconUrl'
import { prettyBytesHelper } from '@/helper/utils'
import { chainDownloadSpeed } from '@/store/connections'
import { loadNodeScores } from '@/store/nodeScore'
import { failoverLanesOf, watchFailoverStatus } from '@/store/openboxFailover'
import {
  getEffectiveTestUrl,
  handlerProxySelect,
  proxyGroupLatencyTest,
  proxyLatencyTest,
  proxyMap,
} from '@/store/proxies'
import {
  collapseGroupMap,
  largeProxyGroupIcon,
  proxyGroupIconMargin,
  proxyGroupIconSize,
} from '@/store/settings'
import { twMerge } from 'tailwind-merge'
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import LatencyTag from './LatencyTag.vue'
import ProxyIcon from './ProxyIcon.vue'
import ProxyName from './ProxyName.vue'
import ProxyNodeCard from './ProxyNodeCard.vue'
import ProxyNodeList from './ProxyNodeList.vue'
import ProxyPreview from './ProxyPreview.vue'

const props = withDefaults(
  defineProps<{
    groupName: string
    laneId: string
    collapseKey?: string
    defaultExpanded?: boolean
  }>(),
  { collapseKey: '', defaultExpanded: true },
)
const { t } = useI18n()
const rootRef = ref<HTMLElement>()
const lanes = computed(() => failoverLanesOf(props.groupName, proxyMap.value) ?? [])
const lane = computed(() => lanes.value.find((l) => l.id === props.laneId) ?? null)
const iconUrl = computed(() => iconUrlFor(lane.value?.icon))
const titleIconSize = computed(() => Math.max(proxyGroupIconSize.value, 46))
const modeText = computed(() => {
  const l = lane.value
  if (!l) return ''
  if (!l.valid.length) return t('failoverModeEmpty')
  if (l.valid.length === 1) return t('failoverModeSingle')
  return t(l.manual ? 'failoverModeManual' : 'failoverModeAuto')
})

const collapseKey = computed(
  () => props.collapseKey || `penetration-lane:${props.groupName}:${props.laneId}`,
)
const expanded = computed({
  get: () => collapseGroupMap.value[collapseKey.value] ?? props.defaultExpanded,
  set: (value: boolean) => {
    collapseGroupMap.value[collapseKey.value] = value
  },
})
const toggleCollapsed = () => {
  const release = anchorScroll(rootRef.value ?? null, { durationMs: 320 })
  expanded.value = !expanded.value
  release?.()
}

const validNodes = computed(() => lane.value?.valid ?? [])
const renderGroupName = computed(() => lane.value?.subTag ?? props.groupName)
const { renderProxies } = useRenderProxies(validNodes, renderGroupName.value)
const nodeStats = useGroupNodeStats(validNodes, props.groupName)
const downloadTotal = computed(() => {
  const key = lane.value?.subTag ?? lane.value?.kernelNow
  return key ? (chainDownloadSpeed.value.get(key) ?? 0) : 0
})

const isLatencyTesting = ref(false)
const handlerLatencyTest = async () => {
  const l = lane.value
  if (isLatencyTesting.value || !l) return
  isLatencyTesting.value = true
  try {
    if (l.subTag) await proxyGroupLatencyTest(l.subTag)
    else if (l.kernelNow)
      await proxyLatencyTest(l.kernelNow, getEffectiveTestUrl(l.kernelNow, props.groupName), props.groupName)
    void loadNodeScores(true)
  } finally {
    isLatencyTesting.value = false
  }
}
const handlerSelectNode = (node: string) => {
  const l = lane.value
  if (!l?.manual || !l.subTag) return
  void handlerProxySelect(l.subTag, node)
}

let release: (() => void) | null = null
onMounted(() => {
  release = watchFailoverStatus()
})
onBeforeUnmount(() => {
  release?.()
})
</script>
