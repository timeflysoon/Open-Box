// 内核服务(启动/停止/重启)的共享状态:侧边栏底部的三个按钮和「后端设置」里的内核卡片
// 共用同一份状态、同一个进行中标记,任一处点了动作另一处同步转圈、同步刷新。
import {
  fetchServiceStatus,
  runServiceAction,
  type OpenboxServiceAction,
  type OpenboxServiceStatus,
} from '@/api/openbox'
import { dismissNotification, showNotification } from '@/helper/notification'
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'

export const serviceStatus = ref<OpenboxServiceStatus | null>(null)
// 查询服务状态失败时的原因(后端给的可读文案)。为 null 表示最近一次查询是成功的。
export const serviceStatusError = ref<string | null>(null)
export const pendingAction = ref<OpenboxServiceAction | null>(null)

const ACTION_LABEL_KEYS: Record<OpenboxServiceAction, string> = {
  start: 'kernelActionStart',
  stop: 'kernelActionStop',
  restart: 'kernelActionRestart',
  enable: 'kernelActionEnable',
  disable: 'kernelActionDisable',
}

export const isStartDisabled = computed(
  () =>
    pendingAction.value !== null ||
    serviceStatus.value === null ||
    Boolean(serviceStatus.value?.core.running) ||
    Boolean(serviceStatus.value?.conflicts.length),
)
export const isStopDisabled = computed(
  () =>
    pendingAction.value !== null ||
    serviceStatus.value === null ||
    !serviceStatus.value.core.running,
)
export const isRestartDisabled = computed(
  () =>
    pendingAction.value !== null ||
    serviceStatus.value === null ||
    !serviceStatus.value?.core.running ||
    Boolean(serviceStatus.value?.conflicts.length),
)
export const isEnableDisabled = computed(
  () =>
    pendingAction.value !== null ||
    serviceStatus.value === null ||
    serviceStatus.value.core.autostart === true,
)
export const isDisableDisabled = computed(
  () =>
    pendingAction.value !== null ||
    serviceStatus.value === null ||
    serviceStatus.value.core.autostart === false,
)

// 内核运行时间本地平滑:状态接口的 uptimeSeconds 是采样时的秒数,两次轮询之间按整秒/分钟/小时
// 边界本地推进显示;采样时刻取请求开始与响应时刻的中点,避免网络延迟让时间跳一下。
const uptimeNow = ref(0)
let uptimeBaseSec: number | null = null
let uptimeSampleAt: number | null = null
let uptimeTimer: ReturnType<typeof setTimeout> | null = null
let uptimeWatchers = 0

const pageHidden = () => typeof document !== 'undefined' && !!document.hidden
const clearUptimeTimer = () => {
  if (uptimeTimer) {
    clearTimeout(uptimeTimer)
    uptimeTimer = null
  }
}
const uptimeDelay = (base: number, elapsedMs: number) => {
  const totalMs = Math.max(0, Math.floor(base)) * 1000 + Math.max(0, Math.floor(elapsedMs))
  const totalSec = Math.floor(totalMs / 1000)
  const step = totalSec < 3600 ? 1000 : totalSec < 86400 ? 60000 : 3600000
  const rem = totalMs % step
  return rem === 0 ? step : step - rem
}
const scheduleUptime = () => {
  clearUptimeTimer()
  if (uptimeWatchers <= 0 || pageHidden() || uptimeBaseSec === null || uptimeSampleAt === null)
    return
  const elapsed = Math.max(0, Date.now() - uptimeSampleAt)
  const delay = Math.max(16, uptimeDelay(uptimeBaseSec, elapsed))
  uptimeTimer = setTimeout(() => {
    uptimeTimer = null
    if (uptimeWatchers <= 0 || pageHidden() || uptimeBaseSec === null) return
    uptimeNow.value = Date.now()
    scheduleUptime()
  }, delay)
}
const applyUptime = (status: OpenboxServiceStatus, sampleAt: number, receivedAt: number) => {
  const core = status.core
  if (!core?.running || core.uptimeSeconds == null || !Number.isFinite(core.uptimeSeconds)) {
    uptimeBaseSec = null
    uptimeSampleAt = null
    clearUptimeTimer()
    return
  }
  uptimeBaseSec = Math.max(0, Math.floor(core.uptimeSeconds))
  uptimeSampleAt = sampleAt
  uptimeNow.value = receivedAt
  scheduleUptime()
}
const onUptimeVisibility = () => {
  if (pageHidden()) {
    clearUptimeTimer()
    return
  }
  if (uptimeBaseSec !== null) {
    uptimeNow.value = Date.now()
    scheduleUptime()
  }
}
if (typeof document !== 'undefined')
  document.addEventListener('visibilitychange', onUptimeVisibility)

// 只采纳最后一次发出的刷新:定时刷新和动作后的刷新会交错,先发后回的旧响应不能把新状态盖回去
let refreshSeq = 0
export const refreshServiceStatus = async () => {
  const mine = ++refreshSeq
  const startedAt = Date.now()
  try {
    const next = await fetchServiceStatus()
    if (mine !== refreshSeq) return
    const receivedAt = Date.now()
    serviceStatus.value = next
    serviceStatusError.value = null
    applyUptime(
      next,
      startedAt <= receivedAt ? Math.floor((startedAt + receivedAt) / 2) : receivedAt,
      receivedAt,
    )
  } catch (e) {
    // 不能静默吞掉:后端 500 时三处状态都显示「—」,用户看不出原因。
    // 典型情形是 /etc/init.d/openbox 被卸载脚本删掉,后端会说清是哪个文件、怎么补。
    if (mine === refreshSeq) serviceStatusError.value = e instanceof Error ? e.message : String(e)
  }
  return serviceStatus.value
}

// 有人在看(侧边栏 / 内核页)时每 10 秒刷一次状态;多处同时用只跑一个定时器
let watchers = 0
let timer: ReturnType<typeof setInterval> | null = null
export const useServiceStatusPolling = (intervalMs = 10_000) => {
  onMounted(() => {
    watchers += 1
    uptimeWatchers += 1
    if (uptimeBaseSec !== null) {
      if (!pageHidden()) uptimeNow.value = Date.now()
      scheduleUptime()
    }
    void refreshServiceStatus()
    if (!timer) {
      timer = setInterval(() => void refreshServiceStatus(), intervalMs)
    }
  })
  onBeforeUnmount(() => {
    watchers -= 1
    uptimeWatchers = Math.max(0, uptimeWatchers - 1)
    if (uptimeWatchers <= 0) clearUptimeTimer()
    if (watchers <= 0 && timer) {
      clearInterval(timer)
      timer = null
      watchers = 0
    }
  })
}

// 有改动要重启内核才生效:内容变了(或第一次出现)就弹一条黄色提示,同一条提示只更新不叠加。
// 上游 v0.1.486 起服务端多给一份 details(具体改了什么),优先按它显示;没有 details 时回退到按 reasons(粗分类)。
const RESTART_REASON_KEYS: Record<string, string> = {
  nodes: 'restartPendingReasonNodes',
  dns: 'restartPendingReasonDns',
  route: 'restartPendingReasonRoute',
  inbounds: 'restartPendingReasonInbounds',
  system: 'restartPendingReasonSystem',
}
const RESTART_DETAIL_KEYS: Record<string, string> = {
  dns_mode: 'restartDetailDnsMode',
  dns_listen_53: 'restartDetailDnsListen53',
  dns_fakeip: 'restartDetailDnsFakeIp',
  dns_upstreams: 'restartDetailDnsUpstreams',
  dns_domain_upstreams: 'restartDetailDnsDomainUpstreams',
  dns_rewrite: 'restartDetailDnsRewrite',
  dns_filter: 'restartDetailDnsFilter',
  dns_node_resolver: 'restartDetailDnsNodeResolver',
  routing_policies: 'restartDetailRoutingPolicies',
  routing_rule_lists: 'restartDetailRoutingRuleLists',
  direct_bypass: 'restartDetailDirectBypass',
  reject_quic: 'restartDetailRejectQuic',
  client_routes: 'restartDetailClientRoutes',
  tun_settings: 'restartDetailTunSettings',
  ipv6_settings: 'restartDetailIpv6Settings',
  bypass_ports: 'restartDetailBypassPorts',
  mihomo_sniff_ports: 'restartDetailMihomoSniffPorts',
  shared_servers: 'restartDetailSharedServers',
  chain_proxies: 'restartDetailChainProxies',
  nodes_and_groups: 'restartDetailNodesAndGroups',
  legacy_deploy: 'restartDetailLegacyDeploy',
}
// 把接口返回的 pendingRestart 直接同步进共享服务状态,不等下一次轮询/重拉。
// 没有 details 时按上游口径不再保留旧 details,reasons 保证是数组。
export const applyPendingRestartToServiceStatus = (
  pending: { pending: boolean; reasons?: string[]; details?: string[] } | undefined,
) => {
  if (!serviceStatus.value || !pending) return
  serviceStatus.value = {
    ...serviceStatus.value,
    pendingRestart: {
      pending: !!pending.pending,
      reasons: Array.isArray(pending.reasons) ? pending.reasons : [],
      ...(Array.isArray(pending.details) ? { details: pending.details } : {}),
    },
  }
}

export const restartPendingSignature = computed(() => {
  const pending = serviceStatus.value?.pendingRestart
  if (!serviceStatus.value?.core.running || !pending?.pending) return ''
  const details = pending.details || []
  if (details.length > 0) return `d:${[...details].sort().join(',')}`
  return [...(pending.reasons || [])].sort().join(',') || 'pending'
})
// 待生效改动的文字列表:有 details 按 details,否则按 reasons;认不得的码丢掉
export const restartPendingReasons = (t: (key: string) => string) => {
  const pending = serviceStatus.value?.pendingRestart
  if (!serviceStatus.value?.core.running || !pending?.pending) return []
  const fromDetails = (pending.details || [])
    .map((code) => (RESTART_DETAIL_KEYS[code] ? t(RESTART_DETAIL_KEYS[code]) : ''))
    .filter(Boolean)
  if (fromDetails.length > 0) return fromDetails
  return (pending.reasons || [])
    .map((code) => (RESTART_REASON_KEYS[code] ? t(RESTART_REASON_KEYS[code]) : ''))
    .filter(Boolean)
}
// 已经由共享提示显示过的待重启签名:订阅保存/刷新会先直接调 showRestartPendingToast,
// 紧接着 watcher 因 pendingRestart 变化触发时不能把同一条提示再刷新一遍。
let shownRestartPendingSignature = ''
// 按当前共享状态显示「有改动要重启内核才生效」标准提示。没有待生效改动(或内核没在运行)时
// 清掉已显示的同 key 提示并返回 false,让调用方决定是否回退到自己的提示文案。
export const showRestartPendingToast = (t: (key: string) => string) => {
  const signature = restartPendingSignature.value
  if (!signature) {
    shownRestartPendingSignature = ''
    dismissNotification('restart-pending')
    return false
  }
  shownRestartPendingSignature = signature
  const reasons = restartPendingReasons(t).join(t('restartPendingReasonSeparator'))
  showNotification({
    content: reasons ? 'restartPendingToast' : 'restartPendingToastPlain',
    params: { reasons },
    key: 'restart-pending',
    type: 'alert-warning',
    timeout: 8000,
  })
  return true
}
export const useRestartPendingToast = () => {
  const { t } = useI18n()
  useServiceStatusPolling()
  watch(restartPendingSignature, (next, prev) => {
    if (!next) {
      shownRestartPendingSignature = ''
      dismissNotification('restart-pending')
      return
    }
    if (next === prev || next === shownRestartPendingSignature) return
    showRestartPendingToast(t)
  })
}

// 检测到和别的代理服务冲突:内核在跑 / 已被自动停掉 / 没在跑,三种说法;冲突的服务变了才再弹
const CONFLICT_TOAST_KEYS = {
  running: 'kernelConflictToastRunning',
  autoStopped: 'kernelConflictToastAutoStopped',
  stopped: 'kernelConflictToast',
} as const
const conflictState = computed(() =>
  serviceStatus.value?.core.running
    ? 'running'
    : serviceStatus.value?.conflictAutoStopped
      ? 'autoStopped'
      : 'stopped',
)
// 「后端设置」内核卡片里的黄色横幅和右上角的提示是同一段话(上游只用提示,横幅是自研的常驻版本),
// 取词和拼名字都走这两个,免得两处慢慢说成两套。
export const conflictToastKey = computed(() => CONFLICT_TOAST_KEYS[conflictState.value])
export const conflictNames = computed(() =>
  (serviceStatus.value?.conflicts || []).map((c) => c.label),
)
const conflictSignature = computed(() => {
  const conflicts = serviceStatus.value?.conflicts || []
  return conflicts.length
    ? `${conflictState.value}:${conflicts
        .map((c) => c.id)
        .sort()
        .join(',')}`
    : ''
})
// 「后端设置」的内核卡片自己就画着一条黄色冲突横幅:它在屏幕上时,右上角再弹一条是重复提示,
// 不弹,并把已经弹出来的关掉。卡片挂载时 +1、卸载时 -1,计数 > 0 即横幅可见。
const conflictBannerCount = ref(0)
export const useConflictBannerPresence = () => {
  onMounted(() => {
    conflictBannerCount.value += 1
  })
  onBeforeUnmount(() => {
    conflictBannerCount.value -= 1
  })
}

export const useKernelConflictToast = () => {
  const { t } = useI18n()
  useServiceStatusPolling()
  watch([conflictSignature, conflictBannerCount], ([next, banners], [prev]) => {
    if (banners > 0) {
      dismissNotification('proxy-conflict')
      return
    }
    if (!next || next === prev) return
    showNotification({
      content: conflictToastKey.value,
      params: { names: conflictNames.value.join(t('listSeparator')) },
      key: 'proxy-conflict',
      type: 'alert-warning',
      timeout: 20000,
    })
  })
}

export const useKernelActions = () => {
  const { t } = useI18n()

  const runKernelAction = async (action: OpenboxServiceAction) => {
    if (pendingAction.value) return
    pendingAction.value = action
    const actionLabel = t(ACTION_LABEL_KEYS[action])
    let actionOk = false
    try {
      const result = await runServiceAction(action)
      if (result.ok) {
        actionOk = true
        // 启动 / 重启带着耗时:重启慢不慢,一眼就看到,不用去翻 logread
        if (typeof result.durationMs === 'number') {
          showNotification({
            content: 'kernelActionSucceededIn',
            params: { action: actionLabel, seconds: (result.durationMs / 1000).toFixed(1) },
            type: 'alert-success',
          })
        } else {
          showNotification({
            content: 'kernelActionSucceeded',
            params: { action: actionLabel },
            type: 'alert-success',
          })
        }
        // 起来了但降过级(auto_redirect 起不来改纯 tun):单独一条黄色提示,多留一会儿让人看完
        if (result.warning) {
          showNotification({
            content: 'kernelActionWarning',
            params: { detail: result.warning },
            type: 'alert-warning',
            timeout: 20000,
          })
        }
      } else {
        // 这台开发机没有 /etc/init.d,ok:false 且 stderr 为空是常态:没细节时至少给个退出码
        const detail =
          result.stderr.trim() || t('kernelActionNoDetail', { code: String(result.code) })
        showNotification({
          content: 'kernelActionFailed',
          params: { action: actionLabel, detail },
          type: 'alert-error',
        })
      }
    } catch (error) {
      showNotification({
        content: 'kernelActionRequestFailed',
        params: { message: error instanceof Error ? error.message : String(error) },
        type: 'alert-error',
      })
    } finally {
      // 动作返回后状态可能还在切换(stop 由 procd 异步收尾、start 后 status 需要片刻),
      // 轮询到目标状态为止(最多 6 秒)再放开按钮,否则用户看到「运行中」会再点一遍。
      const confirmed = await waitForState(action)
      pendingAction.value = null
      if (actionOk && EXPECTED[action] && !confirmed) {
        showNotification({
          content: 'kernelActionUnconfirmed',
          params: { action: actionLabel },
          type: 'alert-error',
          key: 'kernel-action-unconfirmed',
        })
      }
    }
  }

  const EXPECTED: Partial<Record<OpenboxServiceAction, (s: OpenboxServiceStatus) => boolean>> = {
    start: (s) => s.core.running,
    restart: (s) => s.core.running,
    stop: (s) => !s.core.running,
    enable: (s) => s.core.autostart === true,
    disable: (s) => s.core.autostart === false,
  }
  const waitForState = async (action: OpenboxServiceAction): Promise<boolean> => {
    const expect = EXPECTED[action]
    if (!expect) return true
    const deadline = Date.now() + 6000
    for (;;) {
      await refreshServiceStatus()
      if (serviceStatus.value && expect(serviceStatus.value)) return true
      if (Date.now() >= deadline) return false
      await new Promise((resolve) => window.setTimeout(resolve, 400))
    }
  }

  return { runKernelAction }
}

// 「1天2小时」「1小时3分钟」「3分钟20秒」:与上游 v0.1.511 逐字一致——按天 / 小时 / 分钟三档,
// 只显示当前档和下一档;不足一小时就带秒(unitSecond),所以不会有「0m」这种半句。
export const formatUptime = (seconds: number | null | undefined, t: (key: string) => string) => {
  if (seconds === null || seconds === undefined || !Number.isFinite(seconds)) return '—'
  const total = Math.max(0, Math.floor(seconds))
  const days = Math.floor(total / 86400)
  const hours = Math.floor((total % 86400) / 3600)
  const minutes = Math.floor((total % 3600) / 60)
  const secs = total % 60
  if (days) return `${days}${t('unitDay')}${hours}${t('unitHour')}`.trim()
  if (hours) return `${hours}${t('unitHour')}${minutes}${t('unitMinute')}`.trim()
  return `${minutes}${t('unitMinute')}${secs}${t('unitSecond')}`.trim()
}
const currentUptimeSeconds = () => {
  const core = serviceStatus.value?.core
  if (!core?.running || core.uptimeSeconds == null || !Number.isFinite(core.uptimeSeconds))
    return null
  const base = Math.max(0, Math.floor(core.uptimeSeconds))
  if (uptimeSampleAt === null || uptimeBaseSec !== base) return base
  return base + Math.max(0, Math.floor((uptimeNow.value - uptimeSampleAt) / 1000))
}
export const kernelUptimeText = (t: (key: string) => string) =>
  formatUptime(currentUptimeSeconds(), t)
