import { fetchLatencyHistory, fetchLatencyHistoryVersion, postLatencySamples, syncLatencyHistory as syncLatencyHistoryAPI } from '@/api/openbox'
import { NOT_CONNECTED } from '@/constant'
import { last } from 'lodash'
import { ref } from 'vue'

// 延迟标签悬停要看最近 10 次结果。sing-box 每个节点只保留最新一次,所以由面板服务端攒
// (server/system/latency-history.mjs):自动组按 interval 硬性定时测、结果记进服务端,所有浏览器
// 共享。这里只是服务端那份的镜像:拉节点数据时顺带拉一次;面板自己手动测完,把超时报上去
// (内核那边超时只是删记录,面板自己知道是超时),再让服务端立刻读一次内核把成功的记下来。
export type LatencySample = { time: string; delay: number; node?: string; reason?: string; url?: string; expected?: string; src?: string }
export const MAX_LATENCY_HISTORY = 10
export const latencyHistory = ref<Record<string, LatencySample[]>>({})

// 516:本地镜像用「请求序号」和「服务端版本水位(updatedAt)」判断谁新谁旧,避免并发的加载 / 同步 /
// 批量测速的响应互相覆盖:
// - seq 每发起一次读写 +1,只有序号不小于已应用序号的响应才允许落地,迟到的旧响应直接丢弃;
// - updatedAt 是服务端那份历史的版本水位:轮询只比较、不提前写;发现比本地旧(回退)就强制重拉整份;
// - 批量测速的增量历史(scope=batch)按 name 各自记水位,只合入本批真正变了的名字。
let loadSeq = 0
let appliedSeq = 0
let loadPromise: Promise<void> | undefined
let versionPromise: Promise<boolean> | undefined
// 本地认可的服务端版本水位
let lastUpdatedAt = 0
// 是否已经拿到过一份整份历史
let hasLoaded = false
// 见过的最大 updatedAt(批量响应的 updatedAt 不一定推本地水位,但要参与防回退比较)
let maxUpdatedAt = 0
// 批量合并时每个名字上次合入的 updatedAt
const nameUpdatedAt = new Map<string, number>()

export const nextLatencyHistorySeq = () => ++loadSeq

const setLastUpdatedAt = (value: unknown) => {
  if (typeof value === 'number' && Number.isFinite(value)) lastUpdatedAt = value
}

const applySnapshot = (seq: number, history: Record<string, LatencySample[]>, updatedAt?: unknown) => {
  appliedSeq = seq
  latencyHistory.value = history
  hasLoaded = true
  setLastUpdatedAt(updatedAt)
  maxUpdatedAt = typeof updatedAt === 'number' && Number.isFinite(updatedAt) ? updatedAt : 0
  nameUpdatedAt.clear()
}

export const loadLatencyHistory = async (options?: { force?: boolean }): Promise<void> => {
  if (!options?.force && loadPromise) return loadPromise
  const mine = ++loadSeq
  const promise = (async () => {
    try {
      const { history, updatedAt } = await fetchLatencyHistory()
      if (mine >= appliedSeq && history && typeof history === 'object') applySnapshot(mine, history, updatedAt)
    } catch {
      // 服务端拿不到就先用手头这份
    }
  })()
  loadPromise = promise
  promise.finally(() => {
    if (loadPromise === promise) loadPromise = undefined
  })
  return promise
}

// 代理页可见时每 15 秒调一次:服务端定时测速有了新结果就返回 true,调用方再去刷新节点数据和整份历史。
// 516:这里只比较、不推进本地水位——调用方拿回 true 后如果因为隐藏/卸载没去拉,下一次轮询还要再报 true。
export const pollLatencyHistoryVersion = async (): Promise<boolean> => {
  if (versionPromise) return versionPromise
  const promise = (async () => {
    try {
      const { updatedAt } = await fetchLatencyHistoryVersion()
      if (typeof updatedAt !== 'number') return false
      return hasLoaded ? updatedAt !== lastUpdatedAt : true
    } catch {
      return false
    }
  })()
  versionPromise = promise
  promise.finally(() => {
    if (versionPromise === promise) versionPromise = undefined
  })
  return promise
}

// 手动测完:让服务端立刻读一次内核,把新结果记下来并返回整份
export const syncLatencyHistory = async () => {
  const mine = ++loadSeq
  try {
    const { history, updatedAt } = await syncLatencyHistoryAPI()
    if (mine >= appliedSeq && history && typeof history === 'object') applySnapshot(mine, history, updatedAt)
    return history
  } catch {
    // 同步失败下次拉节点数据时也会补上
    return undefined
  }
}

// 测速接口顺带把历史交回来(服务端刚记完这一批),直接合入本地镜像,不用再单独拉一次。
// 516:区分整份(scope=full)与增量(scope=batch):
// - full:updatedAt 比本地见到的都大(或同版本)才整份覆盖;
// - batch:history 只有本批变了的名字,按 name 的水位合入;只有 previousUpdatedAt 正好等于本地水位
//   才敢推进本地水位(否则说明中间漏了别的写入,留给下一次版本轮询去拉整份);
// - updatedAt 比本地水位还旧:说明服务端被回退过,直接强制重拉整份。
export const applyServerHistory = (
  history: Record<string, LatencySample[]>,
  updatedAt?: number,
  seq?: number,
  scope: 'full' | 'batch' = 'full',
  previousUpdatedAt?: number,
) => {
  if (!history || typeof history !== 'object') return
  const mine = typeof seq === 'number' && Number.isFinite(seq) ? seq : ++loadSeq
  const hasUpdatedAt = typeof updatedAt === 'number' && Number.isFinite(updatedAt)
  const currentUpdatedAt = updatedAt as number
  if (hasUpdatedAt && mine >= appliedSeq && currentUpdatedAt < lastUpdatedAt) {
    void loadLatencyHistory({ force: true })
    return
  }
  if (scope === 'batch') {
    const entries = Object.entries(history)
    if (hasUpdatedAt) {
      if (currentUpdatedAt < lastUpdatedAt) return
      let next: Record<string, LatencySample[]> | null = null
      for (const [name, list] of entries) {
        const watermark = nameUpdatedAt.get(name) ?? lastUpdatedAt
        if (currentUpdatedAt < watermark) continue
        if (!next) next = { ...latencyHistory.value }
        next[name] = list
        nameUpdatedAt.set(name, currentUpdatedAt)
      }
      if (next) latencyHistory.value = next
      if (currentUpdatedAt > maxUpdatedAt) maxUpdatedAt = currentUpdatedAt
      if (
        hasLoaded &&
        typeof previousUpdatedAt === 'number' &&
        Number.isFinite(previousUpdatedAt) &&
        previousUpdatedAt === lastUpdatedAt &&
        currentUpdatedAt >= lastUpdatedAt
      ) {
        lastUpdatedAt = currentUpdatedAt
      }
      if (mine > appliedSeq) appliedSeq = mine
      return
    }
    if (mine < appliedSeq) return
    appliedSeq = mine
    latencyHistory.value = { ...latencyHistory.value, ...history }
    return
  }
  const watermark = Math.max(lastUpdatedAt, maxUpdatedAt)
  const advance = hasUpdatedAt && currentUpdatedAt > watermark
  const accept = mine >= appliedSeq && (!hasUpdatedAt || currentUpdatedAt >= watermark)
  if (!advance && !accept) return
  if (mine > appliedSeq) appliedSeq = mine
  latencyHistory.value = history
  hasLoaded = true
  nameUpdatedAt.clear()
  if (hasUpdatedAt) {
    if (currentUpdatedAt > lastUpdatedAt) lastUpdatedAt = currentUpdatedAt
    if (currentUpdatedAt > maxUpdatedAt) maxUpdatedAt = currentUpdatedAt
  }
}

// 本地先插一笔(悬停马上能看到),再报给服务端
const insertLocal = (name: string, sample: LatencySample) => {
  const list = latencyHistory.value[name] || []
  if (list.some((s) => s.time === sample.time)) return
  const next = [...list, sample].sort((a, b) => Date.parse(a.time) - Date.parse(b.time))
  while (next.length > MAX_LATENCY_HISTORY) next.shift()
  latencyHistory.value = { ...latencyHistory.value, [name]: next }
}
const reportLatencySamples = async (samples: (LatencySample & { name: string })[]) => {
  if (!samples.length) return
  for (const s of samples) insertLocal(s.name, { time: s.time, delay: s.delay })
  try {
    const { history } = await postLatencySamples(samples)
    if (history && typeof history === 'object') latencyHistory.value = history
  } catch {
    // 报不上去也不影响本地这一笔
  }
}
export const reportLatencyTimeouts = (names: string[], time = new Date().toISOString()) =>
  reportLatencySamples(names.filter(Boolean).map((name) => ({ name, time, delay: NOT_CONNECTED })))

// 手动测速前记下每个节点最新那笔的时间,测完用它判断服务端有没有收到新结果
export const latestSampleTimes = (names: string[]) =>
  new Map(names.map((name) => [name, last(latencyHistory.value[name])?.time]))

// 手动测成功:圆点以服务端历史为准,所以先本地记一笔马上更新显示
export const insertLocalLatency = (name: string, delay: number, time = new Date().toISOString()) =>
  insertLocal(name, { time, delay })

// 让服务端读内核;读完仍没有新记录的节点(服务端读不到这个内核时),把结果直接报上去,免得显示退回旧值
export const commitLatencySuccesses = async (
  results: { name: string; delay: number }[],
  before: Map<string, string | undefined>,
) => {
  const time = new Date().toISOString()
  for (const r of results) insertLocal(r.name, { time, delay: r.delay })
  const history = await syncLatencyHistory()
  if (!history) return
  await reportLatencySamples(
    results.filter((r) => last(history[r.name])?.time === before.get(r.name)).map((r) => ({ ...r, time })),
  )
}

// 最近 N 次,新的在前
export const getRecentLatencyHistory = (name: string) => [...(latencyHistory.value[name] || [])].reverse()
