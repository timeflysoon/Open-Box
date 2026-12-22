import {
  fetchBandwidthStatus,
  queueNodeBandwidth,
  queueSubscriptionBandwidth,
  type OpenboxBandwidthMeasurement,
  type OpenboxBandwidthQueueResult,
} from '@/api/openbox'
import { latencyReasonText } from '@/helper/latencyReason'
import { showNotification } from '@/helper/notification'
import { loadNodeScores } from '@/store/nodeScore'
import { onMounted, onUnmounted, ref } from 'vue'

// 带宽实测的共享状态:节点标签、订阅卡片、悬浮页签都读这一份。有组件挂着时每 2 秒看一眼,
// 有手动重测在等或有订阅在排队就真去取,否则最多每 10 秒取一次
const measurements = ref<Record<string, OpenboxBandwidthMeasurement>>({})
const pendingBySubscription = ref<Record<string, number>>({})
// 节点标签上的「检测中」:点了重测到出结果之前一直亮,不是只亮到入队返回
const pendingNodes = ref<Record<string, boolean>>({})
// 等结果的手动重测:节点名 → 这次入队的 requestedAt 与可选的通知 key。测完(成功或失败)才弹结果、才移出
type Watching = { requestedAt?: number; notificationKey?: string }
const watching = new Map<string, Watching>()

let users = 0
let timer: ReturnType<typeof setInterval> | undefined
let inflight: Promise<void> | undefined
let lastFetchedAt = 0

const clearWatch = (name: string) => {
  watching.delete(name)
  const next = { ...pendingNodes.value }
  delete next[name]
  pendingNodes.value = next
}

const notifyFailed = (message: string) =>
  showNotification({ content: 'bandwidthManualFailed', params: { message }, type: 'alert-error' })

// 511:带 notificationKey 的是节点评分「刷新评分」那条通知(同一 key 更新为完成/失败),
// 不带的是标签/订阅卡片上的手动重测通知。
const finishScoreNotification = (name: string, key: string, ok: boolean, reason?: string) => {
  if (ok) {
    showNotification({ content: 'nodeScoreRefreshDone', key, type: 'alert-success', params: { name } })
  } else {
    showNotification({
      content: 'nodeScoreRefreshFailed',
      key,
      type: 'alert-error',
      params: { message: `${name} · ${reason || latencyReasonText('error')}` },
    })
  }
}

// 对一遍状态:哪些手动重测已经有结果了,有就弹一条;状态有变化时强刷节点评分
const settleWatching = (status: Awaited<ReturnType<typeof fetchBandwidthStatus>>) => {
  let changed = false
  for (const [name, watch] of watching) {
    const { requestedAt, notificationKey } = watch
    const m = status.measurements?.[name]
    if (!m && status.lastError && !status.running && !Object.values(status.pendingBySubscription || {}).some(Boolean)) {
      clearWatch(name)
      changed = true
      if (notificationKey) finishScoreNotification(name, notificationKey, false, status.lastError)
      else notifyFailed(`${name} · ${status.lastError}`)
      continue
    }
    // 还在排队 / 测着,或者测量里还是上一次的结果(requestedAt 对不上、没有 completedAt)
    if (!m || m.pending || (requestedAt !== undefined && (m.requestedAt !== requestedAt || !m.completedAt))) continue
    clearWatch(name)
    changed = true
    if (m.error || m.failed || m.mbps == null) {
      if (notificationKey) finishScoreNotification(name, notificationKey, false, latencyReasonText(m.reason || 'error'))
      else notifyFailed(`${name} · ${latencyReasonText(m.reason || 'error')}`)
    } else if (notificationKey) {
      finishScoreNotification(name, notificationKey, true)
    } else {
      // 上游 v0.1.493:测出正数 Mbps 但近期失败还在降权时,用「仍受降权影响,继续测速可恢复」的说法
      showNotification({
        content: m.downloadFailed ? 'bandwidthManualCompleteRecovering' : 'bandwidthManualComplete',
        params: { name, value: String(Math.round(m.mbps)) },
        type: 'alert-success',
      })
    }
  }
  if (changed) void loadNodeScores(true)
}

export const refreshBandwidth = () =>
  (inflight ??= fetchBandwidthStatus()
    .then((status) => {
      measurements.value = status.measurements || {}
      pendingBySubscription.value = status.pendingBySubscription || {}
      lastFetchedAt = Date.now()
      settleWatching(status)
    })
    .catch(() => {})
    .finally(() => {
      inflight = undefined
    }))

// 必须在组件 setup 里调用:靠挂载/卸载计数起停轮询
export const useBandwidth = () => {
  onMounted(() => {
    if (++users === 1) {
      refreshBandwidth()
      timer = setInterval(() => {
        if (document.hidden) return
        if (watching.size || Object.values(pendingBySubscription.value).some(Boolean) || Date.now() - lastFetchedAt >= 10_000) {
          refreshBandwidth()
        }
      }, 2_000)
    }
  })
  onUnmounted(() => {
    if (--users === 0) {
      clearInterval(timer)
      timer = undefined
    }
  })
  return { bandwidthMeasurements: measurements, bandwidthPending: pendingBySubscription, bandwidthPendingNodes: pendingNodes }
}

const notifyQueued = (result: OpenboxBandwidthQueueResult, key?: string) => {
  pendingBySubscription.value = result.pendingBySubscription
  showNotification({
    content: 'bandwidthManualQueued',
    key,
    params: { queued: String(result.queued), joined: String(result.joined || 0) },
    type: 'alert-info',
  })
}
export const testSubscriptionBandwidth = async (id: string) => {
  if (pendingBySubscription.value[id]) return
  pendingBySubscription.value = { ...pendingBySubscription.value, [id]: 1 }
  try {
    notifyQueued(await queueSubscriptionBandwidth(id))
  } catch (e) {
    const next = { ...pendingBySubscription.value }
    delete next[id]
    pendingBySubscription.value = next
    notifyFailed(e instanceof Error ? e.message : String(e))
  } finally {
    await refreshBandwidth()
  }
}

// 511:节点标签上的带宽按钮 / 刷新评分共用这一支。silentQueued 用于评分刷新(排队时不覆盖通知),
// 返回值表示有没有真的排进队列。
export const testNodeBandwidth = async (
  name: string,
  opts: { silentQueued?: boolean; notificationKey?: string } = {},
): Promise<boolean> => {
  if (pendingNodes.value[name] || measurements.value[name]?.pending) return false
  pendingNodes.value = { ...pendingNodes.value, [name]: true }
  const key = opts.notificationKey || `bandwidth-manual-${name}`
  try {
    const result = await queueNodeBandwidth(name)
    watching.set(name, { requestedAt: result.requestedAt, notificationKey: opts.notificationKey })
    if (!opts.silentQueued) notifyQueued(result, key)
    return true
  } catch (e) {
    clearWatch(name)
    if (opts.silentQueued) throw e
    notifyFailed(e instanceof Error ? e.message : String(e))
    return false
  } finally {
    await refreshBandwidth()
  }
}

export const bandwidthBusy = (name: string) => !!pendingNodes.value[name] || !!measurements.value[name]?.pending
