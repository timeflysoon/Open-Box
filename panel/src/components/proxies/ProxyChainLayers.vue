<template>
  <div
    v-ease-height="[targetExpanded]"
    class="pb-0"
  >
    <template v-if="upstreamName">
      <template v-if="upstreamIsGroup">
        <ProxyEmbeddedGroup
          :name="upstreamName"
          :collapse-key="upstreamCollapseKey"
          :penetration-key-prefix="collapseKeyPrefix ? upstreamCollapseKey : undefined"
          :default-expanded="defaultExpanded"
          :selected-lane-id="selectedUpstreamLaneId"
          @lane-change="(laneId) => setLaneSelection(upstreamName, laneId)"
        />
        <template v-if="selectedUpstreamLaneId">
          <div class="border-base-300/60 my-[var(--app-card-space)] border-t" />
          <FailoverLaneDetail
            :key="`${upstreamName}:${selectedUpstreamLaneId}`"
            :group-name="upstreamName"
            :lane-id="selectedUpstreamLaneId"
            :collapse-key="
              collapseKeyPrefix
                ? `${collapseKeyPrefix}:chain-lane:${upstreamName}:${selectedUpstreamLaneId}`
                : undefined
            "
            :default-expanded="defaultExpanded"
          />
        </template>
      </template>
      <div
        v-else-if="upstreamProxy"
        class="relative flex items-center gap-2"
        @contextmenu.prevent.stop="handlerUpstreamLatencyTest"
      >
        <div class="flex min-w-0 flex-1 items-center gap-1.5">
          <span class="badge badge-ghost badge-xs shrink-0">{{ $t('chainUpstreamLayer') }}</span>
          <ProxyName
            :name="upstreamName"
            hide-bandwidth
            :icon-size="proxyGroupIconSize"
            :icon-margin="proxyGroupIconMargin"
          />
          <span
            v-if="upstreamType"
            class="text-base-content/60 shrink-0 text-xs"
            >{{ upstreamType }}</span
          >
        </div>
        <div class="flex shrink-0 items-center gap-2">
          <span class="text-base-content/80 text-xs tabular-nums"
            >{{ prettyBytesHelper(upstreamDownload) }}/s</span
          >
          <LatencyTag
            :class="twMerge('bg-base-200/50 hover:bg-base-200 z-10')"
            :loading="upstreamLatencyTesting"
            :name="upstreamName"
            @click.stop="handlerUpstreamLatencyTest"
          />
        </div>
      </div>
      <div
        v-else
        class="text-base-content/60 flex items-center gap-1.5 text-xs"
      >
        <span class="badge badge-ghost badge-xs shrink-0">{{ $t('chainUpstreamLayer') }}</span>
        <span class="min-w-0 truncate">{{
          $t('chainProxyUpstreamMissing', { name: upstreamName })
        }}</span>
      </div>
    </template>
    <div
      v-if="upstreamName"
      class="border-base-300/60 my-[var(--app-card-space)] border-t"
    />
    <div
      ref="targetHeaderRef"
      class="cursor-pointer overflow-hidden"
      @click="toggleTarget"
    >
      <div
        v-if="largeProxyGroupIcon"
        class="relative flex items-center gap-[var(--app-card-space)]"
      >
        <div
          v-if="targetGroup?.icon"
          class="flex shrink-0 items-center justify-center overflow-visible"
        >
          <ProxyIcon
            :icon="targetGroup.icon"
            :size="titleIconSize"
            :scale="targetGroup.iconScale"
            :margin="0"
          />
        </div>
        <div class="flex min-w-0 flex-1 flex-col gap-1">
          <div class="flex min-w-0 items-center gap-1">
            <span class="shrink-0 text-base">{{ targetDisplayName }}</span>
            <span class="text-base-content/60 min-w-0 flex-1 truncate text-xs"
              >{{ targetType }} ({{ count }})</span
            >
          </div>
          <div class="text-base-content/80 flex w-full items-center">
            <div class="flex min-w-0 flex-1 items-center gap-1 truncate pr-3 text-sm">
              <ProxyName
                :name="now"
                hide-bandwidth
                class="text-base-content/80 text-xs md:text-sm"
              />
            </div>
          </div>
        </div>
        <div class="flex w-16 shrink-0 flex-col items-end gap-2 self-stretch">
          <LatencyTag
            :class="twMerge('bg-base-200/50 hover:bg-base-200 z-10')"
            :loading="targetLatencyTesting"
            :name="now"
            :group-name="groupName"
            :timeline-name="derivedTag || groupName"
            @click.stop="handlerTargetLatencyTest"
          />
          <div class="text-base-content/80 mt-auto w-full text-right text-xs">
            {{ prettyBytesHelper(targetDownload) }}/s
          </div>
        </div>
      </div>
      <template v-else>
        <div class="relative flex items-center gap-2">
          <div class="flex flex-1 items-center gap-1">
            <ProxyName
              :name="groupName"
              :icon-size="proxyGroupIconSize"
              :icon-margin="proxyGroupIconMargin"
            />
            <span class="text-base-content/60 ml-1 text-xs">{{ targetType }} ({{ count }})</span>
          </div>
          <LatencyTag
            :class="twMerge('bg-base-200/50 hover:bg-base-200 z-10')"
            :loading="targetLatencyTesting"
            :name="now"
            :group-name="groupName"
            :timeline-name="derivedTag || groupName"
            @click.stop="handlerTargetLatencyTest"
          />
        </div>
        <div class="text-base-content/80 mt-1.5 flex items-center gap-2">
          <div class="flex min-w-0 flex-1 items-center gap-1 truncate text-sm">
            <ProxyName
              :name="now"
              hide-bandwidth
              class="text-base-content/80 text-xs md:text-sm"
            />
          </div>
          <div class="min-w-12 shrink-0 text-right text-xs">
            {{ prettyBytesHelper(targetDownload) }}/s
          </div>
        </div>
      </template>
      <div
        v-if="!targetExpanded"
        :class="flushBottom ? 'pb-0' : 'pb-[var(--app-card-space)]'"
      >
        <ProxyPreview
          :nodes="sortedChainMembers"
          :now="now"
          :group-name="groupName"
          :balance-group-name="derivedTag"
          :relaxed-dots-spacing="true"
        />
      </div>
    </div>
    <div
      v-if="targetExpanded"
      :class="['pt-[var(--app-card-space)]', flushBottom ? 'pb-0' : 'pb-[var(--app-card-space)]']"
    >
      <ProxyNodeList
        :nodes="sortedChainMembers"
        :member-count="sortedChainMembers.length"
        :selected="now"
      >
        <template #default="{ node, autoScroll }">
          <ProxyNodeCard
            :auto-scroll="autoScroll"
            :name="node"
            :group-name="groupName"
            :balance-group-name="derivedTag"
            :active="node === now"
            :unlock-state="unlockPolicyName ? unlockPolicyMatchState(unlockPolicyName, node) : null"
            @click.stop="selectNode(node)"
          />
        </template>
      </ProxyNodeList>
    </div>
  </div>
</template>

<script setup lang="ts">
import { vEaseHeight } from '@/directives/easeHeight'
import { anchorScroll } from '@/helper/cardScrollAnchor'
import { groupTypeLabelKey } from '@/helper/proxyGroupType'
import { prettyBytesHelper } from '@/helper/utils'
import { chainDownloadSpeed } from '@/store/connections'
import { loadNodeScores } from '@/store/nodeScore'
import { failoverCurrentLaneId, failoverLanesOf, isFailoverGroup } from '@/store/openboxFailover'
import { unlockPolicyMatchState } from '@/store/openboxPolicyState'
import { nodeUpstreams } from '@/store/openboxSiteSets'
import {
  handlerProxySelect,
  outboundDisplayName,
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
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import FailoverLaneDetail from './FailoverLaneDetail.vue'
import LatencyTag from './LatencyTag.vue'
import ProxyEmbeddedGroup from './ProxyEmbeddedGroup.vue'
import ProxyIcon from './ProxyIcon.vue'
import ProxyName from './ProxyName.vue'
import ProxyNodeCard from './ProxyNodeCard.vue'
import ProxyNodeList from './ProxyNodeList.vue'
import ProxyPreview from './ProxyPreview.vue'

const props = withDefaults(
  defineProps<{
    groupName: string
    now: string
    chainMembers: string[]
    count: string
    flushBottom?: boolean
    unlockPolicyName?: string
    derivedTag?: string
    collapseKeyPrefix?: string
    defaultExpanded?: boolean
  }>(),
  { flushBottom: false, collapseKeyPrefix: '', defaultExpanded: true },
)
const emit = defineEmits<{ select: [nodeName: string] }>()
const { t } = useI18n()
const sortedChainMembers = computed(() => {
  if (!props.unlockPolicyName) return props.chainMembers
  const matched: string[] = []
  const rest: string[] = []
  for (const name of props.chainMembers) {
    if (unlockPolicyMatchState(props.unlockPolicyName, name) === 'matched') matched.push(name)
    else rest.push(name)
  }
  return [...matched, ...rest]
})

const upstreamName = computed(() => nodeUpstreams.value.get(props.now) ?? '')
const upstreamProxy = computed(() =>
  upstreamName.value ? proxyMap.value[upstreamName.value] : undefined,
)
const upstreamIsGroup = computed(() => Boolean(upstreamProxy.value?.all?.length))
const upstreamTypeKey = computed(() =>
  groupTypeLabelKey(upstreamProxy.value?.type, isFailoverGroup(upstreamName.value)),
)
const upstreamType = computed(() =>
  upstreamTypeKey.value ? t(upstreamTypeKey.value) : (upstreamProxy.value?.type ?? ''),
)
const upstreamDownload = computed(() =>
  upstreamName.value ? (chainDownloadSpeed.value.get(upstreamName.value) ?? 0) : 0,
)
const upstreamLatencyTesting = ref(false)
const handlerUpstreamLatencyTest = async () => {
  if (upstreamLatencyTesting.value || !upstreamName.value || !upstreamProxy.value) return
  upstreamLatencyTesting.value = true
  try {
    await proxyLatencyTest(upstreamName.value)
    void loadNodeScores(true)
  } finally {
    upstreamLatencyTesting.value = false
  }
}

const laneSelections = ref<Record<string, string>>({})
const setLaneSelection = (group: string, laneId: string) => {
  laneSelections.value = { ...laneSelections.value, [group]: laneId }
}
const selectedUpstreamLaneId = computed<string | null>(() => {
  const group = upstreamName.value
  if (!group || !upstreamIsGroup.value || !isFailoverGroup(group)) return null
  const lanes = failoverLanesOf(group, proxyMap.value) ?? []
  const picked = laneSelections.value[group]
  if (picked && lanes.some((lane) => lane.id === picked)) return picked
  return failoverCurrentLaneId(group, lanes, proxyMap.value[group]?.now) ?? lanes[0]?.id ?? null
})

const targetGroup = computed(() => proxyMap.value[props.groupName])
const targetDisplayName = computed(() => outboundDisplayName(props.groupName))
const targetTypeKey = computed(() =>
  groupTypeLabelKey(targetGroup.value?.type, isFailoverGroup(props.groupName)),
)
const targetType = computed(() =>
  targetTypeKey.value ? t(targetTypeKey.value) : (targetGroup.value?.type ?? ''),
)
const titleIconSize = computed(() => Math.max(proxyGroupIconSize.value, 46))

const targetHeaderRef = ref<HTMLElement>()
const upstreamCollapseKey = computed(() =>
  props.collapseKeyPrefix
    ? `${props.collapseKeyPrefix}:chain-upstream:${props.groupName}:${upstreamName.value ?? ''}`
    : `chain-upstream:${props.groupName}:${upstreamName.value ?? ''}`,
)
const targetCollapseKey = computed(() =>
  props.collapseKeyPrefix
    ? `${props.collapseKeyPrefix}:chain-target:${props.groupName}`
    : `chain-target:${props.groupName}`,
)
const targetExpanded = computed({
  get: () => collapseGroupMap.value[targetCollapseKey.value] ?? props.defaultExpanded,
  set: (value: boolean) => {
    collapseGroupMap.value[targetCollapseKey.value] = value
  },
})
const toggleTarget = () => {
  const release = anchorScroll(targetHeaderRef.value ?? null, { durationMs: 320 })
  targetExpanded.value = !targetExpanded.value
  release?.()
}

const targetLatencyTesting = ref(false)
const handlerTargetLatencyTest = async () => {
  if (targetLatencyTesting.value) return
  targetLatencyTesting.value = true
  try {
    await proxyGroupLatencyTest(props.groupName)
    void loadNodeScores(true)
  } finally {
    targetLatencyTesting.value = false
  }
}
const targetDownload = computed(
  () => chainDownloadSpeed.value.get(props.derivedTag || props.groupName) ?? 0,
)
const selectNode = async (nodeName: string) => {
  if (await handlerProxySelect(props.groupName, nodeName)) emit('select', nodeName)
}
</script>
