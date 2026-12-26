import {
  deleteFixedProxyAPI,
  disconnectByIdAPI,
  fetchProxiesAPI,
  fetchProxyGroupLatencyAPI,
  fetchProxyProviderAPI,
  isSingBox,
  selectProxyAPI,
} from '@/api'
import { fetchLatencyQueue, testStoredLatencyStream } from '@/api/openbox'
import {
  DIRECT_TEST_URL,
  GLOBAL,
  IPV6_TEST_URL,
  NOT_CONNECTED,
  PROXY_TAB_TYPE,
  PROXY_TYPE,
  TEST_URL,
} from '@/constant'
import { isProxyGroup } from '@/helper'
import { iconUrlFor } from '@/helper/iconUrl'
import { summarizeLatencyReasons } from '@/helper/latencyReason'
import { dismissNotification, showNotification } from '@/helper/notification'
import { i18n } from '@/i18n'
import {
  applyServerHistory,
  latencyHistory,
  loadLatencyHistory,
  nextLatencyHistorySeq,
  syncLatencyHistory,
} from '@/store/latencyHistory'
import {
  failoverDisplayName,
  failoverGroupByTag,
  failoverLaneOfTag,
  failoverMembersOf,
  isFailoverGroup,
  isFailoverInternalTag,
  isManualFailoverLaneTag,
} from '@/store/openboxFailover'
import { unlockPolicyDisplayName } from '@/store/openboxPolicyState'
import {
  loadOpenboxNodeGroups,
  loadOpenboxSiteSets,
  managedOutbounds,
  nodeProviders,
  nodeUpstreams,
  siteSetIcons,
  siteSetIconScales,
  siteSetNames,
} from '@/store/openboxSiteSets'
import type { History, Proxy, ProxyProvider } from '@/types'
import { useStorage } from '@vueuse/core'
import { last } from 'lodash'
import pLimit from 'p-limit'
import { computed, ref, watch } from 'vue'
import { activeConnections, closedConnections } from './connections'
import {
  automaticDisconnection,
  directTestUrl,
  groupTestUrls,
  iconReflectList,
  independentLatencyTest,
  IPv6test,
  speedtestExpectedStatus,
  speedtestTimeout,
  speedtestUrl,
} from './settings'
import { initSmartWeights } from './smart'

export const proxiesFilter = ref('')
export const proxiesTabShow = useStorage<PROXY_TAB_TYPE>(
  'cache/proxies-tab-show',
  PROXY_TAB_TYPE.POLICY,
)

export const proxyGroupList = ref<string[]>([])
export const proxyMap = ref<Record<string, Proxy>>({})
export const IPv6Map = useStorage<Record<string, boolean>>('config/ipv6-map', {})
export const hiddenGroupMap = useStorage<Record<string, boolean>>('config/hidden-group-map', {})
export const proxyProviederList = ref<ProxyProvider[]>([])

// 出站类型 → 档案里分组的 kind('direct' / 'block'),对齐上游按 kind 铺图标的口径。
// 内核给的类型是 'Direct' / 'Block' / 'Reject' / 'RejectDrop' 之类(大小写不一),
// 这里统一小写后归类;认不出来返回空串,不参与传播。
const outboundKindOf = (type: string | undefined): string => {
  const t = String(type || '').toLowerCase()
  if (t === 'direct') return 'direct'
  if (t === 'block' || t === 'reject' || t === 'rejectdrop' || t === 'reject-drop') return 'block'
  return ''
}

const AUTO_REFRESHABLE_PROXY_TYPES = new Set([PROXY_TYPE.Fallback, PROXY_TYPE.URLTest])
const MIN_AUTO_REFRESH_INTERVAL_MS = 30 * 1000
const MAX_AUTO_REFRESH_INTERVAL_MS = 24 * 60 * 60 * 1000
const AUTO_REFRESH_INTERVAL_JITTER_RATIO = 0.35

const getMedian = (values: number[]) => {
  const sorted = [...values].sort((prev, next) => prev - next)
  const middle = Math.floor(sorted.length / 2)

  if (sorted.length % 2 === 0) {
    return (sorted[middle - 1] + sorted[middle]) / 2
  }

  return sorted[middle]
}

const getHistoryIntervals = (history: History) => {
  const intervals: number[] = []

  for (let index = 1; index < history.length; index++) {
    const prevTime = Date.parse(history[index - 1].time)
    const currentTime = Date.parse(history[index].time)

    if (!Number.isFinite(prevTime) || !Number.isFinite(currentTime)) {
      continue
    }

    const interval = currentTime - prevTime

    if (interval < MIN_AUTO_REFRESH_INTERVAL_MS || interval > MAX_AUTO_REFRESH_INTERVAL_MS) {
      continue
    }

    intervals.push(interval)
  }

  return intervals.slice(-4)
}

const hasStableIntervals = (intervals: number[]) => {
  if (intervals.length < 2) {
    return false
  }

  const median = getMedian(intervals)

  return intervals.every((interval) => {
    return Math.abs(interval - median) <= median * AUTO_REFRESH_INTERVAL_JITTER_RATIO
  })
}

export const inferProxyAutoRefreshIntervalMs = (proxyName: string) => {
  const proxy = proxyMap.value[proxyName]

  if (!proxy?.history?.length) {
    return null
  }

  const intervals = getHistoryIntervals(proxy.history)

  if (!intervals.length) {
    return null
  }

  const medianInterval = getMedian(intervals)
  const proxyType = proxy.type.toLowerCase() as PROXY_TYPE

  if (AUTO_REFRESHABLE_PROXY_TYPES.has(proxyType)) {
    return medianInterval
  }

  if (hasStableIntervals(intervals)) {
    return medianInterval
  }

  return null
}

export const getProxyAutoRefreshSchedule = (proxyName: string) => {
  const proxy = proxyMap.value[proxyName]
  const intervalMs = inferProxyAutoRefreshIntervalMs(proxyName)
  const latestHistory = last(proxy?.history)

  if (!intervalMs || !latestHistory) {
    return null
  }

  const latestTime = Date.parse(latestHistory.time)

  if (!Number.isFinite(latestTime)) {
    return null
  }

  return {
    intervalMs,
    dueAt: latestTime + intervalMs,
  }
}

const speedtestUrlWithDefault = computed(() => {
  return speedtestUrl.value || TEST_URL
})

// 511 Me():能挂测速地址 / 期望状态码的托管组(自动择优、故障转移、负载均衡,含故障转移内部页签子组)
const managedTestGroup = (name?: string) => {
  if (!name) return undefined
  const lane = failoverLaneOfTag(name)
  const group = lane?.group ?? managedOutbounds.value.find((g) => g.name === name)
  return group && ['urltest', 'failover', 'loadbalance'].includes(group.type) ? group : undefined
}

export const getTestUrl = (groupName?: string) => {
  // 511 de():托管组优先用自己的 testUrl,其次才看独立延迟测试的按组地址
  const managed = managedTestGroup(groupName)
  if (managed) {
    return managed.testUrl || speedtestUrlWithDefault.value
  }
  if (!groupName || !independentLatencyTest.value) {
    return speedtestUrlWithDefault.value
  }

  const groupTestUrl = groupTestUrls.value.find((item) => item.name === groupName)

  if (groupTestUrl) {
    return groupTestUrl.url
  }

  const proxyNode =
    proxyMap.value[groupName] || proxyProviederList.value.find((p) => p.name === groupName)

  return proxyNode?.testUrl || speedtestUrlWithDefault.value
}

// 511 Xt():组的期望状态码,空 = 跟随全局设置
export const getTestExpectedStatus = (groupName?: string) =>
  managedTestGroup(groupName)?.expectedStatus || speedtestExpectedStatus.value

// 对齐 511/521 延迟历史口径:
//   - 节点/组先按有效测速地址 url + 期望状态 expected 过滤服务端攒的历史(内核 history 不带这两个字段,只作兜底);
//   - 独立延迟测试(非 sing-box)按测速地址分开记,优先看内核 extra[url].history,再回退到过滤后的服务端历史;
//   - 直连节点固定看 directTestUrl、不校验 expected;
//   - 自动择优 / 故障转移 / 负载均衡组用组自己的 testUrl + expectedStatus,故障转移组再并上当前页签的实时检测结果
//     (成功结果之后同地址的新样本也要接回去);
//   - 服务端没有记录时退回内核 /proxies 的 history。
type LatencyLaneSample = {
  ok?: boolean | null
  delay?: number | null
  at?: number
  reason?: string | null
  kind?: string | null
}
const filterLatencyHistory = (
  history:
    | readonly {
        time: string
        delay: number
        node?: string
        reason?: string
        url?: string
        expected?: string
        [key: string]: unknown
      }[]
    | undefined,
  url: string,
  expected: string,
  lane?: LatencyLaneSample | null,
) => {
  const list = (history ?? []).filter(
    (item) => item.url === url && (item.expected || '') === expected,
  )
  if (lane === undefined) return list
  if (
    !lane ||
    typeof lane.ok !== 'boolean' ||
    !Number.isFinite(lane.at) ||
    (lane.at as number) <= 0
  )
    return []
  const at = lane.at as number
  const derived: {
    time: string
    delay: number
    url: string
    expected: string
    reason: string | undefined
    node?: string
  } = {
    time: new Date(at).toISOString(),
    delay: (lane.ok && lane.delay) || 0,
    url,
    expected,
    reason: lane.kind || lane.reason || undefined,
  }
  const after = lane.ok ? list.filter((item) => Date.parse(item.time) > at) : []
  return [...list.filter((item) => Date.parse(item.time) < at), derived, ...after].slice(-10)
}

const failoverLaneSample = (
  groupName: string,
  node: string,
  url: string,
  expected: string,
): LatencyLaneSample | null | undefined => {
  const status = failoverGroupByTag.value.get(groupName)
  if (
    !status ||
    status.settings.testUrl !== url ||
    ((status.settings as { expectedStatus?: string }).expectedStatus || '') !== expected
  ) {
    return undefined
  }
  return status.lanes.find((item) => Object.prototype.hasOwnProperty.call(item.nodes, node))?.nodes[
    node
  ]
}

const managedGroupFor = (proxyName: string, groupName?: string) =>
  managedTestGroup(groupName) ||
  managedTestGroup(proxyName) ||
  managedTestGroup(resolveProxyName(proxyName))

// 511 fx():name/groupName/当前节点里有没有自动测速的托管组
export const hasManagedTestGroup = (proxyName: string, groupName?: string) =>
  Boolean(managedGroupFor(proxyName, groupName))

// 521 mM():托管组的时间线按组自己的测速地址/期望状态过滤,故障转移并上当前页签的实时结果;
// 负载均衡组按当前成员取并标上 node;普通托管组把当前选中叶子的样本并到组样本之后。
export const getManagedHistoryByName = (proxyName: string, groupName?: string) => {
  const managed = managedGroupFor(proxyName, groupName)
  if (!managed) return []
  const url = getTestUrl(managed.name)
  const expected = getTestExpectedStatus(managed.name)
  const resolved = getNowProxyNodeName(proxyName)
  const isLoadBalance =
    proxyMap.value[resolveProxyName(proxyName)]?.type?.toLowerCase() === PROXY_TYPE.LoadBalance
  const isDirect = outboundLatencyKind(resolved) === 'direct'
  const effectiveUrl = isDirect ? directTestUrl.value || DIRECT_TEST_URL : url
  const effectiveExpected = isDirect ? '' : expected
  const laneOf = (node: string) =>
    !isDirect && managed.type === 'failover'
      ? failoverLaneSample(managed.name, node, url, expected)
      : undefined
  if (isLoadBalance) {
    return filterLatencyHistory(
      latencyHistory.value[resolved],
      effectiveUrl,
      effectiveExpected,
      laneOf(resolved),
    ).map((item) => ({ ...item, node: resolved }))
  }
  if (!proxyMap.value[proxyName]?.all?.length) {
    return filterLatencyHistory(
      latencyHistory.value[resolved],
      effectiveUrl,
      effectiveExpected,
      laneOf(resolved),
    )
  }
  const own = filterLatencyHistory(latencyHistory.value[proxyName], url, expected)
  if (!resolved || resolved === proxyName) return own
  const selected = filterLatencyHistory(
    latencyHistory.value[resolved],
    effectiveUrl,
    effectiveExpected,
    laneOf(resolved),
  )
  if (!selected.length) return own
  if (!own.length) return selected.map((item) => ({ ...item, node: item.node || resolved }))
  const latestOwnTime = Date.parse(own[own.length - 1].time)
  const newer = selected.filter((item) => Date.parse(item.time) > latestOwnTime)
  return newer.length
    ? [...own, ...newer.map((item) => ({ ...item, node: item.node || resolved }))].slice(-10)
    : own
}

// 521 nS():延迟历史(过滤后的服务端历史优先,没有再看内核 history;独立延迟测试走节点自己的 extra[url])
// 521:普通节点如果服务端样本带 url,也按当前有效测速地址+期望状态过滤;直连固定用直连地址。
export const getHistoryByName = (proxyName: string, groupName?: string) => {
  const resolved = getNowProxyNodeName(proxyName)
  const kind = outboundLatencyKind(resolved)
  if (kind === 'block') return []
  if (independentLatencyTest.value && !isSingBox.value) {
    const proxyNode = proxyMap.value[proxyName]
    if (!proxyNode) return []
    const url = kind === 'direct' ? directTestUrl.value || DIRECT_TEST_URL : getTestUrl(groupName)
    const expected = kind === 'direct' ? '' : getTestExpectedStatus(groupName)
    const extra = proxyNode.extra?.[url]?.history
    if (extra?.length) return extra
    return filterLatencyHistory(latencyHistory.value[resolved], url, expected)
  }
  const managed = managedGroupFor(proxyName, groupName)
  if (managed) {
    const url = getTestUrl(managed.name)
    const expected = getTestExpectedStatus(managed.name)
    const lane =
      managed.type === 'failover'
        ? failoverLaneSample(managed.name, resolved, url, expected)
        : undefined
    const list = filterLatencyHistory(latencyHistory.value[resolved], url, expected, lane)
    if (list.length || kind !== 'direct') return list
    return filterLatencyHistory(
      latencyHistory.value[resolved],
      directTestUrl.value || DIRECT_TEST_URL,
      '',
    )
  }
  const recorded = latencyHistory.value[resolved]
  if (recorded?.length) {
    if (recorded.some((item) => Boolean(item.url))) {
      const url = kind === 'direct' ? directTestUrl.value || DIRECT_TEST_URL : getTestUrl(groupName)
      const expected = kind === 'direct' ? '' : getTestExpectedStatus(groupName)
      return filterLatencyHistory(recorded, url, expected)
    }
    return recorded
  }
  return proxyMap.value[resolved]?.history
}

// 521 sc():单节点/组实际该用的测速地址。直连走直连地址;托管组走组自己的 testUrl;
// 其余按 groupName 查独立延迟测试/全局设置;调用方不再自己拼 getTestUrl。
export const getEffectiveTestUrl = (proxyName?: string, groupName?: string) => {
  const resolved = getNowProxyNodeName(proxyName ?? '')
  if (outboundLatencyKind(resolved) === 'direct') {
    return directTestUrl.value || DIRECT_TEST_URL
  }
  const managed = managedGroupFor(proxyName ?? '', groupName)
  return getTestUrl(managed?.name ?? groupName)
}

export const getLatencyByName = (proxyName: string, groupName?: string) => {
  return last(getHistoryByName(proxyName, groupName))?.delay ?? NOT_CONNECTED
}

export const getProxyProviderName = (proxyName: string) => {
  const proxyNode = proxyMap.value[proxyName]

  return (
    proxyNode?.['provider-name'] ||
    proxyProviederList.value.find((group) => group.proxies.some((node) => node.name === proxyName))
      ?.name ||
    ''
  )
}

export const getIPv6ByName = (proxyName: string) => {
  return IPv6Map.value[getNowProxyNodeName(proxyName)]
}

let fetchTime = 0

let openboxMetaPromise: Promise<unknown> | null = null
const ensureOpenboxMeta = () => {
  if (siteSetIcons.value.size && managedOutbounds.value.length) return Promise.resolve()
  if (!openboxMetaPromise) {
    openboxMetaPromise = Promise.allSettled([
      loadOpenboxSiteSets(),
      loadOpenboxNodeGroups(),
    ]).finally(() => {
      openboxMetaPromise = null
    })
  }
  return openboxMetaPromise
}

export const fetchProxies = async (options?: { force?: boolean }) => {
  const nowTime = Date.now()

  fetchTime = nowTime

  // 站点集图标 / 节点管理图标 / 节点归属这几份 Open-Box 自己的数据要先到,下面注入图标
  // 才有东西可注入。代理页、订阅页会自己刷新它们;规则页、连接页这类只调 fetchProxies 的
  // 页面靠这里兜底加载一次,否则那些页面上的站点集/组就没有图标。
  await ensureOpenboxMeta()
  const [proxyRes, providerRes] = await Promise.all([fetchProxiesAPI(), fetchProxyProviderAPI()])
  const proxyData = proxyRes.data
  const providerData = providerRes.data

  if (fetchTime !== nowTime) {
    return
  }

  const sortIndex = proxyData.proxies[GLOBAL].all ?? []
  const allProviderProxies: Record<string, Proxy> = {}
  const providers = Object.values(providerData.providers).filter(
    (provider) => provider.name !== 'default' && provider.vehicleType !== 'Compatible',
  )

  for (const provider of providers) {
    for (const proxy of provider.proxies) {
      proxy['provider-name'] ||= provider.name
      allProviderProxies[proxy.name] = proxy
    }
  }

  proxyMap.value = Object.fromEntries(
    Object.entries({
      ...allProviderProxies,
      ...proxyData.proxies,
    }).map(([name, proxy]) => {
      return [
        name,
        {
          ...(allProviderProxies[name] ?? {}),
          ...proxy,
        },
      ]
    }),
  )
  // 延迟时间线由服务端攒(见 store/latencyHistory.ts),拉节点数据时顺带拉一份
  // 516:force 时跳过在途的旧加载(轮询发现版本变了/批量测速收尾需要最新一份)
  void loadLatencyHistory({ force: options?.force })
  // 故障转移的内部子组(__fo:…)是内核出站但不是用户组:不开卡片、不进组列表
  proxyGroupList.value = Object.values(proxyData.proxies)
    .filter(
      (proxy) => proxy.all?.length && proxy.name !== GLOBAL && !isFailoverInternalTag(proxy.name),
    )
    .sort((prev, next) => {
      const prevIndex = sortIndex.indexOf(prev.name)
      const nextIndex = sortIndex.indexOf(next.name)

      if (prevIndex === -1 && nextIndex === -1) {
        return 0
      }
      if (prevIndex === -1) {
        return 1
      }
      if (nextIndex === -1) {
        return -1
      }
      // 都在 sortIndex 中，按索引排序
      return prevIndex - nextIndex
    })
    .map((proxy) => proxy.name)

  proxyProviederList.value = providers

  const smartGroups: string[] = []
  // 516:IPv6 检测结果按节点 extra 里最新一次 IPv6 历史给出 true/false(以前只会写 true),
  // 等循环结束后按当前 proxyMap 剪掉已经不存在的节点再整体写回,不留残余
  const ipv6FromExtra = new Map<string, boolean>()

  Object.entries(proxyMap.value).forEach(([name, proxy]) => {
    const iconReflect = iconReflectList.value.find((icon) => icon.name === name)

    if (iconReflect) {
      proxyMap.value[name].icon = iconReflect.icon
    }
    if (IPv6test.value && proxy.extra?.[IPV6_TEST_URL]?.history?.length) {
      ipv6FromExtra.set(name, getIPv6FromExtra(proxy))
    }

    if (proxy.type.toLowerCase() === PROXY_TYPE.Smart) {
      smartGroups.push(name)
    }
  })

  {
    const next: Record<string, boolean> = {}
    let changed = false
    for (const name of Object.keys(IPv6Map.value)) {
      if (Object.prototype.hasOwnProperty.call(proxyMap.value, name))
        next[name] = IPv6Map.value[name]
      else changed = true
    }
    for (const [name, value] of ipv6FromExtra) {
      if (next[name] !== value) {
        next[name] = value
        changed = true
      }
    }
    if (changed) IPv6Map.value = next
  }

  // 「节点管理」里的条目(节点组 + 内置的直连/拒绝)带上自己的图标——用户在那边挑的
  // 那个。用户在面板设置里另配过图标(iconReflect)的优先,不覆盖。
  // 内核的 clash_api 未必把 direct/block 出站列出来;没列的话补一条,站点集/组的成员
  // 列表里它才显示得出来(否则只剩一个光秃秃的名字)。
  // 站点集在「分流与策略」里挑的图标:策略卡片标题左边那个大图标就是它
  // 站点集图标覆盖 zashboard 残留的 iconReflect 映射:「自定义图标」那套设置已从面板去掉,
  // 浏览器里留着的旧映射不该再把站点集自己挑的图标顶掉。解析不出来的码退回彩色地球。
  for (const [name, code] of siteSetIcons.value) {
    const entry = proxyMap.value[name]
    if (!entry) continue
    const url = iconUrlFor(code) || iconUrlFor('globe:earth-meridians')
    if (url) entry.icon = url
    entry.iconScale = siteSetIconScales.value.get(name) || 0
  }

  for (const item of managedOutbounds.value) {
    if (item.enabled === false) continue
    if (!proxyMap.value[item.name]) {
      if (!item.kind) continue
      proxyMap.value[item.name] = {
        name: item.name,
        type: item.kind === 'direct' ? 'Direct' : 'Block',
        udp: true,
        history: [],
      } as unknown as Proxy
    }
    // 带 kind 的内置分组(直连 / 拒绝):图标不只给它自己,还要给**所有同 kind 的出站**。
    // 内核的 clash_api 里拒绝出站可能叫 REJECT / REJECT-DROP 等多个名字,或者根本没列出来;
    // 档案里只有一个 kind=block 的「拒绝」组。上游就是按 kind 批量铺的(见其
    // `if (l.kind) for (...) sameKind.push(f)` 那段),main 之前只给了组自己,
    // 于是连接页 / 链路上那些出站的标签前面没有图标(2026-11-26 比对发现)。
    const sameKind: Proxy[] = [proxyMap.value[item.name]]
    if (item.kind) {
      for (const [otherName, other] of Object.entries(proxyMap.value)) {
        if (otherName === item.name) continue
        if (outboundKindOf(other.type) !== item.kind) continue
        sameKind.push(other)
      }
    }
    const iconURL = item.icon ? iconUrlFor(item.icon) : ''
    for (const target of sameKind) {
      if (iconURL) target.icon = iconURL
      target.iconScale = item.iconScale || 0
    }
    // 故障转移的内部子组(__fo:组id:页签id)带页签自己的图标,没挑就继承父组的:链路和穿透里显示的是页签
    if (item.type === 'failover') {
      for (const lane of item.lanes ?? []) {
        const head = `__fo:${item.id}:${lane.id}`
        const code = lane.icon || item.icon
        for (const key of Object.keys(proxyMap.value)) {
          if (key !== head && !(key.startsWith(head) && /^~+$/.test(key.slice(head.length))))
            continue
          const url = code ? iconUrlFor(code) : ''
          if (url) proxyMap.value[key].icon = url
          proxyMap.value[key].iconScale = item.iconScale || 0
        }
      }
    }
  }

  // 节点标上来自哪条订阅:「节点根据提供商分组」按 provider-name 分段,内核不给,这里补
  for (const [tag, provider] of nodeProviders.value) {
    const entry = proxyMap.value[tag]
    if (entry && !entry['provider-name']) entry['provider-name'] = provider
  }

  if (smartGroups.length > 0) {
    initSmartWeights(smartGroups)
  }

  repairStaleUrlTestGroups()
}

// 自动择优组"当前选中的线路已经失效":内核在经这个组拨号失败时,只把该节点的延迟记录删掉,
// 并不重新择优(sing-box protocol/group/urltest.go 的 DialContext),要等这个组自己的定时
// 检查(按组设定的间隔)才切走;而组闲置久了连定时检查都会停。所以"选中的节点没有延迟记录"
// 就是这条线路已经不通、而且没人来修的信号。
export const isUrlTestGroupStale = (groupName: string) => {
  if (!isSingBox.value) return false

  const group = proxyMap.value[groupName]

  if (!group || group.type?.toLowerCase() !== PROXY_TYPE.URLTest || !group.now) {
    return false
  }

  // 对齐 511 Xz():与服务端历史口径一致(有服务端记录时以它为准)
  return getLatencyByName(group.now, groupName) === NOT_CONNECTED
}

// 看到这种组就替它强制重测一次(/group/<name>/delay):内核测完会立刻重新择优,用户不用自己去点闪电。
// 515 起与上游一致改为队列 + 单跑(stale repair):只在 sing-box 下有意义;后台标签页
// (document.hidden)不跑、队列清掉;设置保存或切走 sing-box 时整体作废(代际 +1)并清队;
// 同一个组同一节点在自己组的 interval 内不重复补测;当前节点变了就算新的失效事件。
const DEFAULT_URLTEST_INTERVAL = 5 * 60 * 1000
type StaleRepairTask = { groupName: string; node: string; configGen: number }
const staleRepairQueue = new Map<string, StaleRepairTask>()
const staleRepairDone = new Map<string, { at: number; node: string; configGen: number }>()
let staleRepairRunning = false
let staleRepairCurrent: StaleRepairTask | null = null
let staleRepairConfigGen = 0
let staleRepairQueueGen = 0

const resetStaleRepair = () => {
  staleRepairConfigGen += 1
  staleRepairQueueGen += 1
  staleRepairQueue.clear()
  staleRepairDone.clear()
  // 516:IPv6 检测结果也跟着作废(设置保存 / 切走 sing-box 之后旧结果不再可信)
  if (Object.keys(IPv6Map.value).length > 0) IPv6Map.value = {}
}
if (typeof window !== 'undefined') {
  window.addEventListener('openbox:settings-saved', resetStaleRepair)
}
watch(isSingBox, (enabled) => {
  if (!enabled) resetStaleRepair()
})
const isDocumentHidden = () => typeof document !== 'undefined' && !!document.hidden

const groupIntervalMs = (groupName: string) => {
  const raw = managedOutbounds.value.find((group) => group.name === groupName)?.interval
  if (!raw) return DEFAULT_URLTEST_INTERVAL
  const match = /^(\d+)(s|m|h)$/.exec(raw.trim())
  if (!match) return DEFAULT_URLTEST_INTERVAL
  const value = Number(match[1])
  if (!Number.isFinite(value) || value <= 0) return DEFAULT_URLTEST_INTERVAL
  const unit = match[2]
  return value * (unit === 's' ? 1000 : unit === 'm' ? 60_000 : 3_600_000)
}

const staleRepairSnapshot = (groupName: string, configGen: number): StaleRepairTask | null => {
  if (
    !isSingBox.value ||
    configGen !== staleRepairConfigGen ||
    !proxyGroupList.value.includes(groupName)
  )
    return null
  if (!isUrlTestGroupStale(groupName)) return null
  const node = proxyMap.value[groupName]?.now
  return node ? { groupName, node, configGen } : null
}

const staleRepairFresh = (task: StaleRepairTask, now: number) => {
  const done = staleRepairDone.get(task.groupName)
  return (
    !!done &&
    done.node === task.node &&
    done.configGen === task.configGen &&
    now - done.at < groupIntervalMs(task.groupName)
  )
}

// sing-box 把超时节点的 history 删除,服务端看不到正文;每批第一次开测前先让服务端按内核启动时间
// 判定这次是否真的是超时(重启造成的整批清空不会误记),再让内核重测并择优。后续 syncLatencyHistory
// 会把新节点的延迟补进服务端历史,悬浮框顶部自然变成「新节点 + 新延迟」,紧接着旧节点「超时」。
const runStaleRepairQueue = async () => {
  if (staleRepairRunning) return
  staleRepairRunning = true
  try {
    while (staleRepairQueue.size > 0 && isSingBox.value && !isDocumentHidden()) {
      const configGen = staleRepairConfigGen
      const queueGen = staleRepairQueueGen
      const batchSize = staleRepairQueue.size
      let synced = false
      let repaired = 0
      for (let index = 0; index < batchSize; index++) {
        if (!isSingBox.value || isDocumentHidden()) {
          staleRepairQueue.clear()
          break
        }
        if (configGen !== staleRepairConfigGen || queueGen !== staleRepairQueueGen) break
        const first = staleRepairQueue.entries().next().value
        if (!first) break
        const [groupName, queued] = first
        staleRepairQueue.delete(groupName)
        const snapshot = staleRepairSnapshot(groupName, configGen)
        if (!snapshot || snapshot.node !== queued.node || staleRepairFresh(snapshot, Date.now()))
          continue
        if (!synced) {
          try {
            await syncLatencyHistory()
          } catch {}
          synced = true
          if (
            configGen !== staleRepairConfigGen ||
            queueGen !== staleRepairQueueGen ||
            isDocumentHidden()
          ) {
            if (isDocumentHidden()) staleRepairQueue.clear()
            break
          }
          const latest = staleRepairSnapshot(groupName, configGen)
          if (!latest || latest.node !== queued.node || staleRepairFresh(latest, Date.now()))
            continue
        }
        staleRepairCurrent = queued
        staleRepairDone.set(groupName, { at: Date.now(), node: queued.node, configGen })
        try {
          await fetchProxyGroupLatencyAPI(
            groupName,
            getTestUrl(groupName),
            Math.max(1000, speedtestTimeout.value),
            {
              force: false,
              priority: 'background',
            },
          )
          repaired += 1
        } catch {
        } finally {
          if (staleRepairCurrent === queued) staleRepairCurrent = null
          if (
            configGen === staleRepairConfigGen &&
            staleRepairSnapshot(groupName, configGen)?.node === queued.node
          ) {
            staleRepairDone.set(groupName, { at: Date.now(), node: queued.node, configGen })
          }
        }
      }
      if (
        repaired > 0 &&
        isSingBox.value &&
        !isDocumentHidden() &&
        configGen === staleRepairConfigGen &&
        queueGen === staleRepairQueueGen
      ) {
        try {
          await syncLatencyHistory()
        } catch {}
        if (
          isSingBox.value &&
          !isDocumentHidden() &&
          configGen === staleRepairConfigGen &&
          queueGen === staleRepairQueueGen
        ) {
          try {
            await fetchProxies()
          } catch {}
        }
      }
    }
  } finally {
    staleRepairCurrent = null
    staleRepairRunning = false
  }
}

const repairStaleUrlTestGroups = (options?: { enqueue?: boolean }) => {
  if (!isSingBox.value) {
    resetStaleRepair()
    return
  }
  const now = Date.now()
  const listed = new Set(proxyGroupList.value)
  for (const [groupName, queued] of [...staleRepairQueue.entries()]) {
    if (
      queued.configGen !== staleRepairConfigGen ||
      !listed.has(groupName) ||
      !isUrlTestGroupStale(groupName)
    )
      staleRepairQueue.delete(groupName)
  }
  for (const [groupName, done] of [...staleRepairDone.entries()]) {
    if (
      done.configGen !== staleRepairConfigGen ||
      !listed.has(groupName) ||
      !isUrlTestGroupStale(groupName)
    )
      staleRepairDone.delete(groupName)
  }
  if (options?.enqueue === false || isDocumentHidden()) return
  for (const groupName of proxyGroupList.value) {
    const snapshot = staleRepairSnapshot(groupName, staleRepairConfigGen)
    if (!snapshot) {
      staleRepairDone.delete(groupName)
      staleRepairQueue.delete(groupName)
      continue
    }
    if (
      (staleRepairCurrent &&
        staleRepairCurrent.groupName === snapshot.groupName &&
        staleRepairCurrent.node === snapshot.node &&
        staleRepairCurrent.configGen === snapshot.configGen) ||
      staleRepairFresh(snapshot, now)
    ) {
      continue
    }
    const queued = staleRepairQueue.get(groupName)
    if (queued && queued.node === snapshot.node && queued.configGen === snapshot.configGen) continue
    staleRepairQueue.set(groupName, snapshot)
  }
  if (staleRepairQueue.size > 0) void runStaleRepairQueue()
}

// 这个组的节点卡片 / 圆点能不能点了切换:只有 selector(而且不是故障转移组)由用户手动选;自动择优组由内核按
// 测速定、故障转移组(含它的内部页签子组)由面板按检测结果切,卡片和圆点不响应点击,也就没有「不能手动指定」的提示
export const isManualSelectable = (groupName?: string) => {
  if (!groupName) return false
  const g = proxyMap.value[groupName]
  if (!g || String(g.type || '').toLowerCase() !== 'selector') return false
  if (isFailoverInternalTag(groupName)) return isManualFailoverLaneTag(groupName)
  return !managedOutbounds.value.some((m) => m.name === groupName && m.type === 'failover')
}

// 手动切换的乐观目标(对齐上游 v0.1.524 的共享 target map):发出切换请求前先记下来,
// 代理卡片/策略穿透立即按新选择显示;请求成功后清掉等内核 /proxies 确认,失败则回滚到 confirmedNow。
export interface PendingProxySelection {
  target: string
  seq: number
  confirmedNow: string
}
export const pendingProxySelections = ref<Record<string, PendingProxySelection>>({})
export const pendingProxySelectionFor = (groupName: string) =>
  pendingProxySelections.value[groupName]?.target ?? ''
const proxySelectionSeq = new Map<string, number>()

export const handlerProxySelect = async (proxyGroupName: string, proxyName: string) => {
  const proxyGroup = proxyMap.value[proxyGroupName]
  if (!proxyGroup) return false

  if (proxyGroup.type.toLowerCase() === PROXY_TYPE.LoadBalance) return false
  // 内核只允许对 selector 下发选择,对自动择优组会直接回 "Must be a Selector"。
  // 与其把那句英文连着 encode 过的请求路径弹给用户,不如在这里就说清楚:这个组的节点
  // 是按测速自己选的,想换就点它的闪电重测一次(见 ProxyNodeCard 的闪电)。
  if (proxyGroup.type.toLowerCase() === PROXY_TYPE.URLTest) {
    showNotification({
      content: 'urlTestManualSelectTip',
      // 故障转移的内部子组显示成页签名,不露 __fo: 技术 tag
      params: { name: failoverDisplayName(proxyGroupName) },
      type: 'alert-info',
    })
    return false
  }
  // 故障转移组:底层虽然是 selector,但主备由面板服务端按检测结果切,手动点了下一轮也会被纠回去
  if (managedOutbounds.value.some((g) => g.name === proxyGroupName && g.type === 'failover')) {
    showNotification({
      content: 'failoverManualSelectTip',
      params: { name: proxyGroupName },
      type: 'alert-info',
    })
    return false
  }
  const pending = pendingProxySelections.value[proxyGroupName]
  if (pending?.target === proxyName) return false
  if (proxyGroup.now === proxyName && !pending) {
    await fetchProxies()
    if (proxyGroup.now === proxyName) return false
  }

  const previousNow = proxyGroup.now
  const confirmedNow = pending?.confirmedNow ?? previousNow
  const seq = (proxySelectionSeq.get(proxyGroupName) ?? 0) + 1
  proxySelectionSeq.set(proxyGroupName, seq)
  pendingProxySelections.value = {
    ...pendingProxySelections.value,
    [proxyGroupName]: { target: proxyName, seq, confirmedNow },
  }
  // 乐观更新:策略穿透的嵌套层和卡片立即跟着用户点的目标走,不等切换请求返回。
  proxyGroup.now = proxyName

  // 切换通常很快,超过 350ms 还没返回才弹「正在切换」,返回后立即关掉
  const switchingKey = `policy-switching:${proxyGroupName}`
  let switchingShown = false
  const switchingTimer = setTimeout(() => {
    switchingShown = true
    showNotification({
      content: 'policyOutboundSwitching',
      params: { group: proxyGroupName, outbound: proxyName },
      type: 'alert-info',
      key: switchingKey,
      timeout: 0,
    })
  }, 350)
  let ok = false
  try {
    await selectProxyAPI(proxyGroupName, proxyName)
    ok = true
  } catch (error) {
    if (proxySelectionSeq.get(proxyGroupName) === seq) {
      const rest = { ...pendingProxySelections.value }
      delete rest[proxyGroupName]
      pendingProxySelections.value = rest
      const current = proxyMap.value[proxyGroupName]
      if (current && current.now === proxyName) current.now = confirmedNow
    }
    throw error
  } finally {
    clearTimeout(switchingTimer)
    if (switchingShown) dismissNotification(switchingKey)
  }
  if (ok && proxySelectionSeq.get(proxyGroupName) === seq) {
    const rest = { ...pendingProxySelections.value }
    delete rest[proxyGroupName]
    pendingProxySelections.value = rest
    const current = proxyMap.value[proxyGroupName]
    if (current) current.now = proxyName
  }

  if (automaticDisconnection.value) {
    activeConnections.value
      .filter((c) => c.chains.includes(proxyGroupName))
      .forEach((c) => disconnectByIdAPI(c.id))
  }
  fetchProxies()
  return true
}

// 提示里的组名:内置直连/拒绝用显示名、故障转移内部页签子组显示页签名,不露 __fo: 技术 tag
const getNameForNotification = (name: string, url: string) => {
  const shown = outboundDisplayName(name)
  if (independentLatencyTest.value) {
    return `${shown}\n@${url}`
  }

  return shown
}

const TIP_KEY = 'testLatencyOneByOneWithTip'

type OpenboxLatencyJob = {
  tag: string
  url: string
  expected?: string
  record?: boolean
}

// 511 Ne():沿内核 now 一路走到末端节点(用于把成员换算成真正的叶子节点 tag)
const resolveNowNodeName = (name: string) => {
  let node = proxyMap.value[name]
  if (!name || !node) return name
  const seen = new Set<string>([name])
  for (;;) {
    const nextName = node.now
    if (!nextName || nextName === node.name || seen.has(nextName)) break
    const nextNode = proxyMap.value[nextName]
    if (!nextNode) return node.name
    seen.add(nextName)
    node = nextNode
  }
  return node.name
}

// 511 wz():把一个成员摊平成要测的叶子节点;负载均衡组按成员展开,其余沿 now 走到底
const flattenLatencyTags = (name: string) => {
  const stack = [name]
  const seen = new Set<string>()
  const out: string[] = []
  while (stack.length) {
    const tag = resolveNowNodeName(stack.pop() as string)
    if (!tag || seen.has(tag)) continue
    seen.add(tag)
    const proxy = proxyMap.value[tag]
    if (proxy?.type?.toLowerCase() === PROXY_TYPE.LoadBalance) {
      stack.push(...[...(proxy.all ?? [])].reverse())
    } else {
      out.push(tag)
    }
  }
  return out
}

const outboundLatencyKind = (name: string): 'direct' | 'block' | undefined => {
  const managed = managedOutbounds.value.find((g) => g.name === name && g.kind)
  const type = proxyMap.value[name]?.type?.toLowerCase()
  if (managed?.kind === 'block' || type === 'block' || type === 'reject' || type === 'rejectdrop')
    return 'block'
  if (managed?.kind === 'direct' || type === 'direct') return 'direct'
  return undefined
}

// 511 tL():按 511 的口径给一个成员生成测速任务(解析到叶子、跳过拒绝、直连换直连测速地址、负载均衡用组自己的地址/期望状态)
const buildLatencyJobs = (node: string, url: string): OpenboxLatencyJob[] => {
  const terminal = resolveNowNodeName(node)
  const lbGroup =
    proxyMap.value[terminal]?.type?.toLowerCase() === PROXY_TYPE.LoadBalance
      ? managedTestGroup(terminal)
      : undefined
  return flattenLatencyTags(node).flatMap((tag) => {
    const kind = outboundLatencyKind(tag)
    if (kind === 'block') return []
    if (kind === 'direct') {
      return [{ tag, url: directTestUrl.value || DIRECT_TEST_URL }]
    }
    return [
      {
        tag,
        url: lbGroup ? getTestUrl(lbGroup.name) : url,
        ...(lbGroup ? { expected: getTestExpectedStatus(lbGroup.name) } : {}),
      },
    ]
  })
}

// 单节点测速(对齐 521 wS():同样走服务端批量测速;没显式给地址时用当前有效测速地址)
export const proxyLatencyTest = async (proxyName: string, url?: string, groupName?: string) => {
  await proxyNodesLatencyTest(groupName || proxyName, [proxyName], {
    url: url || getEffectiveTestUrl(proxyName, groupName),
    displayName: proxyName,
    keyName: proxyName,
  })
}

const BATCH_SIZE = 40

const latencyRunSeq = new Map<string, number>()
let latencyRunCounter = 0

// 已保存节点 / 组的批量测速(对齐 511/517):服务端临时内核并发测,最多 40 个一批,带进度、排队提示与 IPv6
// 附加测速;同一提示 key 的旧轮次被新轮次取代后不再改提示;测速期间配置代际变化则丢弃历史/IPv6/结果。
export const proxyNodesLatencyTest = async (
  scopeName: string,
  nodes: string[],
  options?: {
    displayName?: string
    keyName?: string
    url?: string
    timeout?: number
  },
) => {
  const {
    displayName = scopeName,
    keyName = scopeName,
    url = getTestUrl(scopeName),
    timeout = speedtestTimeout.value,
  } = options ?? {}

  const configGen = staleRepairConfigGen
  const scopeExpectedGroup = managedTestGroup(scopeName)
  const seen = new Set<string>()
  const jobs: OpenboxLatencyJob[] = []
  for (const node of nodes) {
    for (const job of buildLatencyJobs(node, url)) {
      const expected =
        job.expected ??
        (scopeExpectedGroup && job.url === url
          ? getTestExpectedStatus(scopeExpectedGroup.name)
          : undefined)
      const finalJob: OpenboxLatencyJob = {
        ...job,
        ...(expected === undefined ? {} : { expected }),
      }
      const dedupeKey = `${finalJob.tag}\0${finalJob.url}\0${finalJob.expected ?? ''}`
      if (seen.has(dedupeKey)) continue
      seen.add(dedupeKey)
      jobs.push(finalJob)
    }
  }
  if (!jobs.length) return true

  const total = jobs.length
  const key = TIP_KEY + keyName
  const name = getNameForNotification(displayName, url)
  const token = ++latencyRunCounter
  latencyRunSeq.set(key, token)
  const isCurrentRun = () => latencyRunSeq.get(key) === token
  const clearRunTip = () => {
    if (!isCurrentRun()) return
    latencyRunSeq.delete(key)
    dismissNotification(key)
  }
  const notify = (content: string, params: Record<string, string>, notifyTimeout = 0) => {
    if (!isCurrentRun()) return
    showNotification({
      content,
      key,
      params: { name, ...params },
      type: 'alert-info',
      timeout: notifyTimeout,
    })
  }
  const cancelled = () => configGen !== staleRepairConfigGen

  let busy = false
  try {
    busy = (await fetchLatencyQueue()).busy
  } catch {
    busy = false
  }
  if (cancelled()) {
    clearRunTip()
    return false
  }

  let done = 0
  const reportProgress = () =>
    notify(done === 0 && busy ? 'latencyQueuedTip' : 'testFinishedTip', {
      total: String(total),
      number: String(done),
    })
  reportProgress()

  type BatchRun = {
    results: { ok: boolean; reason?: string }[]
    batchedHistory: boolean
    usedNoneHistory: boolean
    cancelled: boolean
  }
  const runBatch = async (
    batch: OpenboxLatencyJob[],
    onProgress: () => void,
  ): Promise<BatchRun> => {
    if (cancelled())
      return { results: [], batchedHistory: false, usedNoneHistory: false, cancelled: true }
    const ipv6On = IPv6test.value
    const batchJobs: OpenboxLatencyJob[] = batch.map((job) => ({ ...job }))
    if (ipv6On) {
      for (const job of batch) batchJobs.push({ tag: job.tag, url: IPV6_TEST_URL, record: false })
    }
    const seq = nextLatencyHistorySeq()
    const res = await testStoredLatencyStream(
      batchJobs,
      (indices) => {
        if (cancelled()) return
        for (const index of indices) {
          if (index >= batch.length) continue
          onProgress()
        }
      },
      timeout,
      'batch',
    )
    if (cancelled())
      return { results: [], batchedHistory: false, usedNoneHistory: false, cancelled: true }
    const batchedHistory = res.historyScope === 'batch' || res.historyScope === 'none'
    const usedNoneHistory = res.historyScope === 'none'
    if (!usedNoneHistory) {
      applyServerHistory(
        res.history ?? {},
        res.updatedAt,
        seq,
        res.historyScope === 'batch' ? 'batch' : 'full',
        res.previousUpdatedAt,
      )
    }
    if (ipv6On && IPv6test.value) {
      batch.forEach((job, index) => {
        IPv6Map.value[job.tag] = Boolean(res.results[batch.length + index]?.ok)
      })
    }
    return {
      results: res.results.slice(0, batch.length).map((r) => ({ ok: r.ok, reason: r.reason })),
      batchedHistory,
      usedNoneHistory,
      cancelled: false,
    }
  }

  const all: { ok: boolean; reason?: string }[] = []
  let batches = 0
  let started = false
  let batchedHistory = false
  let usedNoneHistory = false
  let failedBatch = false
  let wasCancelled = false
  try {
    for (let from = 0; from < jobs.length; from += BATCH_SIZE) {
      if (cancelled()) {
        wasCancelled = true
        break
      }
      batches += 1
      started = true
      const batch = jobs.slice(from, from + BATCH_SIZE)
      const res = await runBatch(batch, () => {
        done = Math.min(total, done + 1)
        reportProgress()
      })
      if (res.cancelled || cancelled()) {
        wasCancelled = true
        break
      }
      if (res.batchedHistory) batchedHistory = true
      if (res.usedNoneHistory) usedNoneHistory = true
      all.push(...res.results)
      if (done !== all.length) {
        done = Math.min(total, all.length)
        reportProgress()
      }
    }
  } catch (err) {
    failedBatch = true
    if (cancelled()) {
      clearRunTip()
      return false
    }
    notify(
      'testRequestFailedTip',
      { message: err instanceof Error ? err.message : String(err) },
      6000,
    )
    if (isCurrentRun()) latencyRunSeq.delete(key)
    return false
  } finally {
    if (
      !wasCancelled &&
      !cancelled() &&
      ((batchedHistory && batches > 1) || usedNoneHistory || (started && failedBatch))
    ) {
      void loadLatencyHistory({ force: true })
    }
  }

  if (wasCancelled || cancelled()) {
    clearRunTip()
    return false
  }
  const failed = all.filter((r) => !r.ok).length
  notify(
    failed ? 'testFinishedReasonsTip' : 'testFinishedResultTip',
    {
      total: String(total),
      success: String(total - failed),
      failed: String(failed),
      ...(failed ? { reasons: summarizeLatencyReasons(all) } : {}),
    },
    failed ? 6000 : 3000,
  )
  if (isCurrentRun()) latencyRunSeq.delete(key)
  return true
}

// 511 pz():沿选择器的 now 往下找,遇到自动类组就停(测整个组),遇到叶子就返回叶子
const resolveLatencyTarget = (start: string): { kind: 'group' | 'leaf'; name: string } | null => {
  let current = start
  const seen = new Set<string>()
  while (current) {
    if (seen.has(current)) return null
    seen.add(current)
    const proxy = proxyMap.value[current]
    if (!proxy) return { kind: 'leaf', name: current }
    if (isFailoverGroup(current)) return { kind: 'group', name: current }
    const type = String(proxy.type || '').toLowerCase()
    if (['urltest', 'loadbalance', 'fallback', 'smart'].includes(type)) {
      return { kind: 'group', name: current }
    }
    if (type === 'selector' && proxy.all?.length) {
      const next = proxy.now
      if (!next || next === current) return null
      current = next
      continue
    }
    return { kind: 'leaf', name: current }
  }
  return null
}

// 511 aL():这个选择器组是不是"只测当前选中路径"的策略组(GLOBAL / 路由策略组 / 成员里有组的选择器)
const isAutoLatencyPolicyGroup = (name: string) => {
  const proxy = proxyMap.value[name]
  if (
    !proxy ||
    String(proxy.type || '').toLowerCase() !== PROXY_TYPE.Selector ||
    isFailoverGroup(name)
  )
    return false
  if (name === GLOBAL) return true
  if (siteSetNames.value.size > 0) return siteSetNames.value.has(name)
  if (managedOutbounds.value.some((g) => g.name === name)) return false
  return Boolean(proxy.all?.some((member) => isProxyGroup(member)))
}

// 511 Al():让内核对这个组按 force=false 重新走一遍组测速并择优,再强刷一次代理列表
const recheckUrlTestGroup = (groupName: string, url: string, timeout: number) =>
  fetchProxyGroupLatencyAPI(groupName, url, timeout, { force: false })
    .then(() => fetchProxies())
    .catch(() => {})

// 511 Pl():组的闪电测速
export const proxyGroupLatencyTest = async (
  proxyGroupName: string,
  options?: { displayName?: string; keyName?: string },
) => {
  const proxyGroup = proxyMap.value[proxyGroupName]
  if (!proxyGroup) return
  const all = proxyGroup.all ?? []
  const url = getTestUrl(proxyGroupName)
  const displayName = options?.displayName ?? proxyGroupName
  const keyName = options?.keyName ?? proxyGroupName

  // 511 rL():故障转移组 —— 成员里的 urltest 子组摊平后一起批量测,再对子组发 force=false 的组测速
  if (isFailoverGroup(proxyGroupName)) {
    const tags = new Set<string>()
    const urlTestGroups: string[] = []
    for (const member of failoverMembersOf(proxyGroupName, all)) {
      const node = proxyMap.value[member]
      if (node?.type?.toLowerCase() === PROXY_TYPE.URLTest) {
        for (const child of node.all ?? []) tags.add(child)
        urlTestGroups.push(member)
        continue
      }
      tags.add(member)
    }
    await proxyNodesLatencyTest(proxyGroupName, [...tags], { displayName, keyName, url })
    const timeout = Math.max(1000, speedtestTimeout.value)
    for (const groupName of urlTestGroups) void recheckUrlTestGroup(groupName, url, timeout)
    return
  }

  // 511 aL():策略页签的策略组 / GLOBAL 只测当前选中的路径(选中组则递归测那个组,选中叶子只测这个叶子)
  if (isAutoLatencyPolicyGroup(proxyGroupName)) {
    const target = resolveLatencyTarget(proxyGroupName)
    if (!target) return
    if (target.kind === 'group') {
      await proxyGroupLatencyTest(target.name, { displayName, keyName })
    } else {
      await proxyNodesLatencyTest(proxyGroupName, [target.name], { displayName, keyName, url })
    }
    return
  }

  // 511 Pl():选择器 / 负载均衡 / 智能组测所有成员;其余(自动择优 / 兜底)批量测完成员后再让内核重新择优
  if (
    [PROXY_TYPE.Selector, PROXY_TYPE.LoadBalance, PROXY_TYPE.Smart].includes(
      proxyGroup.type.toLowerCase() as PROXY_TYPE,
    )
  ) {
    if (proxyGroup.fixed) deleteFixedProxyAPI(proxyGroupName)
    return proxyNodesLatencyTest(proxyGroupName, all, { displayName, keyName, url })
  }

  const timeout = Math.max(1000, speedtestTimeout.value)
  await proxyNodesLatencyTest(proxyGroupName, all, { displayName, keyName, url, timeout })
  void recheckUrlTestGroup(proxyGroupName, url, timeout)
}

export const allProxiesLatencyTest = async () => {
  if (independentLatencyTest.value) {
    const limit = pLimit(3)

    return await Promise.all(
      proxyGroupList.value.map((proxyGroupName) =>
        limit(async () => {
          await proxyGroupLatencyTest(proxyGroupName)
        }),
      ),
    )
  }

  const proxyNode = Object.keys(proxyMap.value).filter((proxy) => !isProxyGroup(proxy))

  return proxyNodesLatencyTest('all', proxyNode)
}

const getIPv6FromExtra = (proxy: Proxy) => {
  const ipv6History = proxy.extra?.[IPV6_TEST_URL]?.history

  return (last(ipv6History)?.delay ?? NOT_CONNECTED) > NOT_CONNECTED
}

// ===== 负载均衡组「当前使用节点」(对齐上游 v0.1.388)=====
// 负载均衡组没有固定的 now:哪个成员在跑要看实际连接。先看活跃连接(chains 里同时出现该组和它的成员),
// 同一组可能同时用着好几个成员;没有活跃连接再退回最近关闭的连接(recent);都没有就用内核给的
// loadBalance[].active 计数。
export type LoadBalanceUsage = {
  node: string
  nodes: string[]
  activeNodes: number
  recent: boolean
}

export const buildLoadBalanceUsage = (
  proxies: Record<string, Proxy>,
  active: { chains: string[]; start: string }[],
  closed: { chains: string[]; start: string }[] = [],
) => {
  const members = new Map<string, Set<string>>()
  Object.entries(proxies).forEach(([name, proxy]) => {
    if (proxy?.type?.toLowerCase() === 'loadbalance') members.set(name, new Set(proxy.all ?? []))
  })
  const result = new Map<string, LoadBalanceUsage>()
  const startedAt = new Map<string, number>()
  const used = new Map<string, Set<string>>()

  const scan = (list: { chains: string[]; start: string }[], recent: boolean) => {
    for (const conn of list) {
      const start = Date.parse(conn.start) || 0
      for (const group of conn.chains) {
        const set = members.get(group)
        if (!set || (recent && used.has(group))) continue
        const node = conn.chains.find((c) => set.has(c) && proxies[c])
        if (!node) continue
        if (!recent) {
          const nodes = used.get(group) ?? new Set<string>()
          nodes.add(node)
          used.set(group, nodes)
        }
        if (!result.has(group) || start >= (startedAt.get(group) ?? 0)) {
          result.set(group, { node, nodes: [node], activeNodes: 0, recent })
          startedAt.set(group, start)
        }
      }
    }
  }
  scan(active, false)
  scan(closed, true)

  for (const [group, nodes] of used) {
    const entry = result.get(group)!
    entry.nodes = [...nodes]
    entry.activeNodes = nodes.size
  }
  for (const [group, set] of members) {
    if (result.get(group)?.recent === false) continue
    const live = (proxies[group]?.loadBalance ?? [])
      .filter((m) => m.active > 0 && set.has(m.name) && proxies[m.name])
      .sort((a, b) => b.active - a.active)
    if (live.length) {
      result.set(group, {
        node: live[0].name,
        nodes: live.map((m) => m.name),
        activeNodes: live.length,
        recent: false,
      })
    }
  }
  return result
}

export const loadBalanceUsage = computed(() =>
  buildLoadBalanceUsage(proxyMap.value, activeConnections.value, closedConnections.value),
)

// 组当前走的下一跳:负载均衡组取正在用的成员,其余组就是内核的 now
export const getProxyCurrentNode = (name: string) => {
  const proxy = proxyMap.value[name]
  const lb =
    proxy?.type?.toLowerCase() === PROXY_TYPE.LoadBalance
      ? loadBalanceUsage.value.get(name)?.node
      : undefined
  return lb || proxy?.now || ''
}

export const getLoadBalanceUsage = (name: string) =>
  proxyMap.value[name]?.type?.toLowerCase() === PROXY_TYPE.LoadBalance
    ? loadBalanceUsage.value.get(name)
    : undefined

// 节点是不是负载均衡组正在用的成员;不是负载均衡组返回 undefined,调用方退回自己的选中判断
export const isLoadBalanceNodeInUse = (groupName: string | undefined, node: string) => {
  if (!groupName || proxyMap.value[groupName]?.type?.toLowerCase() !== PROXY_TYPE.LoadBalance) {
    return undefined
  }
  return loadBalanceUsage.value.get(groupName)?.nodes.includes(node) ?? false
}

// 内置的直连 / 拒绝出站:内核里叫 DIRECT / REJECT(或 __openbox_builtin_ 前缀的名字)。
// 与上游一致:名字和类型对得上才认;同名的节点组 / 订阅节点 / 策略不算
const builtinOutboundKind = (name: string): 'direct' | 'block' | undefined => {
  if (/^(?:DIRECT|__openbox_builtin_DIRECT_*)$/.test(name)) return 'direct'
  if (/^(?:REJECT|__openbox_builtin_REJECT_*)$/.test(name)) return 'block'
  return undefined
}

// 出站名在界面里怎么显示:内置直连 / 拒绝换成当前语言的「直连」「拒绝」(用户在节点管理里改过名就用改后的),
// 故障转移页签的内部 tag 走 failoverDisplayName,其余原样返回
export const outboundDisplayName = (name: string): string => {
  if (name.startsWith('__uf:')) {
    return unlockPolicyDisplayName(name, (key) => i18n.global.t(key as never))
  }
  const entry = proxyMap.value[name]
  let kind = builtinOutboundKind(name)
  if (entry && kind && entry.type?.toLowerCase() !== (kind === 'direct' ? 'direct' : 'reject'))
    kind = undefined
  if (
    !entry &&
    kind &&
    (managedOutbounds.value.some((g) => g.name === name) ||
      nodeProviders.value.has(name) ||
      nodeUpstreams.value.has(name) ||
      siteSetNames.value.has(name))
  ) {
    kind = undefined
  }
  if (!kind) return failoverDisplayName(name)
  return (
    managedOutbounds.value.find((g) => g.kind === kind)?.name ??
    i18n.global.t(kind === 'direct' ? 'direct' : 'failoverReject')
  )
}

// 511 Ne():沿着 now 往下走到真实节点;循环成环返回空串;有负载均衡映射时用映射里的当前成员
const resolveProxyName = (name: string, loadBalanceNodes?: Map<string, string>) => {
  const first = proxyMap.value[name]
  if (!name || !first) return name
  let node = first
  const seen = new Set<string>([name])
  for (;;) {
    const nextName = loadBalanceNodes?.get(node.name) ?? node.now
    if (!nextName || nextName === node.name) break
    if (seen.has(nextName)) return ''
    seen.add(nextName)
    const nextNode = proxyMap.value[nextName]
    if (!nextNode) return node.name
    node = nextNode
  }
  return node.name
}

// 511 an():先按内核 now 走;停在负载均衡组时再用当前活跃成员走一遍
export const getNowProxyNodeName = (name: string) => {
  const resolved = resolveProxyName(name)
  if (proxyMap.value[resolved]?.type?.toLowerCase() === PROXY_TYPE.LoadBalance) {
    return resolveProxyName(
      name,
      new Map([...loadBalanceUsage.value].map(([group, usage]) => [group, usage.node])),
    )
  }
  return resolved
}

export const getProxyRouteChain = (name: string) => {
  const routeChain: string[] = []
  let node = proxyMap.value[name]

  if (!name || !node) {
    return routeChain
  }

  const visited = new Set<string>([name])

  for (;;) {
    const nextName = getProxyCurrentNode(node.name)

    if (!nextName || nextName === node.name || visited.has(nextName)) {
      break
    }

    routeChain.push(nextName)
    visited.add(nextName)

    const nextNode = proxyMap.value[nextName]

    if (!nextNode) {
      break
    }

    node = nextNode
  }

  return routeChain
}

// 把一条路由链拆成「链上的跳 / 前置上游 / 目标」:最后一个节点如果挂了前置上游,
// 链就是 hops → [前置] 上游 → 目标;没挂前置就原样返回,target 为空
export const splitChainHops = (chain: string[]) => {
  const target = chain[chain.length - 1]
  const upstream = target ? nodeUpstreams.value.get(target) : undefined
  if (!upstream) return { hops: chain, upstream: [] as string[], target: '' }
  const seen = new Set(chain)
  const layers = [upstream, ...getProxyRouteChain(upstream)].filter((n) => !seen.has(n))
  return { hops: chain.slice(0, -1), upstream: layers, target }
}

export const getProxyGroupChains = (name: string) => {
  return [
    name,
    ...getProxyRouteChain(name).filter((routeName) => proxyGroupList.value.includes(routeName)),
  ]
}

export const getProxyFullChains = (name: string) => {
  if (!name) {
    return []
  }

  return [name, ...getProxyRouteChain(name)]
}

export const getDirectChildProxyGroups = (groupName: string) => {
  return (proxyMap.value[groupName]?.all ?? []).filter((name) => {
    return Boolean(proxyMap.value[name]?.all?.length)
  })
}

export const getDescendantProxyGroups = (groupName: string) => {
  const descendants: string[] = []
  const visited = new Set<string>([groupName])

  const walk = (name: string) => {
    getDirectChildProxyGroups(name).forEach((childGroupName) => {
      if (visited.has(childGroupName)) {
        return
      }

      visited.add(childGroupName)
      descendants.push(childGroupName)
      walk(childGroupName)
    })
  }

  walk(groupName)

  return descendants
}

export const getDescendantProxyNames = (groupName: string) => {
  const descendants: string[] = []
  const visited = new Set<string>([groupName])

  const walk = (name: string) => {
    ;(proxyMap.value[name]?.all ?? []).forEach((memberName) => {
      if (visited.has(memberName)) {
        return
      }

      visited.add(memberName)
      descendants.push(memberName)

      if (proxyMap.value[memberName]?.all?.length) {
        walk(memberName)
      }
    })
  }

  walk(groupName)

  return descendants
}

export const hasSmartGroup = computed(() => {
  return Object.values(proxyMap.value).some(
    (proxy) => proxy.type.toLowerCase() === PROXY_TYPE.Smart,
  )
})
