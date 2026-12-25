// 解锁定时复测状态(对齐上游 v0.1.515 runtime-streams 的共享 store):
// 多个页面共用一个轮询——有人订阅才拉;后台标签页暂停;运行中 3s 一次、平常 30s 一次,
// 最少间隔 2s;同一时刻只留一个在途请求(序号决定谁的结果生效);可见性变化时立刻补拉;
// 文件保存事件后强制刷新。热应用失败/元数据不可用且有订阅者时弹 alert-warning,条件消失即关。
import {
  fetchUnlockScheduleStatus,
  runUnlockSchedule,
  type OpenboxUnlockScheduleRunResponse,
  type OpenboxUnlockScheduleStatus,
} from '@/api/openbox'
import { dismissNotification, showNotification } from '@/helper/notification'
import { ref } from 'vue'

const POLL_RUNNING_MS = 3_000
const POLL_IDLE_MS = 30_000
const POLL_MIN_MS = 2_000
const HOT_APPLY_NOTIFICATION_KEY = 'openbox-unlock-hot-apply-pending'

export const unlockScheduleStatus = ref<OpenboxUnlockScheduleStatus | null>(null)
export const unlockScheduleError = ref(false)
export const unlockScheduleErrorText = ref('')

let subscribers = 0
let pollTimer: ReturnType<typeof setTimeout> | null = null
let inflight: Promise<boolean> | null = null
let requestSeq = 0
let lastFetchedAt = 0
let hasFetchedOk = false
let visibilityAttached = false
let lastHotApplySignature = ''

const isDocumentHidden = () => typeof document !== 'undefined' && !!document.hidden

const notifyHotApply = (status: OpenboxUnlockScheduleStatus | null) => {
  if (typeof document === 'undefined') return
  const activeState = status?.hotApplyState === 'metadata_unavailable' || status?.hotApplyState === 'failed'
  if (!(subscribers > 0 && status?.active && status.hotApplyPending && activeState)) {
    if (lastHotApplySignature) {
      lastHotApplySignature = ''
      dismissNotification(HOT_APPLY_NOTIFICATION_KEY)
    }
    return
  }
  const reason = status?.lastError?.trim() || ''
  const content =
    status?.hotApplyState === 'metadata_unavailable'
      ? reason
        ? 'unlockHotApplyMetaUnavailableWithReason'
        : 'unlockHotApplyMetaUnavailable'
      : reason
        ? 'unlockHotApplyFailedWithReason'
        : 'unlockHotApplyFailed'
  const signature = `${status?.hotApplyState}:${reason}`
  if (signature === lastHotApplySignature) return
  lastHotApplySignature = signature
  showNotification({
    key: HOT_APPLY_NOTIFICATION_KEY,
    content,
    params: reason ? { message: reason } : undefined,
    type: 'alert-warning',
    timeout: 8_000,
  })
}

const pollDelay = () => (unlockScheduleStatus.value?.running ? POLL_RUNNING_MS : POLL_IDLE_MS)

const clearPollTimer = () => {
  if (pollTimer === null) return
  clearTimeout(pollTimer)
  pollTimer = null
}

const schedulePoll = (delay?: number) => {
  clearPollTimer()
  if (subscribers <= 0 || isDocumentHidden()) return
  const maxDelay = pollDelay()
  const wait = Math.max(0, Math.min(delay ?? maxDelay, maxDelay))
  pollTimer = setTimeout(() => {
    pollTimer = null
    if (subscribers > 0 && !isDocumentHidden()) void refreshUnlockScheduleStatus()
  }, wait)
}

const onVisibilityChange = () => {
  if (subscribers <= 0) return
  if (isDocumentHidden()) {
    clearPollTimer()
    return
  }
  const maxDelay = pollDelay()
  const age = Date.now() - lastFetchedAt
  if (!hasFetchedOk || age < 0 || age >= maxDelay) void refreshUnlockScheduleStatus()
  else schedulePoll(maxDelay - age)
}

const attachVisibility = () => {
  if (visibilityAttached || typeof document === 'undefined' || typeof document.addEventListener !== 'function') return
  document.addEventListener('visibilitychange', onVisibilityChange)
  visibilityAttached = true
}

const detachVisibility = () => {
  if (!visibilityAttached || typeof document === 'undefined' || typeof document.removeEventListener !== 'function') return
  document.removeEventListener('visibilitychange', onVisibilityChange)
  visibilityAttached = false
}

export const refreshUnlockScheduleStatus = async (options?: { force?: boolean }): Promise<boolean> => {
  if (!options?.force && inflight) return inflight
  const seq = ++requestSeq
  const request = (async () => {
    try {
      const status = await fetchUnlockScheduleStatus()
      if (seq !== requestSeq) return false
      unlockScheduleStatus.value = status
      unlockScheduleError.value = false
      unlockScheduleErrorText.value = ''
      if (subscribers > 0) notifyHotApply(status)
      lastFetchedAt = Date.now()
      hasFetchedOk = true
      return true
    } catch (error) {
      if (seq === requestSeq) {
        unlockScheduleError.value = true
        unlockScheduleErrorText.value = error instanceof Error ? error.message : String(error)
      }
      return false
    }
  })()
  inflight = request
  request.finally(() => {
    if (inflight !== request) return
    inflight = null
    if (subscribers > 0 && !isDocumentHidden()) schedulePoll()
  })
  return request
}

export const subscribeUnlockSchedule = () => {
  subscribers += 1
  if (subscribers === 1) {
    attachVisibility()
    if (!isDocumentHidden()) {
      const age = Date.now() - lastFetchedAt
      if (!hasFetchedOk || age < 0 || age >= POLL_MIN_MS) void refreshUnlockScheduleStatus()
      else {
        notifyHotApply(unlockScheduleStatus.value)
        schedulePoll(pollDelay() - age)
      }
    }
  }
  let released = false
  return () => {
    if (released) return
    released = true
    subscribers = Math.max(0, subscribers - 1)
    if (subscribers === 0) {
      clearPollTimer()
      detachVisibility()
      notifyHotApply(null)
    }
  }
}

export const runUnlockScheduleNow = async (force = true): Promise<OpenboxUnlockScheduleRunResponse> => {
  const result = await runUnlockSchedule(force, AbortSignal.timeout(10_000))
  await refreshUnlockScheduleStatus({ force: true })
  return result
}

if (typeof window !== 'undefined') {
  window.addEventListener('openbox:settings-saved', () => {
    lastFetchedAt = 0
    if (subscribers > 0 && !isDocumentHidden()) void refreshUnlockScheduleStatus({ force: true })
    else hasFetchedOk = false
  })
}
