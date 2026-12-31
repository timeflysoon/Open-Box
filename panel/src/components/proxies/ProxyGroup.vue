<template>
  <CollapseCard
    :name="proxyGroup?.name ?? name"
    :content-scrollable="false"
    :disable-collapse="forceOpen"
    :lazy-content="!forceOpen"
    :fade-content="!forceOpen && renderProxies.length >= 80"
    @contextmenu.prevent.stop="handlerLatencyTest"
  >
    <template #title>
      <div
        v-if="useLargeIcon"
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
            <ProxyGroupTitle
              :name="name"
              :type="typeText"
              :node-count="`${nodeStats.valid}/${nodeStats.total}`"
              :site-set="isSiteSet"
              :wrap="wrapHeader"
              :failover-rejected="isRejected"
              :failover-rejected-tip="rejectedTip"
              :unlock-status="unlockStatus"
              class="flex-1"
            />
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
            <LatencyTag
              v-if="proxyGroup"
              :class="twMerge('bg-base-200/50 hover:bg-base-200 z-10 ml-1')"
              :loading="isLatencyTesting"
              :name="latencyNames.name"
              :group-name="latencyNames.groupName"
              :timeline-name="latencyNames.timelineName"
              @click.stop="handlerLatencyTest"
            />
          </div>
          <div class="text-base-content/80 @container flex w-full items-center gap-2">
            <div class="min-w-0 flex-1 text-sm">
              <ProxyGroupNow
                :name="name"
                plain
                :wrap="wrapHeader"
              />
            </div>
            <span
              v-if="testMeta"
              class="text-base-content/60 hidden shrink-0 text-xs whitespace-nowrap tabular-nums md:@min-[22rem]:inline"
              >{{ testMeta }}</span
            >
          </div>
        </div>
      </div>
      <div
        v-else
        class="relative flex items-center gap-2"
      >
        <div class="flex flex-1 items-center gap-1">
          <div class="flex shrink-0 items-center">
            <ProxyIcon
              v-if="proxyGroup?.icon"
              :icon="proxyGroup.icon"
              :size="proxyGroupIconSize"
              :scale="proxyGroup.iconScale"
              :margin="proxyGroupIconMargin"
            />
            <span>{{ name }}</span>
          </div>
          <span class="text-base-content/60 text-xs">{{ typeText }}</span>
          <span
            v-tip="$t('groupNodeCountHint')"
            class="text-base-content/60 shrink-0 text-xs tabular-nums"
            >({{ nodeStats.valid }}/{{ nodeStats.total }})</span
          >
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
          :name="latencyNames.name"
          :group-name="latencyNames.groupName"
          :timeline-name="latencyNames.timelineName"
          @click.stop="handlerLatencyTest"
        />
      </div>
    </template>
    <template #preview>
      <div
        v-if="isWindowResizing"
        class="bg-base-content/10 mt-[var(--app-card-space)] h-4 rounded-full"
      />
      <ProxyPreview
        v-else-if="proxyGroup"
        :nodes="renderProxies"
        :now="proxyGroup.now"
        :group-name="proxyGroup.name"
        :relaxed-dots-spacing="true"
      />
    </template>
    <template #content>
      <ProxyGroupMembers
        :name="name"
        :render-proxies="renderProxies"
        :count="`${nodeStats.valid}/${nodeStats.total}`"
        :render-all="true"
      />
    </template>
  </CollapseCard>
</template>

<script setup lang="ts">
import type { OpenboxUnlockSchedulePolicyStatus } from '@/api/openbox'
import { useBounceOnVisible } from '@/composables/bouncein'
import { useGroupNodeStats } from '@/composables/groupNodeStats'
import { useRenderProxies } from '@/composables/renderProxies'
import { isHiddenGroup } from '@/helper'
import { groupTypeLabelKey } from '@/helper/proxyGroupType'
import { isWindowResizing } from '@/helper/windowResizeState'
import { loadNodeScores } from '@/store/nodeScore'
import {
  failoverFailReasons,
  failoverMembersOf,
  isFailoverGroup,
  isFailoverRejected,
  watchFailoverStatus,
} from '@/store/openboxFailover'
import {
  resolveUnlockPolicyState,
  unlockExecTag,
  unlockPolicyStatusByName,
} from '@/store/openboxPolicyState'
import { managedOutbounds, siteSetNames } from '@/store/openboxSiteSets'
import { hiddenGroupMap, proxyGroupLatencyTest, proxyMap } from '@/store/proxies'
import {
  manageHiddenGroup,
  proxyGroupIconMargin,
  proxyGroupIconSize,
  useLargeProxyGroupIcon,
} from '@/store/settings'
import { EyeIcon, EyeSlashIcon } from '@heroicons/vue/24/outline'
import { twMerge } from 'tailwind-merge'
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import CollapseCard from '../common/CollapseCard.vue'
import LatencyTag from './LatencyTag.vue'
import ProxyGroupMembers from './ProxyGroupMembers.vue'
import ProxyGroupNow from './ProxyGroupNow.vue'
import ProxyGroupTitle from './ProxyGroupTitle.vue'
import ProxyIcon from './ProxyIcon.vue'
import ProxyPreview from './ProxyPreview.vue'

const props = withDefaults(
  defineProps<{
    name: string
    forceOpen?: boolean
    wrapHeader?: boolean
    compactIcon?: boolean
  }>(),
  { forceOpen: false, wrapHeader: false, compactIcon: false },
)

const { t } = useI18n()
const proxyGroup = computed(() => proxyMap.value[props.name])
const useLargeIcon = computed(() => (props.compactIcon ? useLargeProxyGroupIcon.value : true))
const isFailover = computed(() => isFailoverGroup(props.name))
const isRejected = computed(() => isFailover.value && isFailoverRejected(props.name))
const rejectedTip = computed(() => {
  if (!isRejected.value) return ''
  const reasons = failoverFailReasons(props.name)
  return reasons
    ? `${t('failoverRejectedHint')}\n${t('failoverFailReason', { reasons })}`
    : t('failoverRejectedHint')
})
const allProxies = computed(() =>
  isFailover.value
    ? failoverMembersOf(props.name, proxyGroup.value?.all ?? [])
    : (proxyGroup.value?.all ?? []),
)
const { renderProxies } = useRenderProxies(allProxies, props.name)
const nodeStats = useGroupNodeStats(allProxies, props.name)
const typeKey = computed(() => groupTypeLabelKey(proxyGroup.value?.type, isFailover.value))
const typeText = computed(() => (typeKey.value ? t(typeKey.value) : (proxyGroup.value?.type ?? '')))
const unlockStatus = computed<OpenboxUnlockSchedulePolicyStatus | null>(() =>
  siteSetNames.value.has(props.name) ? unlockPolicyStatusByName(props.name) : null,
)
const latencyNames = computed(() => {
  const name = proxyGroup.value?.name
  if (!name) return { name: undefined, groupName: undefined, timelineName: undefined }
  const state = resolveUnlockPolicyState(
    props.name,
    unlockStatus.value,
    proxyMap.value,
    unlockExecTag(props.name),
  )
  if (state.kind === 'blocked')
    return { name: undefined, groupName: undefined, timelineName: undefined }
  if (state.kind === 'derived') return { name, groupName: state.tag, timelineName: state.tag }
  return { name, groupName: name, timelineName: name }
})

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

const managedGroup = computed(() => managedOutbounds.value.find((g) => g.name === props.name))
const intervalText = (interval: string) => {
  const match = /^(\d+)(m|s)$/.exec(interval)
  if (!match) return interval
  return `${match[1]} ${t(match[2] === 'm' ? 'groupUnitMinute' : 'groupUnitSecond')}`
}
const testMeta = computed(() => {
  const group = managedGroup.value
  if (!group || (group.type !== 'urltest' && group.type !== 'failover')) return ''
  const interval = group.interval || '300s'
  return `${t('groupInterval')} ${intervalText(interval)} · ${t('groupTolerance')} ${group.tolerance ?? 100} ${t('groupUnitMs')}`
})

const hiddenGroup = computed({
  get: () => isHiddenGroup(props.name),
  set: (value: boolean) => {
    hiddenGroupMap.value[props.name] = value
  },
})
const handlerGroupToggle = () => {
  hiddenGroup.value = !hiddenGroup.value
}
const isSiteSet = computed(() => siteSetNames.value.has(props.name))
const titleIconSize = computed(() => Math.max(proxyGroupIconSize.value, 46))

let releaseStatus: (() => void) | null = null
onMounted(() => {
  if (isFailover.value) releaseStatus = watchFailoverStatus()
})
onBeforeUnmount(() => releaseStatus?.())
useBounceOnVisible()
</script>
