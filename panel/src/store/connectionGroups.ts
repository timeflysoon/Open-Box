// 连接页的分组:按终端或按目标把筛选、排序后的连接分成组,同一时刻只展开一个组,
// 展开的组里还能再分子组(不分 / 按分流 / 按另一个维度)。结构对齐上游 v0.1.423,自己重写。
import {
  CONNECTION_GROUP_MODE,
  SORT_TYPE,
  type CONNECTION_SUBGROUP_MODE,
} from '@/constant'
import { connectionDetailModalShow } from '@/composables/connections'
import { getDeviceLabel } from '@/helper/sourceip'
import { fetchTargetRoutingFirst } from '@/api/openbox'
import type { Connection } from '@/types'
import pLimit from 'p-limit'
import { computed, reactive, ref, shallowRef, watch } from 'vue'
import { siteSetNames } from './openboxSiteSets'
import {
  activeSortDesc,
  activeSortType,
  compareSortValues,
  connectionFilter,
  connectionGroupMode,
  hideDnsConnections,
  quickFilterEnabled,
  quickFilterRegex,
  renderConnections,
  sortValueMap,
  sourceIPFilter,
} from './connections'

export interface ConnectionGroup {
  key: string
  label: string
  // 终端分组:组名被改成了名字时,这里留着原始 IP(显示在名字下面)
  sourceIP?: string
  // 终端分组:这个组的 IP(有它才能重命名)
  deviceIP?: string
  // 目标分组:这个组的目标(域名或 IP)
  target?: string
  // 目标分组:组里连接的目的端口(一致时才有;不一致或没有为 null/undefined;526 连通性测试用)
  targetPort?: number | string | null
  // 目标分组:组里连接对应的 FakeIP(组内一致时才有;不一致或没有为 undefined/null)
  fakeIP?: string | null
  connections: Connection[]
  downloadSpeed: number
  uploadSpeed: number
  download: number
  upload: number
}

export type ConnectionGroupItem =
  | {
      kind: 'group'
      key: string
      sectionKey: string
      group: ConnectionGroup
      expanded: boolean
      subgroupMode: CONNECTION_SUBGROUP_MODE
    }
  | {
      kind: 'subgroup'
      mode: CONNECTION_SUBGROUP_MODE
      key: string
      sectionKey: string
      group: ConnectionGroup
      expanded: boolean
    }
  | { kind: 'connection'; key: string; sectionKey: string; connection: Connection }

// 目标分组按域名(没有域名用嗅探到的域名,再没有用目的 IP)分,不带端口
const normalizeTarget = ({ metadata }: Connection) =>
  (metadata.host || metadata.sniffHost || metadata.destinationIP || '')
    .trim()
    .toLowerCase()
    .replace(/\.+$/, '')

// 511 的目标分流查询结果:host → 命中的目标分流策略名。按分流子组展开时异步补全
const routingNames = ref(new Map<string, string>())
const routingLookupTick = ref(0)
if (typeof window !== 'undefined') {
  window.addEventListener('openbox:settings-saved', () => {
    routingLookupTick.value += 1
  })
}

// 511 ln():链尾是站点集(路由策略)时才算命中的分流策略
const getRoutingPolicy = (conn: Connection) => {
  const lastChain = conn.chains[conn.chains.length - 1]
  return lastChain && siteSetNames.value.has(lastChain) ? lastChain : ''
}

// 511 lc():按分流时优先用目标分流查询结果,查不到退回链尾策略
const getRoutingGroupKey = (conn: Connection) =>
  routingNames.value.get(normalizeTarget(conn)) ?? getRoutingPolicy(conn)

const getGroupKey = (conn: Connection, mode: CONNECTION_SUBGROUP_MODE) => {
  if (mode === 'routing') return getRoutingGroupKey(conn)
  if (mode === CONNECTION_GROUP_MODE.DEVICE) return conn.metadata.sourceIP || ''

  return normalizeTarget(conn)
}

const metricKeys: Partial<
  Record<SORT_TYPE, 'download' | 'downloadSpeed' | 'upload' | 'uploadSpeed'>
> = {
  [SORT_TYPE.DOWNLOAD]: 'download',
  [SORT_TYPE.DOWNLOAD_SPEED]: 'downloadSpeed',
  [SORT_TYPE.UPLOAD]: 'upload',
  [SORT_TYPE.UPLOAD_SPEED]: 'uploadSpeed',
}

const buildGroups = (conns: Connection[], mode: CONNECTION_SUBGROUP_MODE): ConnectionGroup[] => {
  const groups = new Map<string, ConnectionGroup>()
  const isDevice = mode === CONNECTION_GROUP_MODE.DEVICE

  for (const conn of conns) {
    const key = getGroupKey(conn, mode)
    let group = groups.get(key)

    if (!group) {
      const label = mode === 'routing' ? key : isDevice ? getDeviceLabel(key) : key || '—'

      group = {
        key,
        label,
        sourceIP: isDevice && label !== key ? key : undefined,
        deviceIP: isDevice && key ? key : undefined,
        target: mode === CONNECTION_GROUP_MODE.TARGET ? key : undefined,
        connections: [],
        downloadSpeed: 0,
        uploadSpeed: 0,
        download: 0,
        upload: 0,
      }
      groups.set(key, group)
    }
    if (group.target && conn.metadata.destinationPort) {
      const port = conn.metadata.destinationPort
      if (group.targetPort === undefined) group.targetPort = port
      else if (group.targetPort !== port) group.targetPort = null
    }
    if (mode === CONNECTION_GROUP_MODE.TARGET && conn.metadata.fakeIP) {
      if (group.fakeIP === undefined) group.fakeIP = conn.metadata.fakeIP
      else if (group.fakeIP !== conn.metadata.fakeIP) group.fakeIP = null
    }
    group.connections.push(conn)
    group.downloadSpeed += conn.downloadSpeed
    group.uploadSpeed += conn.uploadSpeed
    group.download += conn.download
    group.upload += conn.upload
  }

  // 排序沿用连接页当前的排序项:流量 / 速度按组内合计,按目标 / 按来源 IP 排时按组名,其它按组里第一条连接
  const sortType = activeSortType.value
  const metric = metricKeys[sortType]
  const direction = activeSortDesc.value ? -1 : 1
  const byLabel =
    (sortType === SORT_TYPE.HOST && mode === CONNECTION_GROUP_MODE.TARGET) ||
    (sortType === SORT_TYPE.SOURCE_IP && isDevice)

  const getValue = (group: ConnectionGroup) => {
    if (metric) return group[metric]

    return byLabel ? group.label : sortValueMap[sortType](group.connections[0])
  }

  return [...groups.values()].sort(
    (a, b) => compareSortValues(getValue(a), getValue(b)) * direction || a.key.localeCompare(b.key),
  )
}

const groupId = (group: ConnectionGroup) => JSON.stringify([connectionGroupMode.value, group.key])
const subgroupId = (parentId: string, mode: CONNECTION_SUBGROUP_MODE, group: ConnectionGroup) =>
  JSON.stringify([parentId, mode, group.key])

// 当前展开的组(只记它的键和名字,数据每次从最新的分组里取;组消失了也留着,让展开的内容不会一下子没掉)
const expandedGroup = shallowRef<ConnectionGroup | null>(null)
const expandedSubgroupId = shallowRef<string | null>(null)
const subgroupModes = reactive(new Map<string, CONNECTION_SUBGROUP_MODE>())

export const collapseConnectionGroup = () => {
  expandedSubgroupId.value = null
  expandedGroup.value = null
}

export const setConnectionSubgroupMode = (id: string, mode: CONNECTION_SUBGROUP_MODE) => {
  if ((subgroupModes.get(id) ?? 'none') === mode) return

  expandedSubgroupId.value = null
  subgroupModes.set(id, mode)
}

watch(
  connectionGroupMode,
  () => {
    collapseConnectionGroup()
    subgroupModes.clear()
  },
  { flush: 'sync' },
)

// 不分组时没有组:连接按当前排序项平铺(renderConnections 已经排好序)
const allGroups = computed(() =>
  connectionGroupMode.value === 'none'
    ? []
    : buildGroups(renderConnections.value, connectionGroupMode.value),
)

// 筛选条件变了之后,展开的组如果已经没有连接了就收起来
watch(
  [connectionFilter, sourceIPFilter, quickFilterEnabled, quickFilterRegex, hideDnsConnections],
  () => {
    const expanded = expandedGroup.value

    if (expanded && !allGroups.value.some((g) => g.key === expanded.key)) {
      collapseConnectionGroup()
    }
  },
)

const liveExpanded = computed(() => {
  const expanded = expandedGroup.value

  return expanded ? (allGroups.value.find((g) => g.key === expanded.key) ?? expanded) : null
})

// 展开的组分流子组:对组里每个目标 host 查 /api/openbox/profile/target-routing?target=&first=1
// (511 的 B0;515 起:成功结果缓存 5 分钟(最多 500 条)、单次 15 秒超时、失败 15 秒后再试、
// 每个 host 单独可取消、并发仍是 2,少发无效请求)
const ROUTING_LOOKUP_CONCURRENCY = 2
const ROUTING_LOOKUP_CACHE_MAX = 500
const ROUTING_LOOKUP_CACHE_TTL = 5 * 60_000
const ROUTING_LOOKUP_RETRY_MS = 15_000
const ROUTING_LOOKUP_TIMEOUT_MS = 15_000
const ROUTING_LOOKUP_PENDING_SLACK = 64
const routingLookupLimit = pLimit(ROUTING_LOOKUP_CONCURRENCY)
type RoutingLookupJob = {
  controller: AbortController
  scope: string
  revision: number
  timer: ReturnType<typeof setTimeout> | null
  timedOut: boolean
}
// host → 查到的分流名(null=查过但没命中);按最近使用排序,超出上限丢最旧的
const routingLookupCache = new Map<string, { name: string | null; at: number }>()
// host → 失败时间;失败后 15 秒内不重发
const routingLookupFailedAt = new Map<string, number>()
// 本次展开里已处理过(查完 / 排队中 / 在途)的 host
const routingLookupSettled = new Set<string>()
// host → 排队令牌;同一 host 重新排队时旧令牌作废
const routingLookupPending = new Map<string, symbol>()
// host → 在途请求
const routingLookupInFlight = new Map<string, RoutingLookupJob>()
const routingLookupRetryTick = ref(0)
let routingLookupRetryTimer: ReturnType<typeof setTimeout> | null = null
let routingLookupHosts = new Set<string>()
const cancelRoutingLookup = (host: string, job?: RoutingLookupJob) => {
  const current = job ?? routingLookupInFlight.get(host)
  if (!current) return
  if (current.timer !== null) {
    clearTimeout(current.timer)
    current.timer = null
  }
  if (routingLookupInFlight.get(host) === current) routingLookupInFlight.delete(host)
  if (!current.controller.signal.aborted) current.controller.abort()
}

const cancelAllRoutingLookups = () => {
  for (const [host, job] of [...routingLookupInFlight.entries()]) cancelRoutingLookup(host, job)
}

const clearRoutingLookupRetryTimer = () => {
  if (routingLookupRetryTimer === null) return
  clearTimeout(routingLookupRetryTimer)
  routingLookupRetryTimer = null
}

const scheduleRoutingLookupRetry = () => {
  if (routingLookupRetryTimer !== null || expandedRoutingKey.value === null || routingLookupFailedAt.size === 0) return
  routingLookupRetryTimer = setTimeout(() => {
    routingLookupRetryTimer = null
    if (expandedRoutingKey.value !== null && routingLookupFailedAt.size > 0) routingLookupRetryTick.value += 1
  }, ROUTING_LOOKUP_RETRY_MS + 50)
}

const readRoutingLookupCache = (host: string, now: number) => {
  const hit = routingLookupCache.get(host)
  if (!hit) return undefined
  if (now - hit.at > ROUTING_LOOKUP_CACHE_TTL) {
    routingLookupCache.delete(host)
    return undefined
  }
  routingLookupCache.delete(host)
  routingLookupCache.set(host, hit)
  return hit
}

const writeRoutingLookupCache = (host: string, name: string | null, at: number) => {
  if (routingLookupCache.has(host)) routingLookupCache.delete(host)
  routingLookupCache.set(host, { name, at })
  while (routingLookupCache.size > ROUTING_LOOKUP_CACHE_MAX) {
    const oldest = routingLookupCache.keys().next().value
    if (oldest === undefined) break
    routingLookupCache.delete(oldest)
  }
}

const markRoutingLookupFailed = (host: string, at: number) => {
  if (routingLookupFailedAt.has(host)) routingLookupFailedAt.delete(host)
  routingLookupFailedAt.set(host, at)
  while (routingLookupFailedAt.size > ROUTING_LOOKUP_CACHE_MAX) {
    const oldest = routingLookupFailedAt.keys().next().value
    if (oldest === undefined) break
    routingLookupFailedAt.delete(oldest)
  }
}

const setRoutingName = (host: string, name: string) => {
  const next = new Map(routingNames.value)
  next.set(host, name)
  routingNames.value = next
}

const dropRoutingName = (host: string) => {
  if (!routingNames.value.has(host)) return
  const next = new Map(routingNames.value)
  next.delete(host)
  routingNames.value = next
}

const expandedRoutingKey = computed(() => {
  const expanded = liveExpanded.value
  if (!expanded) return null
  const id = groupId(expanded)
  return subgroupModes.get(id) === 'routing' ? id : null
})
const routingHosts = computed(() => {
  if (expandedRoutingKey.value === null || !liveExpanded.value) return []
  return [...new Set(liveExpanded.value.connections.map(normalizeTarget).filter(Boolean))].sort()
})
const routingHostsKey = computed(() => routingHosts.value.join('\n'))

const runRoutingLookup = (host: string, scope: string, revision: number) => {
  const token = Symbol(host)
  routingLookupSettled.add(host)
  routingLookupPending.set(host, token)
  void routingLookupLimit(async () => {
    if (routingLookupPending.get(host) !== token) return
    routingLookupPending.delete(host)
    if (
      scope !== expandedRoutingKey.value ||
      revision !== routingLookupTick.value ||
      !routingLookupHosts.has(host) ||
      routingLookupInFlight.has(host)
    ) {
      return
    }
    const controller = new AbortController()
    const job: RoutingLookupJob = { controller, scope, revision, timer: null, timedOut: false }
    job.timer = setTimeout(() => {
      if (routingLookupInFlight.get(host) === job) {
        job.timedOut = true
        controller.abort(new DOMException('Routing lookup timed out', 'TimeoutError'))
      }
    }, ROUTING_LOOKUP_TIMEOUT_MS)
    routingLookupInFlight.set(host, job)
    try {
      const result = await fetchTargetRoutingFirst(host, controller.signal)
      if (job.timedOut) throw new DOMException('Routing lookup timed out', 'TimeoutError')
      const at = Date.now()
      const name = result?.name ?? null
      if (
        !controller.signal.aborted &&
        routingLookupInFlight.get(host) === job &&
        scope === expandedRoutingKey.value &&
        revision === routingLookupTick.value
      ) {
        routingLookupFailedAt.delete(host)
        writeRoutingLookupCache(host, name, at)
        if (routingLookupHosts.has(host)) {
          if (name) setRoutingName(host, name)
          else dropRoutingName(host)
        }
      }
    } catch {
      if (
        routingLookupInFlight.get(host) === job &&
        scope === expandedRoutingKey.value &&
        revision === routingLookupTick.value &&
        (!controller.signal.aborted || job.timedOut)
      ) {
        routingLookupSettled.delete(host)
        markRoutingLookupFailed(host, Date.now())
        if (routingLookupHosts.has(host)) scheduleRoutingLookupRetry()
      }
    } finally {
      if (job.timer !== null) {
        clearTimeout(job.timer)
        job.timer = null
      }
      if (routingLookupInFlight.get(host) === job) routingLookupInFlight.delete(host)
    }
  })
}

watch(
  [expandedRoutingKey, routingLookupTick, routingHostsKey, routingLookupRetryTick],
  ([nextKey, nextRevision], [prevKey, prevRevision]) => {
    if (nextRevision !== prevRevision) {
      routingLookupCache.clear()
      routingLookupFailedAt.clear()
      clearRoutingLookupRetryTimer()
    }
    if (nextKey !== prevKey || nextRevision !== prevRevision) {
      cancelAllRoutingLookups()
      routingLookupLimit.clearQueue()
      clearRoutingLookupRetryTimer()
      routingLookupSettled.clear()
      routingLookupPending.clear()
      routingLookupHosts = new Set()
      if (routingNames.value.size) routingNames.value = new Map()
    }
    if (nextKey === null) {
      cancelAllRoutingLookups()
      routingLookupHosts = new Set()
      clearRoutingLookupRetryTimer()
      return
    }
    const hosts = new Set(routingHosts.value)
    routingLookupHosts = hosts
    for (const [host, job] of [...routingLookupInFlight.entries()]) {
      if (!hosts.has(host)) cancelRoutingLookup(host, job)
    }
    for (const host of [...routingLookupPending.keys()]) {
      if (!hosts.has(host)) routingLookupPending.delete(host)
    }
    for (const host of [...routingLookupSettled]) {
      if (!hosts.has(host)) routingLookupSettled.delete(host)
    }
    for (const host of [...routingNames.value.keys()]) {
      if (!hosts.has(host)) dropRoutingName(host)
    }
    if (routingLookupLimit.pendingCount > hosts.size + ROUTING_LOOKUP_PENDING_SLACK) {
      routingLookupLimit.clearQueue()
      for (const host of routingLookupPending.keys()) {
        if (!routingLookupInFlight.has(host)) routingLookupSettled.delete(host)
      }
      routingLookupPending.clear()
    }
    const now = Date.now()
    let waitingRetry = false
    for (const host of hosts) {
      if (routingLookupSettled.has(host)) continue
      const cached = readRoutingLookupCache(host, now)
      if (cached !== undefined) {
        routingLookupSettled.add(host)
        if (cached.name) setRoutingName(host, cached.name)
        else dropRoutingName(host)
        continue
      }
      const failedAt = routingLookupFailedAt.get(host)
      if (failedAt !== undefined && now - failedAt < ROUTING_LOOKUP_RETRY_MS) {
        waitingRetry = true
        continue
      }
      if (routingLookupInFlight.has(host) || routingLookupPending.has(host)) {
        routingLookupSettled.add(host)
        continue
      }
      runRoutingLookup(host, nextKey, nextRevision)
    }
    if (waitingRetry) scheduleRoutingLookupRetry()
  },
  { flush: 'sync' },
)

// 展开着的时候组/子组的顺序固定成「看到它们的先后」:速度在变,按速度排的列表会一直跳,点开的组就跟着跑了。
// 515:消失的项按原位置保留 60 秒(最多记 128 个),这期间回来还在原位;过期/超出才移除。
const STABLE_MISSING_TTL_MS: number = 60_000
const STABLE_MISSING_MAX: number = 128

const createStableSeen = <T>(source: () => T[], getKey: (item: T) => string, active: () => string | null) => {
  const seen = new Set<string>()
  const missingAt = new Map<string, number>()
  const ordered = shallowRef<T[]>([])
  watch(
    [active, () => (active() === null ? undefined : source())],
    ([key, list], [prevKey]) => {
      if (key !== prevKey) {
        seen.clear()
        missingAt.clear()
      }
      if (!list) {
        seen.clear()
        missingAt.clear()
        ordered.value = []
        return
      }
      const now = Date.now()
      const byKey = new Map<string, T>()
      for (const item of list) {
        const itemKey = getKey(item)
        byKey.set(itemKey, item)
        const missingSince = missingAt.get(itemKey)
        if (missingSince !== undefined) {
          missingAt.delete(itemKey)
          if (now - missingSince >= STABLE_MISSING_TTL_MS) seen.delete(itemKey)
        }
        seen.add(itemKey)
      }
      const result: T[] = []
      for (const itemKey of seen) {
        const item = byKey.get(itemKey)
        if (item !== undefined) {
          result.push(item)
          continue
        }
        const missingSince = missingAt.get(itemKey)
        if (missingSince === undefined) {
          if (STABLE_MISSING_TTL_MS === 0 || STABLE_MISSING_MAX === 0) seen.delete(itemKey)
          else missingAt.set(itemKey, now)
        } else if (now - missingSince >= STABLE_MISSING_TTL_MS) {
          missingAt.delete(itemKey)
          seen.delete(itemKey)
        }
      }
      while (missingAt.size > STABLE_MISSING_MAX) {
        const oldest = missingAt.keys().next().value
        if (oldest === undefined) break
        missingAt.delete(oldest)
        seen.delete(oldest)
      }
      ordered.value = result
    },
    { flush: 'sync', immediate: true },
  )
  return computed(() => (active() === null ? source() : ordered.value))
}

const groupSource = computed(() => {
  const list = allGroups.value
  return liveExpanded.value && liveExpanded.value === expandedGroup.value ? [...list, liveExpanded.value] : list
})
// 515:组在展开组或连接详情弹窗打开时冻结;子组在展开子组时冻结
const stableGroupKey = computed(() =>
  expandedGroup.value || connectionDetailModalShow.value ? connectionGroupMode.value : null,
)
const stableGroups = createStableSeen(() => groupSource.value, (group) => group.key, () => stableGroupKey.value)

export const connectionGroups = computed(() =>
  stableGroupKey.value === null ? allGroups.value : stableGroups.value,
)

const expandedId = computed(() => (liveExpanded.value ? groupId(liveExpanded.value) : null))
const expandedSubgroupMode = computed<CONNECTION_SUBGROUP_MODE>(
  () => (expandedId.value && subgroupModes.get(expandedId.value)) || 'none',
)
const subgroups = computed(() =>
  liveExpanded.value && expandedSubgroupMode.value !== 'none'
    ? buildGroups(liveExpanded.value.connections, expandedSubgroupMode.value)
    : [],
)
const stableSubgroups = createStableSeen(() => subgroups.value, (group) => group.key, () =>
  expandedSubgroupId.value ? expandedId.value : null,
)

export const connectionGroupItems = computed<ConnectionGroupItem[]>(() => {
  const items: ConnectionGroupItem[] = []
  const pushConnections = (conns: Connection[], sectionKey?: string) => {
    for (const connection of conns) {
      const key = `connection:${connection.id}`
      // 511:不分组时 sectionKey 就是连接自己的 key;展开的组里才是组 id(决定表格 framed 边框)
      items.push({ kind: 'connection', key, sectionKey: sectionKey ?? key, connection })
    }
  }

  if (connectionGroupMode.value === 'none') {
    pushConnections(renderConnections.value)

    return items
  }

  for (const group of connectionGroups.value) {
    const id = groupId(group)
    const expanded = expandedId.value === id
    const mode = subgroupModes.get(id) ?? 'none'

    items.push({ kind: 'group', key: id, sectionKey: id, group, expanded, subgroupMode: mode })
    if (!expanded) continue
    if (mode === 'none') {
      pushConnections(group.connections, id)
      continue
    }
    for (const sub of stableSubgroups.value) {
      const subId = subgroupId(id, mode, sub)
      const subExpanded = expandedSubgroupId.value === subId

      items.push({
        kind: 'subgroup',
        mode,
        key: subId,
        sectionKey: id,
        group: sub,
        expanded: subExpanded,
      })
      if (subExpanded) pushConnections(sub.connections, id)
    }
  }

  return items
})

// 点组头 / 子组头:组同一时刻只展开一个,子组同一时刻也只展开一个
export const toggleConnectionGroupItem = (item: ConnectionGroupItem) => {
  if (item.kind === 'connection') return
  if (item.kind === 'subgroup') {
    expandedSubgroupId.value = expandedSubgroupId.value === item.key ? null : item.key

    return
  }
  if (expandedGroup.value?.key === item.group.key) {
    collapseConnectionGroup()

    return
  }
  expandedSubgroupId.value = null
  expandedGroup.value = {
    ...item.group,
    connections: [],
    downloadSpeed: 0,
    uploadSpeed: 0,
    download: 0,
    upload: 0,
  }
}

export const connectionGroupCount = computed(() => connectionGroups.value.length)
