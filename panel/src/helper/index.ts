import { NOT_CONNECTED, PROXY_TYPE, ROUTE_NAME } from '@/constant'
import { timeSaved } from '@/store/overview'
import { hiddenGroupMap, proxyMap } from '@/store/proxies'
import { bandwidthAdequateThreshold, bandwidthPoorThreshold, lowLatency, mediumLatency, nodeScoreThresholds } from '@/store/settings'
import type { Connection, Proxy } from '@/types'
import dayjs from 'dayjs'
import * as ipaddr from 'ipaddr.js'
import { head } from 'lodash'
import { computed } from 'vue'
import { prettyBytesHelper } from './utils'

export const isProxyGroup = (name: string) => {
  const proxyNode = proxyMap.value[name]

  if (!proxyNode) {
    return false
  }

  if (proxyNode.all?.length) {
    return true
  }

  return [
    PROXY_TYPE.Dns,
    PROXY_TYPE.Compatible,
    PROXY_TYPE.Direct,
    PROXY_TYPE.Reject,
    PROXY_TYPE.RejectDrop,
    PROXY_TYPE.Pass,
    PROXY_TYPE.Fallback,
    PROXY_TYPE.URLTest,
    PROXY_TYPE.LoadBalance,
    PROXY_TYPE.Selector,
    PROXY_TYPE.Smart,
  ].includes(proxyNode.type.toLowerCase() as PROXY_TYPE)
}

export const isPassRuleProxy = (proxy: Pick<Proxy, 'name' | 'type'>) =>
  proxy.name.trim().toUpperCase() === 'PASS-RULE' || proxy.type.trim().toLowerCase() === 'passrule'

export const getProxyNodeProtocolDescription = (
  proxy: Pick<Proxy, 'type' | 'udp' | 'xudp'>,
  ipv6 = false,
) => {
  const protocol = proxy.type
    .toLowerCase()
    .replace('shadowsocks', 'ss')
    .replace('hysteria', 'hy')
    .replace('wireguard', 'wg')
  const transport = proxy.udp ? (proxy.xudp ? 'xudp' : 'udp') : 'tcp'

  return [protocol, transport, ipv6 ? 'IPv6' : ''].filter(Boolean).join(' / ')
}

export const getHostFromConnection = (connection: Connection) => {
  const port = connection.metadata.destinationPort
  const host =
    connection.metadata.host || connection.metadata.sniffHost || connection.metadata.destinationIP

  if (host.includes(':')) {
    return `[${host}]:${port}`
  }
  return `${host}:${port}`
}

export const getProcessFromConnection = (connection: Connection) => {
  return (
    connection.metadata.process ||
    connection.metadata.processPath.replace(/^.*[/\\](.*)$/, '$1') ||
    '-'
  )
}

export const getDestinationFromConnection = (connection: Connection) => {
  const finalProxyType = proxyMap.value[head(connection.chains) || '']?.type.toLowerCase()

  if (finalProxyType === PROXY_TYPE.Direct && connection.metadata.remoteDestination) {
    return connection.metadata.remoteDestination
  }

  return connection.metadata.destinationIP || connection.metadata.host
}

export const getDestinationTypeFromConnection = (connection: Connection) => {
  const destination = getDestinationFromConnection(connection)

  if (ipaddr.IPv4.isIPv4(destination)) {
    return 'IPv4'
  } else if (ipaddr.IPv6.isIPv6(destination)) {
    return 'IPv6'
  } else {
    return 'FQDN'
  }
}

export const getNetworkTypeFromConnection = (connection: Connection) => {
  return `${connection.metadata.type} | ${connection.metadata.network}`
}

export const getInboundUserFromConnection = (connection: Connection) => {
  return (
    connection.metadata.inboundUser ||
    connection.metadata.inboundName ||
    connection.metadata.inboundPort ||
    '-'
  )
}

export const getToolTipForParams = (
  params: ToolTipParams,
  config: {
    suffix: string
    binary: boolean
  },
) => {
  const { suffix = '', binary = false } = config

  // fake data
  if (params.data.name < timeSaved + 1) {
    return ``
  }
  return `
    <div class="flex items-center my-2 gap-1">
      <div class="w-4 h-4 rounded-full" style="background-color: ${params.color}"></div>
      ${params.seriesName}
      (${dayjs(params.data.name).format('HH:mm:ss')}): ${prettyBytesHelper(params.data.value, {
        binary: binary,
      })}${suffix}
    </div>`
}

export const getColorForLatency = (latency: number) => {
  if (latency === NOT_CONNECTED) {
    return ''
  } else if (latency < lowLatency.value) {
    return 'text-low-latency'
  } else if (latency <= mediumLatency.value) {
    return 'text-medium-latency'
  } else {
    return 'text-high-latency'
  }
}

// 带宽(Mbps)着色:没有有效值不着色;≤ 不足阈值红,≤ 一般阈值橙,更高绿。一般阈值不会低于不足阈值
export const getColorForBandwidth = (mbps?: number | null) => {
  if (mbps == null || !Number.isFinite(mbps) || mbps < 0) return ''
  const poor = Number.isFinite(Number(bandwidthPoorThreshold.value)) ? Math.max(0, Number(bandwidthPoorThreshold.value)) : 5
  const adequate = Number.isFinite(Number(bandwidthAdequateThreshold.value))
    ? Math.max(poor, Number(bandwidthAdequateThreshold.value))
    : Math.max(poor, 20)
  if (mbps <= poor) return 'text-high-latency'
  if (mbps <= adequate) return 'text-medium-latency'
  return 'text-low-latency'
}
// 类名要写全,Tailwind 只编它在源码里见过的类
export const getBgColorForBandwidth = (mbps?: number | null) => {
  switch (getColorForBandwidth(mbps)) {
    case 'text-low-latency': return 'bg-low-latency'
    case 'text-medium-latency': return 'bg-medium-latency'
    case 'text-high-latency': return 'bg-high-latency'
    default: return 'bg-base-content/20'
  }
}

// 节点评分分档:低于 poor 为 poor,低于 fair 为 fair,更高为 excellent;分数缺失返回 null(阈值在设置 → 前端面板 → 检测阈值)
export type NodeScoreGrade = 'poor' | 'fair' | 'excellent'
export const getNodeScoreGrade = (score?: number | null): NodeScoreGrade | null => {
  if (score == null || !Number.isFinite(score)) return null
  const [poor, fair] = nodeScoreThresholds.value
  return score < poor ? 'poor' : score < fair ? 'fair' : 'excellent'
}
// 类名要写全,Tailwind 只编它在源码里见过的类;stale(沿用上一次评分)一律灰色
export const getBgColorForNodeScore = (score?: number | null, stale = false) => {
  switch (getColorForNodeScore(score, stale)) {
    case 'text-low-latency': return 'bg-low-latency'
    case 'text-medium-latency': return 'bg-medium-latency'
    case 'text-high-latency': return 'bg-high-latency'
    default: return 'bg-base-content/20'
  }
}

export const getColorForNodeScore = (score?: number | null, stale = false) => {
  if (stale) return 'text-base-content/70'
  const grade = getNodeScoreGrade(score)
  if (!grade) return 'text-base-content/70'
  return grade === 'excellent' ? 'text-low-latency' : grade === 'fair' ? 'text-medium-latency' : 'text-high-latency'
}

export const renderRoutes = computed(() => {
  return Object.values(ROUTE_NAME).filter((r) => {
    return ![
      ROUTE_NAME.login,
      ROUTE_NAME.setup,
      // 订阅/分流/内核已并入「设置」页的一级页签,不再是侧边栏里的独立目的地。
      // renderRoutes 同时驱动侧边栏、键盘快捷键和左右滑动切页,从这里摘掉就三处
      // 一起生效;它们的路由本身保留为重定向(见 router/index.ts),老书签仍能落地。
      ROUTE_NAME.subscriptions,
      ROUTE_NAME.routing,
      ROUTE_NAME.kernel,
      // 规则、日志并进了「连接」页顶栏的页签(见 views/ConnectionsPage.vue)
      ROUTE_NAME.rules,
      ROUTE_NAME.logs,
    ].includes(r)
  })
})

export const isHiddenGroup = (group: string) => {
  if (Reflect.has(hiddenGroupMap.value, group)) {
    return hiddenGroupMap.value[group]
  }

  return proxyMap.value[group]?.hidden
}
