import type { OpenboxUnlockSchedulePolicyStatus } from '@/api/openbox'
import { unlockScheduleStatus } from '@/store/unlockSchedule'
import { computed } from 'vue'

// 目标分流解锁筛选在代理页的状态(对齐上游 v0.1.524 runtime-streams 的 Xt / CA / MA):
// 后端 /unlock-schedule/status 给出每条策略的 logicalTarget / effectiveOutbound / 匹配与未测节点,
// 代理卡片据此把策略显示成「已筛选派生组」「无匹配已拒绝」「未测」,并在策略被拒绝时仍列出
// 链式代理配置的前置上游组(策略穿透里带「前置」标记)。
export const UNLOCK_DERIVED_PREFIX = '__uf:'
export const UNLOCK_POLICY_PREFIX = '__uf:p:'
export const UNLOCK_BLOCK_TAG = '__uf:block'

const isDerivedTag = (name: string) =>
  Boolean(name) && name.startsWith(UNLOCK_DERIVED_PREFIX) && !name.startsWith(UNLOCK_POLICY_PREFIX)

export const unlockPolicyStatusMap = computed(() => {
  const out = new Map<string, OpenboxUnlockSchedulePolicyStatus>()
  const policies = unlockScheduleStatus.value?.policies
  if (policies) {
    for (const [key, value] of Object.entries(policies)) out.set(key, value)
  }
  return out
})

export const unlockPolicyStatusByName = (name: string) =>
  unlockPolicyStatusMap.value.get(name) ?? null

export const unlockExecTag = (policyName: string) => {
  const status = unlockPolicyStatusMap.value.get(policyName)
  if (!status) return null
  if (status.policyId) return `${UNLOCK_POLICY_PREFIX}${status.policyId}`
  return null
}

export type UnlockPolicyState =
  | { kind: 'blocked' }
  | { kind: 'passthrough' }
  | { kind: 'derived'; tag: string; proxy: { now?: string; [key: string]: unknown } }

export const resolveUnlockPolicyState = (
  policyName: string,
  status: OpenboxUnlockSchedulePolicyStatus | null | undefined,
  proxies: Record<string, { now?: string; [key: string]: unknown }>,
  execTag?: string | null,
): UnlockPolicyState => {
  if (!status) return { kind: 'passthrough' }
  if (status.status === 'blocked_no_match' || status.status === 'blocked_untested')
    return { kind: 'blocked' }
  if (status.status !== 'active') return { kind: 'passthrough' }
  const wrapper =
    (execTag ? proxies[execTag] : undefined) ??
    (status.policyId ? proxies[`${UNLOCK_POLICY_PREFIX}${status.policyId}`] : undefined)
  if (wrapper) {
    const now = wrapper.now ?? ''
    if (now === UNLOCK_BLOCK_TAG) return { kind: 'blocked' }
    if (isDerivedTag(now)) {
      const proxy = proxies[now]
      if (proxy)
        return proxy.now === UNLOCK_BLOCK_TAG
          ? { kind: 'blocked' }
          : { kind: 'derived', tag: now, proxy }
    }
    if (now === policyName) return { kind: 'passthrough' }
  }
  const effective = status.effectiveOutbound ?? ''
  if (effective === UNLOCK_BLOCK_TAG) return { kind: 'blocked' }
  if (isDerivedTag(effective) && proxies[effective]) {
    const proxy = proxies[effective]
    return proxy?.now === UNLOCK_BLOCK_TAG
      ? { kind: 'blocked' }
      : { kind: 'derived', tag: effective, proxy }
  }
  return { kind: 'passthrough' }
}

// 策略下某成员是否命中解锁筛选:matched / untested / unmatched;非 active 策略返回 null。
const unlockPolicyMatchMap = computed(() => {
  const out = new Map<string, { matched: Set<string>; untested: Set<string> }>()
  for (const [name, status] of unlockPolicyStatusMap.value.entries()) {
    if (status.status === 'inactive_manual' || status.status === 'inactive_builtin') continue
    out.set(name, {
      matched: new Set(status.matchedNodes ?? []),
      untested: new Set(status.untestedNodes ?? []),
    })
  }
  return out
})

export const unlockPolicyMatchState = (
  policyName: string,
  memberName: string,
): 'matched' | 'untested' | 'unmatched' | null => {
  const entry = unlockPolicyMatchMap.value.get(policyName)
  if (!entry) return null
  if (entry.matched.has(memberName)) return 'matched'
  if (entry.untested.has(memberName)) return 'untested'
  return 'unmatched'
}

// 策略被严格拒绝时,策略穿透里仍要显示这些成员配置的链式前置上游组(上游 524 的 CA)。
// 返回按成员顺序去重后的前置组名;只收真正存在的组,跳过策略/自身/链路上已有的层/内部 tag。
export const unlockConfiguredUpstreams = (options: {
  policy: string
  group: string
  status: OpenboxUnlockSchedulePolicyStatus | null | undefined
  proxies: Record<string, { all?: string[]; [key: string]: unknown }>
  upstreams: Map<string, string>
  members: string[]
  path: string[]
  execTag?: string | null
}): string[] => {
  const { policy, group, status, proxies, upstreams, members, path, execTag } = options
  if (!status || status.logicalTarget !== group || !upstreams.size) return []
  if (resolveUnlockPolicyState(policy, status, proxies, execTag).kind !== 'blocked') return []
  const out = new Set<string>()
  for (const member of members) {
    const upstream = upstreams.get(member)
    if (
      !upstream ||
      upstream === policy ||
      upstream === group ||
      path.includes(upstream) ||
      upstream.startsWith(UNLOCK_DERIVED_PREFIX) ||
      upstream.startsWith('__fo:') ||
      !proxies[upstream]?.all
    )
      continue
    out.add(upstream)
  }
  return [...out]
}

// __uf: 派生 tag / 包装 selector 的显示名(代理卡片与提示里不露技术 tag)。
export const unlockPolicyDisplayName = (
  name: string,
  translate: (key: string) => string,
): string => {
  if (!name || !name.startsWith(UNLOCK_DERIVED_PREFIX)) return name
  if (name === UNLOCK_BLOCK_TAG) return translate('unlockRejectedLabel')
  if (name.startsWith(UNLOCK_POLICY_PREFIX)) {
    const id = name.slice(UNLOCK_POLICY_PREFIX.length)
    for (const [policyName, status] of unlockPolicyStatusMap.value.entries()) {
      if (status.policyId === id || policyName === id) return policyName
    }
    return id
  }
  for (const status of unlockPolicyStatusMap.value.values()) {
    if (status.effectiveOutbound === name && status.logicalTarget) return status.logicalTarget
  }
  return name
}
