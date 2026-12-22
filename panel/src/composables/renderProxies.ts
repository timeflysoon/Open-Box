import { NOT_CONNECTED, PROXY_SORT_TYPE } from '@/constant'
import { isProxyGroup } from '@/helper'
import { getHistoryByName, getLatencyByName, outboundDisplayName, proxiesFilter, proxyMap } from '@/store/proxies'
import { nodeScore } from '@/store/nodeScore'
import { hideUnavailableProxies, proxySortType, useSmartGroupSort } from '@/store/settings'
import { failoverMembersOf, isFailoverGroup } from '@/store/openboxFailover'
import { smartOrderMap } from '@/store/smart'
import { computed, type ComputedRef } from 'vue'

export function useRenderProxies(proxies: ComputedRef<string[]>, proxyGroup?: string) {
  const renderProxies = computed(() => getRenderProxies(proxies.value, proxyGroup))
  const availableProxies = computed(
    () => renderProxies.value.filter((proxy) => isBuiltinOutbound(proxy) || getLatencyByName(proxy, proxyGroup) !== NOT_CONNECTED).length,
  )
  const proxiesCount = computed(() => `${availableProxies.value}/${proxies.value.length}`)
  return { renderProxies, proxiesCount }
}

const BUILTIN_TYPES = new Set(['direct', 'block', 'reject'])

const isBuiltinOutbound = (name: string) => BUILTIN_TYPES.has(String(proxyMap.value[name]?.type || '').toLowerCase())

// 511 的组可用判断:成员里直接出站/有延迟结果/还没测过的节点算可用;嵌套组递归看成员
const groupHasAvailableNode = (name: string, visiting = new Set<string>()): boolean => {
  if (visiting.has(name)) return false
  visiting.add(name)
  const node = proxyMap.value[name]
  const members = node?.all ?? []
  // 故障转移组的兜底拒绝成员不参与可用判断(511 的 Nc 过滤)
  const list = isFailoverGroup(name) ? failoverMembersOf(name, members) : members
  for (const member of list) {
    const entry = proxyMap.value[member]
    if (!entry) continue
    if (isBuiltinOutbound(member)) return true
    if (entry.all?.length) {
      if (groupHasAvailableNode(member, visiting)) return true
      continue
    }
    const history = getHistoryByName(member, name)
    const last = history[history.length - 1]
    if (!last || last.delay > NOT_CONNECTED) return true
  }
  return false
}
const getRenderProxies = (proxies: string[], groupName?: string) => {
  const latencyMap = new Map<string, number>()
  proxies = [...proxies]
  proxies.forEach((name) => latencyMap.set(name, getLatencyByName(name, groupName)))

  if (hideUnavailableProxies.value) {
    proxies = proxies.filter((name) => {
      if (isBuiltinOutbound(name)) return true
      if (latencyMap.get(name)! > NOT_CONNECTED) return true
      return Boolean(proxyMap.value[name]?.all?.length) && groupHasAvailableNode(name)
    })
  }

  if (proxiesFilter.value) {
    const filters = proxiesFilter.value
      .split(' ')
      .map((f) => f.toLowerCase().trim())
      .filter(Boolean)
    proxies = proxies.filter((name) => {
      const raw = name.toLowerCase()
      const label = outboundDisplayName(name).toLowerCase()
      return filters.every((f) => raw.includes(f) || label.includes(f))
    })
  }

  if (useSmartGroupSort.value && groupName && smartOrderMap.value[groupName]) {
    const order = smartOrderMap.value[groupName]
    return proxies.sort((a, b) => {
      const ia = order[a] ?? Number.MAX_SAFE_INTEGER
      const ib = order[b] ?? Number.MAX_SAFE_INTEGER
      return ia - ib
    })
  }

  if (proxySortType.value === PROXY_SORT_TYPE.DEFAULT) return proxies

  const proxyGroups: string[] = []
  const proxyNodes: string[] = []
  proxies.forEach((proxy) => (isProxyGroup(proxy) ? proxyGroups : proxyNodes).push(proxy))

  const latencyOf = (name: string) => {
    const latency = latencyMap.get(name)!
    return latency === 0 ? Infinity : latency
  }
  const compareLatency = (a: string, b: string) => {
    const la = latencyOf(a)
    const lb = latencyOf(b)
    if (la === lb) return a.localeCompare(b)
    return la - lb
  }
  const scoreOf = (name: string) => {
    const score = nodeScore(name)?.score
    return typeof score === 'number' && Number.isFinite(score) ? score : null
  }
  const compareScore = (a: string, b: string, desc: boolean) => {
    const sa = scoreOf(a)
    const sb = scoreOf(b)
    if (sa !== null && sb === null) return -1
    if (sa === null && sb !== null) return 1
    if (sa !== null && sb !== null && sa !== sb) return desc ? sb - sa : sa - sb
    return compareLatency(a, b)
  }
  const sortMap: Record<string, (a: string, b: string) => number> = {
    [PROXY_SORT_TYPE.NAME_ASC]: (a, b) => a.localeCompare(b),
    [PROXY_SORT_TYPE.NAME_DESC]: (a, b) => b.localeCompare(a),
    [PROXY_SORT_TYPE.LATENCY_ASC]: compareLatency,
    [PROXY_SORT_TYPE.LATENCY_DESC]: (a, b) => compareLatency(b, a),
    [PROXY_SORT_TYPE.SCORE_ASC]: (a, b) => compareScore(a, b, false),
    [PROXY_SORT_TYPE.SCORE_DESC]: (a, b) => compareScore(a, b, true),
  }
  return proxyGroups.concat(proxyNodes.sort(sortMap[proxySortType.value]))
}
