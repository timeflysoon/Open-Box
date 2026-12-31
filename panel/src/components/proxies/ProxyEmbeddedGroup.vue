<template>
  <div
    ref="rootRef"
    class="pb-0"
    @contextmenu.prevent.stop="handlerLatencyTest"
  >
    <div
      v-if="!hideHeader"
      class="cursor-pointer overflow-hidden"
      @click="toggleCollapse"
    >
      <div
        v-if="largeProxyGroupIcon"
        class="relative flex items-center gap-[var(--app-card-space)]"
      >
        <div
          v-if="proxyGroup?.icon"
          class="flex shrink-0 items-center justify-center overflow-visible"
        >
          <ProxyIcon
            :icon="proxyGroup.icon"
            :size="titleIconSize"
            :scale="proxyGroup.iconScale"
            :margin="0"
          />
        </div>
        <div class="flex min-w-0 flex-1 flex-col gap-1">
          <div class="flex min-w-0 items-center gap-1">
            <span
              v-if="configuredUpstream"
              class="badge badge-ghost badge-xs shrink-0"
              >{{ $t('chainUpstreamLayer') }}</span
            >
            <span class="shrink-0 text-base">{{ displayName }}</span>
            <span class="text-base-content/60 min-w-0 flex-1 truncate text-xs">
              {{ typeText }} ({{ proxiesCount }})
            </span>
            <button
              v-if="manageHiddenGroup"
              :aria-label="$t(hiddenGroup ? 'showProxyGroup' : 'hideProxyGroup', { name })"
              class="btn btn-ghost btn-circle btn-xs z-10"
              @click.stop="handlerGroupToggle"
            >
              <EyeIcon
                v-if="!hiddenGroup"
                class="h-3 w-3"
              />
              <EyeSlashIcon
                v-else
                class="h-3 w-3"
              />
            </button>
          </div>
          <div class="text-base-content/80 flex w-full items-center">
            <div class="flex min-w-0 flex-1 items-center gap-1 truncate pr-3 text-sm">
              <ProxyGroupNow
                :name="name"
                :now-override="nowOverride"
                :blocked="blocked"
                :balance-group-name="balanceGroupName"
                embedded
                plain
              />
            </div>
          </div>
        </div>
        <div class="flex w-16 shrink-0 flex-col items-end gap-2 self-stretch">
          <LatencyTag
            v-if="proxyGroup"
            :class="twMerge('bg-base-200/50 hover:bg-base-200 z-10')"
            :loading="isLatencyTesting"
            :name="policyActive ? effectiveNow || undefined : proxyGroup.name"
            :group-name="blocked ? undefined : proxyGroup.name"
            :timeline-name="blocked ? undefined : derivedTag || proxyGroup.name"
            @click.stop="handlerLatencyTest"
          />
          <div class="text-base-content/80 mt-auto w-full text-right text-xs">
            {{ prettyBytesHelper(downloadTotal) }}/s
          </div>
        </div>
      </div>
      <div
        v-else
        class="relative flex items-center gap-2"
      >
        <div class="flex flex-1 items-center gap-1">
          <span
            v-if="configuredUpstream"
            class="badge badge-ghost badge-xs shrink-0"
            >{{ $t('chainUpstreamLayer') }}</span
          >
          <ProxyName
            :name="name"
            :icon-size="proxyGroupIconSize"
            :icon-margin="proxyGroupIconMargin"
          />
          <span class="text-base-content/60 ml-1 text-xs">
            {{ typeText }} ({{ proxiesCount }})
          </span>
          <button
            v-if="manageHiddenGroup"
            :aria-label="$t(hiddenGroup ? 'showProxyGroup' : 'hideProxyGroup', { name })"
            class="btn btn-ghost btn-circle btn-xs z-10 ml-1"
            @click.stop="handlerGroupToggle"
          >
            <EyeIcon
              v-if="!hiddenGroup"
              class="h-3 w-3"
            />
            <EyeSlashIcon
              v-else
              class="h-3 w-3"
            />
          </button>
        </div>
        <LatencyTag
          v-if="proxyGroup"
          :class="twMerge('bg-base-200/50 hover:bg-base-200 z-10')"
          :loading="isLatencyTesting"
          :name="policyActive ? effectiveNow || undefined : proxyGroup.name"
          :group-name="blocked ? undefined : proxyGroup.name"
          :timeline-name="blocked ? undefined : derivedTag || proxyGroup.name"
          @click.stop="handlerLatencyTest"
        />
      </div>
      <div
        v-if="!largeProxyGroupIcon"
        class="text-base-content/80 mt-1.5 flex items-center gap-2"
      >
        <div class="flex flex-1 items-center gap-1 truncate text-sm">
          <ProxyGroupNow
            :name="name"
            :now-override="nowOverride"
            :blocked="blocked"
            :balance-group-name="balanceGroupName"
            embedded
            plain
          />
        </div>
        <div class="min-w-12 shrink-0 text-right text-xs">
          {{ prettyBytesHelper(downloadTotal) }}/s
        </div>
      </div>

      <div
        v-if="!showCollapse && proxyGroup"
        class="pt-0"
      >
        <div
          v-if="isWindowResizing"
          class="bg-base-content/10 mt-[var(--app-card-space)] h-4 rounded-full"
        />
        <ProxyPreview
          v-else
          :nodes="renderProxies"
          :now="proxyGroup.now"
          :group-name="proxyGroup.name"
          :relaxed-dots-spacing="true"
        />
      </div>
    </div>

    <div
      v-if="proxyGroup && (showCollapse || hideHeader) && !isWindowResizing"
      v-ease-height="[manyProxies ? null : showCollapse]"
      :class="[
        hideHeader ? 'pt-0' : 'pt-[var(--app-card-space)]',
        manyProxies && 'motion-safe:animate-[ob-fade-in_160ms_ease-out]',
      ]"
    >
      <p
        v-if="policyActive && targetStatus"
        class="text-base-content/60 mb-2 text-xs tabular-nums"
      >
        {{
          $t('unlockPenetrationMatched', {
            matched: targetStatus.matchedCount ?? 0,
            total: targetStatus.totalCount ?? 0,
          })
        }}
        <template v-if="targetStatus.excludedManualLanes">
          · {{ $t('unlockPopoverManualLanesExcluded') }}
        </template>
      </p>
      <template v-if="isFailover">
        <FailoverLaneCards
          :group-name="name"
          :selected-lane-id="selectedLaneId"
          @select="(laneId) => emit('lane-change', name, laneId)"
        />
      </template>
      <template v-else>
        <ProxyChainLayers
          v-if="chainMembers.length"
          :group-name="name"
          :now="proxyGroup.now ?? ''"
          :chain-members="chainMembers"
          :count="String(proxiesCount)"
          :flush-bottom="!normalMembers.length"
          :unlock-policy-name="policyActive && rootGroupName ? rootGroupName : undefined"
          :derived-tag="derivedTag"
          :collapse-key-prefix="currentPenetrationKeyPrefix || undefined"
          :default-expanded="defaultExpanded"
          @select="handleSelectionChange"
        />
        <div
          v-if="chainMembers.length && normalMembers.length"
          class="border-base-300/55 mb-[var(--app-card-space)] border-t"
        />
        <Component
          :is="groupProxiesByProvider ? ProxiesByProvider : ProxiesContent"
          v-if="normalMembers.length"
          :name="name"
          :now="effectiveNow"
          :render-proxies="sortedNormalMembers"
          :render-all="true"
          :unlock-policy-name="policyActive && rootGroupName ? rootGroupName : undefined"
          :balance-group-name="balanceGroupName"
          @select="handleSelectionChange"
        />
      </template>
    </div>
  </div>
</template>

<script setup lang="ts">
import { useBounceOnVisible } from '@/composables/bouncein'
import { useRenderProxies } from '@/composables/renderProxies'
import { vEaseHeight } from '@/directives/easeHeight'
import { isHiddenGroup } from '@/helper'
import { anchorScroll } from '@/helper/cardScrollAnchor'
import { groupTypeLabelKey } from '@/helper/proxyGroupType'
import { prettyBytesHelper } from '@/helper/utils'
import { isWindowResizing } from '@/helper/windowResizeState'
import { chainDownloadSpeed } from '@/store/connections'
import { loadNodeScores } from '@/store/nodeScore'
import { failoverMembersOf, isFailoverGroup } from '@/store/openboxFailover'
import {
  resolveUnlockPolicyState,
  unlockExecTag,
  unlockPolicyMatchState,
  unlockPolicyStatusByName,
} from '@/store/openboxPolicyState'
import { nodeUpstreams } from '@/store/openboxSiteSets'
import {
  getProxyCurrentNode,
  hiddenGroupMap,
  outboundDisplayName,
  proxyGroupLatencyTest,
  proxyMap,
} from '@/store/proxies'
import {
  collapseGroupMap,
  groupProxiesByProvider,
  largeProxyGroupIcon,
  manageHiddenGroup,
  proxyGroupIconMargin,
  proxyGroupIconSize,
} from '@/store/settings'
import { EyeIcon, EyeSlashIcon } from '@heroicons/vue/24/outline'
import { twMerge } from 'tailwind-merge'
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import FailoverLaneCards from './FailoverLaneCards.vue'
import LatencyTag from './LatencyTag.vue'
import ProxiesByProvider from './ProxiesByProvider.vue'
import ProxiesContent from './ProxiesContent.vue'
import ProxyChainLayers from './ProxyChainLayers.vue'
import ProxyGroupNow from './ProxyGroupNow.vue'
import ProxyIcon from './ProxyIcon.vue'
import ProxyName from './ProxyName.vue'
import ProxyPreview from './ProxyPreview.vue'

const emit = defineEmits<{
  'selection-change': [groupName: string, nodeName: string]
  'lane-change': [groupName: string, laneId: string]
}>()

const props = withDefaults(
  defineProps<{
    name: string
    configuredUpstream?: boolean
    level?: number
    rootGroupName?: string
    selectedLaneId?: string | null
    collapseKey?: string
    penetrationKeyPrefix?: string
    defaultExpanded?: boolean
  }>(),
  {
    configuredUpstream: false,
    level: 1,
    rootGroupName: '',
    selectedLaneId: null,
    collapseKey: '',
    penetrationKeyPrefix: '',
    defaultExpanded: false,
  },
)

const { t } = useI18n()
const rootRef = ref<HTMLElement>()
const proxyGroup = computed(() => proxyMap.value[props.name])
const displayName = computed(() => outboundDisplayName(props.name))
const typeKey = computed(() =>
  groupTypeLabelKey(proxyGroup.value?.type, isFailoverGroup(props.name)),
)
const typeText = computed(() => (typeKey.value ? t(typeKey.value) : (proxyGroup.value?.type ?? '')))
const isFailover = computed(() => isFailoverGroup(props.name))

const targetStatus = computed(() => {
  if (!props.rootGroupName) return null
  const status = unlockPolicyStatusByName(props.rootGroupName)
  if (
    !status ||
    status.logicalTarget !== props.name ||
    status.status === 'inactive_manual' ||
    status.status === 'inactive_builtin'
  )
    return null
  return status
})
const policyState = computed(() => {
  if (!targetStatus.value || !props.rootGroupName) return null
  return resolveUnlockPolicyState(
    props.rootGroupName,
    targetStatus.value,
    proxyMap.value,
    unlockExecTag(props.rootGroupName),
  )
})
const derivedTag = computed(() =>
  policyState.value?.kind === 'derived' ? policyState.value.tag : undefined,
)
const blocked = computed(() => policyState.value?.kind === 'blocked')
const policyActive = computed(
  () => Boolean(targetStatus.value) && policyState.value?.kind !== 'passthrough',
)
const balanceGroupName = computed(() => (blocked.value ? '' : derivedTag.value))
const effectiveNow = computed(() => {
  const state = policyState.value
  if (!state) return ''
  if (state.kind === 'blocked') return ''
  if (state.kind === 'derived') {
    return getProxyCurrentNode(state.tag) || state.proxy.now || ''
  }
  return getProxyCurrentNode(props.name)
})
const nowOverride = computed(() => {
  if (!policyActive.value) return undefined
  return blocked.value ? '' : effectiveNow.value
})

const allProxies = computed(() =>
  isFailover.value
    ? failoverMembersOf(props.name, proxyGroup.value?.all ?? [])
    : (proxyGroup.value?.all ?? []),
)
const { proxiesCount, renderProxies } = useRenderProxies(allProxies, props.name)
const manyProxies = computed(() => renderProxies.value.length >= 80)

const collapseStorageKey = computed(
  () =>
    props.collapseKey || `penetration:${props.rootGroupName || props.name}:level-${props.level}`,
)
const currentPenetrationKeyPrefix = computed(
  () =>
    props.penetrationKeyPrefix ||
    (props.rootGroupName ? `penetration:${props.rootGroupName}:level-${props.level}` : ''),
)
const showCollapse = computed({
  get() {
    return collapseGroupMap.value[collapseStorageKey.value] ?? props.defaultExpanded
  },
  set(value: boolean) {
    collapseGroupMap.value[collapseStorageKey.value] = value
  },
})
const toggleCollapse = () => {
  const release = anchorScroll(rootRef.value ?? null, { durationMs: manyProxies.value ? 180 : 320 })
  showCollapse.value = !showCollapse.value
  release?.()
}

const chainNodeNames = computed(() => new Set(nodeUpstreams.value.keys()))
const chainMembers = computed(() => {
  const now = proxyGroup.value?.now
  if (!now || !chainNodeNames.value.has(now) || !renderProxies.value.includes(now)) return []
  return renderProxies.value.filter((name) => chainNodeNames.value.has(name))
})
const normalMembers = computed(() =>
  chainMembers.value.length
    ? renderProxies.value.filter((name) => !chainNodeNames.value.has(name))
    : renderProxies.value,
)
const sortedNormalMembers = computed(() => {
  if (!policyActive.value || !props.rootGroupName) return normalMembers.value
  const matched: string[] = []
  const rest: string[] = []
  for (const member of normalMembers.value) {
    if (unlockPolicyMatchState(props.rootGroupName, member) === 'matched') matched.push(member)
    else rest.push(member)
  }
  return [...matched, ...rest]
})
const hideHeader = computed(() => !isFailover.value && chainMembers.value.length > 0)

const isLatencyTesting = ref(false)
const handlerLatencyTest = async () => {
  if (isLatencyTesting.value || !proxyGroup.value) return
  isLatencyTesting.value = true
  try {
    await proxyGroupLatencyTest(props.name)
    void loadNodeScores(true)
  } finally {
    isLatencyTesting.value = false
  }
}
const downloadTotal = computed(() => chainDownloadSpeed.value.get(props.name) ?? 0)
const hiddenGroup = computed({
  get: () => isHiddenGroup(props.name),
  set: (value: boolean) => {
    hiddenGroupMap.value[props.name] = value
  },
})
const handlerGroupToggle = () => {
  hiddenGroup.value = !hiddenGroup.value
}
const handleSelectionChange = (nodeName: string) => {
  emit('selection-change', props.name, nodeName)
}
const titleIconSize = computed(() => Math.max(proxyGroupIconSize.value, 46))
useBounceOnVisible()
</script>
