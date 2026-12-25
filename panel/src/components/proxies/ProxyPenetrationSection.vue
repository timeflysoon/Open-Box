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
          :collapse-key="`${penetrationLevelKey(groupNameRoot, level.groupLevel)}:lane:${level.groupName}:${level.laneId}`"
          :default-expanded="false"
        />
        <ProxyEmbeddedGroup
          v-else
          :name="level.groupName"
          :level="level.groupLevel"
          :root-group-name="groupNameRoot"
          :penetration-key-prefix="penetrationLevelKey(groupNameRoot, level.groupLevel)"
          :default-expanded="false"
          :selected-lane-id="selectedLaneFor(level.groupName)"
          @selection-change="handleSelectionChange"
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
import { getProxyGroupChains, proxyMap } from '@/store/proxies'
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
const selectedPenetrationGroupMap = ref<Record<string, string>>({})

const actualNextGroupName = (groupName: string) => {
  const next = getProxyGroupChains(groupName)[1] ?? ''
  return isFailoverInternalTag(next) ? '' : next
}
const selectedNextGroupName = (groupName: string) => {
  const selected = selectedPenetrationGroupMap.value[groupName]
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
  | { key: string; kind: 'group'; groupName: string; groupLevel: number }
  | { key: string; kind: 'lane'; groupName: string; groupLevel: number; laneId: string }
const renderedLevels = computed<Level[]>(() => {
  const out: Level[] = []
  penetratedGroups.value.forEach((groupName, index) => {
    const groupLevel = index + 1
    out.push({ key: groupName, kind: 'group', groupName, groupLevel })
    if (isFailoverGroup(groupName)) {
      const laneId = selectedLaneFor(groupName)
      if (laneId)
        out.push({
          key: `lane:${groupName}:${laneId}`,
          kind: 'lane',
          groupName,
          groupLevel,
          laneId,
        })
    }
  })
  return out
})

const handleSelectionChange = (groupName: string, nodeName: string) => {
  const next = { ...selectedPenetrationGroupMap.value }
  for (const key of Object.keys(next)) {
    if (key !== groupName && (proxyMap.value[groupName]?.all ?? []).includes(key)) delete next[key]
  }
  if (
    (proxyMap.value[groupName]?.all ?? []).includes(nodeName) &&
    proxyMap.value[nodeName]?.all?.length
  ) {
    next[groupName] = nodeName
  } else {
    delete next[groupName]
  }
  selectedPenetrationGroupMap.value = next
}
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
    selectedPenetrationGroupMap.value = {}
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
