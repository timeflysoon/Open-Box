// 节点评分的共享缓存(上游 v0.1.5xx 代理页用):
// 代理页一屏可能有上百个节点卡,每张卡各自去拉评分会把后端打爆,所以这里整页拉一次,按节点名摊平成一张表。
//
// 上游从 v0.1.509 起把两件事拆成了两支接口、两套轮询:
//   - 节点分:GET /api/openbox/node-quality/scores(一次给全部节点,不分页、不带图表);
//   - 订阅整体分:GET /api/openbox/node-quality?allSubscriptions=true&search=(只给订阅汇总)。
// 拆开的好处是订阅管理页只订阅订阅分,不用跟着把每条订阅的节点都展开一遍;两边各自 30 秒刷新、
// 各自按「有没有人挂着标签」计数,标签页不可见时停。
import { fetchNodeQuality, fetchNodeQualityScores } from '@/api/openbox'
import type { OpenboxQualityGrade, OpenboxQualitySubscription } from '@/api/openbox'
import { NOT_CONNECTED } from '@/constant'
import { showNotification } from '@/helper/notification'
import { bandwidthBusy, testNodeBandwidth } from '@/store/bandwidth'
import { getEffectiveTestUrl, getLatencyByName, proxyLatencyTest } from '@/store/proxies'
import { ref, watch } from 'vue'

type ScoreEntry = { score: number | null; stale: boolean; provisional?: boolean; downloadFailed?: boolean; state?: string }

// 订阅整体评分(node-quality 的 subscriptions[].score):订阅卡片上「58 分」那一段用它,
// 按订阅 id 存。字段与上游一样:覆盖率不足 80% 且不是沿用的旧分就不显示,所以 coverage 要带上。
type SubscriptionScoreEntry = {
  score: number | null
  stale: boolean
  scoreAt: number | string | null
  coverage: number
  grade: OpenboxQualityGrade
  provisional: boolean
}

const scores = ref<Record<string, ScoreEntry>>({})
const subscriptionScores = ref<Record<string, SubscriptionScoreEntry>>({})
const nodesLoadedAt = ref(0)
const subsLoadedAt = ref(0)
const nodesLoading = ref(false)
const subsLoading = ref(false)

// 评分多久算过期(毫秒)
const TTL = 30_000

export const nodeScore = (name?: string | null): ScoreEntry | null => {
  if (!name) return null
  return scores.value[name] ?? null
}

export const subscriptionScore = (id?: string | null): SubscriptionScoreEntry | null => {
  if (!id) return null
  return subscriptionScores.value[id] ?? null
}

// 一份 subscriptions[] 摊进订阅评分表;后出现的覆盖前面的(与按订阅 id 查的口径一致)
const collectSubscriptionScores = (
  into: Record<string, SubscriptionScoreEntry>,
  subs: OpenboxQualitySubscription[] | undefined,
) => {
  for (const sub of subs ?? []) {
    if (!sub?.id) continue
    into[sub.id] = {
      score: typeof sub.score === 'number' ? sub.score : null,
      stale: sub.scoreStale === true,
      scoreAt: sub.scoreAt ?? null,
      coverage: typeof sub.coverage === 'number' && Number.isFinite(sub.coverage) ? sub.coverage : 0,
      grade: sub.grade,
      provisional: sub.provisional === true,
    }
  }
}

export const nodeScoresLoading = nodesLoading
export const subscriptionScoresLoading = subsLoading

// 拉一次订阅整体评分(1 次请求,只取订阅汇总)。force=true 时忽略 TTL(刷新评分按钮用)
export const loadSubscriptionScores = async (force = false) => {
  if (subsLoading.value) return
  const now = Date.now()
  if (!force && subsLoadedAt.value && now - subsLoadedAt.value < TTL) return
  subsLoading.value = true
  try {
    const res = await fetchNodeQuality({ allSubscriptions: true, search: '' })
    const next: Record<string, SubscriptionScoreEntry> = {}
    collectSubscriptionScores(next, res.subscriptions)
    subscriptionScores.value = next
    subsLoadedAt.value = Date.now()
  } catch {
    // 拉不到就保持上一次的表(首次为空),不弹错、不打断页面
  } finally {
    subsLoading.value = false
  }
}

// 511:节点质量卡拿到完整订阅数据后同步订阅整体评分缓存(搜索时只挑命中的订阅,不整体替换)
export const applySubscriptionScores = (subs: OpenboxQualitySubscription[], options: { replace?: boolean } = {}) => {
  const next: Record<string, SubscriptionScoreEntry> = options.replace ? {} : { ...subscriptionScores.value }
  collectSubscriptionScores(next, subs)
  subscriptionScores.value = next
  subsLoadedAt.value = Date.now()
}

// 拉一次全部节点的评分(1 次请求)。force=true 时忽略 TTL 和进行中的普通请求,
// 再发一次并只采纳最后一次响应(对齐上游 v0.1.526 的 refreshNodeScores({force:true}))。
let nodesRequestSeq = 0
export const loadNodeScores = async (force = false) => {
  if (!force && nodesLoading.value) return
  const now = Date.now()
  if (!force && nodesLoadedAt.value && now - nodesLoadedAt.value < TTL) return
  const mine = ++nodesRequestSeq
  nodesLoading.value = true
  try {
    const res = await fetchNodeQualityScores()
    if (mine !== nodesRequestSeq) return
    const next: Record<string, ScoreEntry> = {}
    for (const [tag, item] of Object.entries(res.scores ?? {})) {
      next[tag] = { score: typeof item.score === 'number' ? item.score : null, stale: item.scoreStale === true, provisional: item.provisional === true, downloadFailed: item.downloadFailed === true, state: item.state }
    }
    scores.value = next
    nodesLoadedAt.value = Date.now()
  } catch {
    // 同上:拿不到就保持原样,卡片上不显示评分那一段
  } finally {
    if (mine === nodesRequestSeq) nodesLoading.value = false
  }
}

// 511:节点标签「刷新评分」的忙碌表(按节点名),标签按钮的 loading 与禁用跟着它走。
// 流程与上游一致:重测延迟 -> 强刷节点评分 -> 通过则把带宽实测排进队列(静默)并沿用同一条通知,
// 不通过(超时/拒绝)提示未通过;带宽完成时由 bandwidth store 用同一个 key 更新为完成/失败。
export const scoreRefreshing = ref<Record<string, boolean>>({})

export const refreshNodeScore = async (name: string, groupName?: string) => {
  if (!name || scoreRefreshing.value[name] || bandwidthBusy(name)) return
  const key = `node-score-refresh-${name}`
  scoreRefreshing.value = { ...scoreRefreshing.value, [name]: true }
  showNotification({ content: 'nodeScoreRefreshStarted', key, type: 'alert-info', params: { name } })
  try {
    let passed = false
    try {
      await proxyLatencyTest(name, getEffectiveTestUrl(name, groupName), groupName)
    } catch {}
    await loadNodeScores(true)
    passed = getLatencyByName(name, groupName) > NOT_CONNECTED
    if (passed) {
      try {
        const queued = await testNodeBandwidth(name, { silentQueued: true, notificationKey: key })
        showNotification({
          content: queued ? 'nodeScoreRefreshQueued' : 'nodeScoreRefreshDone',
          key,
          type: queued ? 'alert-info' : 'alert-success',
          params: { name },
        })
      } catch (err) {
        showNotification({
          content: 'nodeScoreRefreshFailed',
          key,
          type: 'alert-error',
          params: { message: err instanceof Error ? err.message : String(err) },
        })
      }
    } else {
      showNotification({ content: 'nodeScoreRefreshUnavailable', key, type: 'alert-warning', params: { name } })
    }
  } finally {
    const next = { ...scoreRefreshing.value }
    delete next[name]
    scoreRefreshing.value = next
  }
}

// ===== 共享轮询(对齐上游 v0.1.5xx)=====
// 上游的评分不靠页面手动去拉:只要有节点标签挂在页面上,就自动订阅这一份共享轮询——
// 第一个订阅者进来时立即拉一次(距上次不足 2 秒就等到整 30 秒再拉),之后每 30 秒刷新;
// 标签页不可见时停,重新可见时按距上次的间隔补拉;最后一个订阅者走了就整个停掉。
// 节点分与订阅分各有一份独立的计数与定时器,互不影响。
const POLL_MS = 30_000
const MIN_GAP_MS = 2_000

type Poll = {
  load: (force?: boolean) => Promise<void>
  loadedAt: () => number
  subscribers: number
  timer?: ReturnType<typeof setInterval>
  kick?: ReturnType<typeof setTimeout>
}

const makePoll = (load: (force?: boolean) => Promise<void>, loadedAt: () => number): Poll => ({
  load,
  loadedAt,
  subscribers: 0,
})

const nodePoll = makePoll(loadNodeScores, () => nodesLoadedAt.value)
const subsPoll = makePoll(loadSubscriptionScores, () => subsLoadedAt.value)
const polls = [nodePoll, subsPoll]

let visibilityBound = false

const isHidden = () => typeof document !== 'undefined' && document.hidden

const stopPoll = (p: Poll) => {
  if (p.timer) {
    clearInterval(p.timer)
    p.timer = undefined
  }
  if (p.kick) {
    clearTimeout(p.kick)
    p.kick = undefined
  }
}

const startPoll = (p: Poll) => {
  if (p.timer) return
  p.timer = setInterval(() => {
    if (p.subscribers <= 0 || isHidden()) {
      stopPoll(p)
      return
    }
    void p.load(true)
  }, POLL_MS)
}

// 距上次拉取不够久:先等到整 30 秒再拉,拉的时候顺带把定时器接上
const scheduleNext = (p: Poll, delay: number) => {
  if (p.kick) clearTimeout(p.kick)
  if (p.subscribers <= 0 || isHidden()) return
  p.kick = setTimeout(
    () => {
      p.kick = undefined
      if (p.subscribers <= 0 || isHidden()) return
      startPoll(p)
      void p.load(true)
    },
    Math.max(0, Math.min(delay, POLL_MS)),
  )
}

const onVisibilityChange = () => {
  for (const p of polls) {
    if (p.subscribers <= 0) continue
    if (isHidden()) {
      stopPoll(p)
      continue
    }
    const elapsed = Date.now() - p.loadedAt()
    if (!p.loadedAt() || elapsed < 0 || elapsed >= POLL_MS) {
      startPoll(p)
      void p.load(true)
    } else {
      scheduleNext(p, POLL_MS - elapsed)
    }
  }
}

const bindVisibility = () => {
  if (visibilityBound || typeof document === 'undefined') return
  document.addEventListener('visibilitychange', onVisibilityChange)
  visibilityBound = true
}

const unbindVisibility = () => {
  if (!visibilityBound || polls.some((p) => p.subscribers > 0)) return
  if (typeof document === 'undefined') return
  document.removeEventListener('visibilitychange', onVisibilityChange)
  visibilityBound = false
}

const usePoll = (p: Poll, enabled: () => boolean) => {
  watch(
    enabled,
    (on, _prev, onCleanup) => {
      if (!on) return
      p.subscribers += 1
      if (p.subscribers === 1) {
        bindVisibility()
        if (!isHidden()) {
          const elapsed = Date.now() - p.loadedAt()
          if (!p.loadedAt() || elapsed < 0 || elapsed >= MIN_GAP_MS) {
            startPoll(p)
            void p.load(true)
          } else {
            scheduleNext(p, POLL_MS - elapsed)
          }
        }
      }
      onCleanup(() => {
        p.subscribers = Math.max(0, p.subscribers - 1)
        if (p.subscribers === 0) {
          stopPoll(p)
          setTimeout(unbindVisibility, 0)
        }
      })
    },
    { immediate: true },
  )
}

// 节点分轮询:节点标签 / 节点卡在页面上时订阅。enabled 给 false 时不订阅。
export const useNodeScores = (enabled: () => boolean = () => true) => usePoll(nodePoll, enabled)

// 订阅整体分轮询:订阅卡片在页面上时订阅(与上游 SubscriptionCard 里的 oe() 一致)。
export const useSubscriptionScores = (enabled: () => boolean = () => true) => usePoll(subsPoll, enabled)
