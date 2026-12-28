// 订阅导入进度的文案与百分比。
//
// 后端(或上游)用 ndjson 逐行推 `{progress:{stage,host,total,completed,failed,nodes,method}}`,
// 阶段顺序:login → bridge → fetching → parsing → vetting → saving → applying。
// 这里把「阶段 + 第几条 / 共几条」翻译成一句人话,并给出进度条该走多长。
// 文案全部来自语言包,键名与上游 v0.1.511 一致(subscriptionProgress*)。
import type { SubscriptionProgress } from '@/api/openbox'

// kind 决定「单条抓取」这一步用哪组词:
//   preview = 正在检测订阅…   save = 正在拉取订阅…   login = 正在登录…
export type ProgressKind = 'preview' | 'save' | 'login'

const defaultKey = (kind: ProgressKind): string => {
  switch (kind) {
    case 'login':
      return 'subscriptionProgressLogin'
    case 'save':
      return 'subscriptionProgressSaving'
    default:
      return 'subscriptionProgressPreviewSingle'
  }
}

export const subscriptionProgressLabel = (
  t: (key: string, params?: Record<string, unknown>) => string,
  kind: ProgressKind,
  progress: SubscriptionProgress | null | undefined,
  totalHint = 0,
): string => {
  if (!progress) return t(defaultKey(kind))
  const host = progress.host || ''
  const withHost = (key: string) => (host ? `${t(key, { host })}` : t(key))

  switch (progress.stage) {
    case 'login':
      return withHost(host ? 'subscriptionProgressLoginHost' : 'subscriptionProgressLogin')
    case 'bridge':
      return withHost(host ? 'subscriptionProgressBridgeHost' : 'subscriptionProgressBridge')
    case 'fetching': {
      const total = progress.total && progress.total > 1 ? progress.total : totalHint
      if (total > 1) {
        const params = {
          completed: String(progress.completed ?? 0),
          total: String(total),
          failed: String(progress.failed ?? 0),
        }
        const failed = (progress.failed ?? 0) > 0
        const key =
          kind === 'preview'
            ? failed
              ? 'subscriptionProgressPreviewFetchingFailed'
              : 'subscriptionProgressPreviewFetching'
            : failed
              ? 'subscriptionProgressSaveFetchingFailed'
              : 'subscriptionProgressSaveFetching'
        const label = t(key, params)
        return host ? `${label} · ${host}` : label
      }
      if (progress.method === 'proxy') {
        return host
          ? t('subscriptionProgressFetchingProxyHost', { host })
          : t('subscriptionProgressFetchingProxy')
      }
      if (progress.method === 'curl') {
        return host
          ? t('subscriptionProgressFetchingCurlHost', { host })
          : t('subscriptionProgressFetchingCurl')
      }
      if (kind === 'preview') {
        return host
          ? t('subscriptionProgressPreviewSingleHost', { host })
          : t('subscriptionProgressPreviewSingle')
      }
      return host
        ? t('subscriptionProgressSaveSingleHost', { host })
        : t('subscriptionProgressSaveSingle')
    }
    case 'parsing':
      return t('subscriptionProgressParsing')
    case 'vetting':
      return progress.nodes
        ? t('subscriptionProgressVettingCount', { count: String(progress.nodes) })
        : t('subscriptionProgressVetting')
    case 'saving':
      return t('subscriptionProgressSaving')
    case 'applying':
      return t('subscriptionProgressApplying')
    default:
      return t(defaultKey(kind))
  }
}

// 只有多链接抓取（total > 1）才有确切百分比;单条 / 不知道总条数时一律 null,
// 底栏只显示 spinner + 阶段文案,不画进度条(对齐 526:oeProbeForEagerK22 > 1 才算)。
export const subscriptionProgressPercent = (
  progress: SubscriptionProgress | null | undefined,
  totalHint = 0,
): number | null => {
  if (!progress) return null
  const total = progress.total && progress.total > 1 ? progress.total : totalHint
  if (total <= 1) return null
  switch (progress.stage) {
    case 'fetching':
      return Math.min(85, Math.round(((progress.completed ?? 0) / total) * 85))
    case 'parsing':
      return 88
    case 'vetting':
      return 92
    case 'saving':
      return 96
    case 'applying':
      return 98
    default:
      return null
  }
}
