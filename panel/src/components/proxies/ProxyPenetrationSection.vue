<template>
  <div
    v-if="canPenetrate"
    class="mt-[var(--app-card-space)]"
  >
    <div class="flex flex-wrap items-center gap-3">
      <button
        class="proxy-penetration-toggle btn btn-sm min-w-24 gap-1.5"
        :class="isExpanded ? 'btn-neutral' : 'btn-outline'"
        @click="togglePenetration"
      >
        <span>{{ buttonLabel }}</span>
        <ChevronDownIcon
          class="h-4 w-4 transition-transform duration-200"
          :class="isExpanded && 'rotate-180'"
        />
      </button>
    </div>

    <div
      v-if="isExpanded && penetratedGroups.length"
      class="border-base-300/60 mt-[var(--app-card-space)] border-t"
    >
      <div
        v-for="level in renderedLevels"
        :key="level.key"
        class="border-base-300/60 border-b pt-[var(--app-card-space)] pb-[var(--app-card-space)] last:border-b-0 last:pb-0"
      >
        <FailoverLaneDetail
          v-if="level.kind === 'lane'"
          :group-name="level.groupName"
          :lane-id="level.laneId"
          :collapse-key="level.key"
          :default-expanded="false"
        />
        <ProxyEmbeddedGroup
          v-else
          :name="level.groupName"
          :level="level.groupLevel"
          :root-group-name="groupNameRoot"
          :collapse-key="level.key"
          :penetration-key-prefix="level.key"
          :configured-upstream="level.configuredUpstream"
          :default-expanded="false"
          :selected-lane-id="level.selectedLaneId"
          @lane-change="handleLaneChange"
        />
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import {
  failoverCurrentLaneId,
  failoverLanesOf,
  isFailoverGroup,
  isFailoverInternalTag,
} from '@/store/openboxFailover'
import {
  resolveUnlockPolicyState,
  unlockConfiguredUpstreams,
  unlockExecTag,
  unlockPolicyStatusByName,
} from '@/store/openboxPolicyState'
import { nodeUpstreams } from '@/store/openboxSiteSets'
import { getProxyGroupChains, pendingProxySelectionFor, proxyMap } from '@/store/proxies'
import { collapseGroupMap } from '@/store/settings'
import { ChevronDownIcon } from '@heroicons/vue/24/outline'
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import FailoverLaneDetail from './FailoverLaneDetail.vue'
import ProxyEmbeddedGroup from './ProxyEmbeddedGroup.vue'

const props = defineProps<{ groupName: string }>()
const { t } = useI18n()
const isExpanded = ref(false)
const groupNameRoot = props.groupName

const actualNextGroupName = (groupName: string) => {
  const next = getProxyGroupChains(groupName)[1] ?? ''
  return isFailoverInternalTag(next) ? '' : next
}
const selectedNextGroupName = (groupName: string) => {
  const selected = pendingProxySelectionFor(groupName)
  if (!selected) return ''
  if (isFailoverInternalTag(selected)) return ''
  return (proxyMap.value[groupName]?.all ?? []).includes(selected) &&
    proxyMap.value[selected]?.all?.length
    ? selected
    : ''
}
const nextGroupName = (groupName: string) => {
  const selected = selectedNextGroupName(groupName)
  if (selected) return selected
  const now = proxyMap.value[groupName]?.now ?? ''
  if (
    now &&
    !isFailoverInternalTag(now) &&
    (proxyMap.value[groupName]?.all ?? []).includes(now) &&
    proxyMap.value[now]?.all?.length
  ) {
    return now
  }
  return actualNextGroupName(groupName)
}
const penetratedGroups = computed(() => {
  const root = groupNameRoot
  if (!root) return []
  const out: string[] = []
  const visited = new Set([root])
  let current = root
  for (;;) {
    const next = nextGroupName(current)
    if (!next || visited.has(next)) break
    out.push(next)
    visited.add(next)
    current = next
  }
  return out
})
const canPenetrate = computed(() => penetratedGroups.value.length > 0)
const buttonLabel = computed(() =>
  isExpanded.value ? t('collapsePenetration') : t('strategyPenetration'),
)

const selectedLaneMap = ref<Record<string, string>>({})
const selectedLaneFor = (groupName: string) => {
  if (!isFailoverGroup(groupName)) return null
  const lanes = failoverLanesOf(groupName, proxyMap.value) ?? []
  const picked = selectedLaneMap.value[groupName]
  if (picked && lanes.some((lane) => lane.id === picked)) return picked
  return (
    failoverCurrentLaneId(groupName, lanes, proxyMap.value[groupName]?.now) ?? lanes[0]?.id ?? null
  )
}
const handleLaneChange = (groupName: string, laneId: string) => {
  selectedLaneMap.value = { ...selectedLaneMap.value, [groupName]: laneId }
}
type Level =
  | {
      key: string
      kind: 'group'
      groupName: string
      groupLevel: number
      configuredUpstream: boolean
      selectedLaneId: string | null
    }
  | { key: string; kind: 'lane'; groupName: string; groupLevel: number; laneId: string }
const renderedLevels = computed<Level[]>(() => {
  const root = groupNameRoot
  const out: Level[] = []
  const policyStatus = unlockPolicyStatusByName(root)
  const policyState = resolveUnlockPolicyState(
    root,
    policyStatus,
    proxyMap.value,
    unlockExecTag(root),
  )
  const pushGroup = (
    groupName: string,
    groupLevel: number,
    key: string,
    configuredUpstream: boolean,
    selectedLaneId: string | null,
  ) => {
    out.push({
      key,
      kind: 'group',
      groupName,
      groupLevel,
      configuredUpstream,
      selectedLaneId,
    })
    if (selectedLaneId) {
      out.push({
        key: `${key}:lane:${groupName}:${selectedLaneId}`,
        kind: 'lane',
        groupName,
        groupLevel,
        laneId: selectedLaneId,
      })
    }
  }
  penetratedGroups.value.forEach((groupName, index) => {
    const groupLevel = index + 1
    const baseKey = penetrationLevelKey(root, groupLevel)
    const laneId = selectedLaneFor(groupName)
    if (policyStatus?.logicalTarget === groupName) {
      const lane =
        laneId && isFailoverGroup(groupName)
          ? (failoverLanesOf(groupName, proxyMap.value) ?? []).find((item) => item.id === laneId)
          : null
      const members = lane ? lane.valid : (proxyMap.value[groupName]?.all ?? [])
      const upstreams = unlockConfiguredUpstreams({
        policy: root,
        group: groupName,
        status: policyStatus,
        proxies: proxyMap.value,
        upstreams: nodeUpstreams.value,
        members,
        path: penetratedGroups.value,
        execTag: unlockExecTag(root),
      })
      for (const upstream of upstreams) {
        pushGroup(
          upstream,
          groupLevel,
          `${baseKey}:chain-upstream:${groupName}:${upstream}`,
          true,
          selectedLaneFor(upstream),
        )
      }
    }
    // 策略被拒绝也要保留配置的前置上游组(上面已按 configuredUpstream 列出),普通层照旧显示。
    if (policyState.kind === 'blocked' && policyStatus?.logicalTarget === groupName) {
      // 目标层本身仍显示(让用户看见它被拒绝);其成员卡片由 ProxyEmbeddedGroup 按 blocked 处理。
    }
    pushGroup(groupName, groupLevel, baseKey, false, laneId)
  })
  return out
})

const penetrationKeyPrefix = (groupName: string) => `penetration:${groupName}:`
const penetrationLevelKey = (groupName: string, level: number) =>
  `penetration:${groupName}:level-${level}`
const clearCollapseKeys = (current: Record<string, boolean>, root: string, levels?: number[]) => {
  if (!root) return null
  const prefix = penetrationKeyPrefix(root)
  const targetKeys =
    levels && levels.length > 0 ? levels.map((level) => penetrationLevelKey(root, level)) : null
  let changed = false
  const next = { ...current }
  for (const key of Object.keys(next)) {
    if (!key.startsWith(prefix)) continue
    if (
      targetKeys &&
      !targetKeys.some((levelKey) => key === levelKey || key.startsWith(`${levelKey}:`))
    )
      continue
    delete next[key]
    changed = true
  }
  return changed ? next : null
}
const clearRenderedGroupKeys = (levels?: number[]) => {
  const next = clearCollapseKeys(collapseGroupMap.value, groupNameRoot, levels)
  if (next) collapseGroupMap.value = next
}
watch(canPenetrate, (value) => {
  if (!value) {
    isExpanded.value = false
  }
})
watch(
  penetratedGroups,
  (groupNames, previous = []) => {
    if (!isExpanded.value) return
    const changedLevels: number[] = []
    groupNames.forEach((groupName, index) => {
      if (groupName !== previous[index]) changedLevels.push(index + 1)
    })
    if (changedLevels.length) clearRenderedGroupKeys(changedLevels)
  },
  { immediate: true },
)
const togglePenetration = () => {
  if (!canPenetrate.value) return
  const next = !isExpanded.value
  if (next) clearRenderedGroupKeys()
  isExpanded.value = next
}
</script>
