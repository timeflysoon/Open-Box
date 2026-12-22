import { NOT_CONNECTED, PROXY_CHAIN_DIRECTION, PROXY_TYPE, ROUTE_NAME } from '@/constant'
import { i18n } from '@/i18n'
import { displayRewrittenDomain } from '@/helper/domainRewrite'
import { siteSetNames } from '@/store/openboxSiteSets'
import { timeSaved } from '@/store/overview'
import { hiddenGroupMap, proxyMap } from '@/store/proxies'
import { bandwidthAdequateThreshold, bandwidthPoorThreshold, lowLatency, mediumLatency, nodeScoreThresholds, proxyChainDirection } from '@/store/settings'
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

// 511 Ka():有端口时把 IPv6 套上方括号
const withPort = (host: string, port?: string | number) =>
  port ? `${host.includes(':') ? `[${host}]` : host}:${port}` : host

// 511 rn():连接展示用的原始主机名(目标 / sniff / IP)
export const getConnectionRawHost = (connection: Connection) =>
  connection.metadata.host || connection.metadata.sniffHost || connection.metadata.destinationIP || ''

// 511 hL():域名重写链 + 端口
export const getHostFromConnection = (connection: Connection) =>
  withPort(
    displayRewrittenDomain(getConnectionRawHost(connection)),
    connection.metadata.destinationPort,
  )

export const getProcessFromConnection = (connection: Connection) => {
  return (
    connection.metadata.process ||
    connection.metadata.processPath.replace(/^.*[/\\](.*)$/, '$1') ||
    '-'
  )
}

// 511 Il():直连出站且内核给了 remoteDestination 时显示 remoteDestination,否则目的 IP / 域名
const getRawDestinationFromConnection = (connection: Connection) => {
  const finalProxyType = proxyMap.value[head(connection.chains) || '']?.type.toLowerCase()

  if (finalProxyType === PROXY_TYPE.Direct && connection.metadata.remoteDestination) {
    return connection.metadata.remoteDestination
  }

  return connection.metadata.destinationIP || connection.metadata.host || ''
}

// 511 Dx():域名重写链
export const getDestinationFromConnection = (connection: Connection) =>
  displayRewrittenDomain(getRawDestinationFromConnection(connection))

// 511 Tx():类型判 IPv4/IPv6/FQDN 用未重写的原始目标
export const getDestinationTypeFromConnection = (connection: Connection) => {
  const destination = String(getRawDestinationFromConnection(connection) || '')

  if (ipaddr.IPv4.isIPv4(destination)) {
    return 'IPv4'
  } else if (ipaddr.IPv6.isIPv6(destination)) {
    return 'IPv6'
  } else {
    return 'FQDN'
  }
}

// 511 fL():共享网络入站前缀 + 原始 type | network
export const getNetworkTypeFromConnection = (connection: Connection) => {
  const type = `${connection.metadata.type} | ${connection.metadata.network}`
  return connection.metadata.inboundName?.startsWith('share-')
    ? `${i18n.global.t('shareNetworkTab')} | ${type}`
    : type
}

// 511 cn():带出 metadata.proxyHops 的完整代理链
export const getConnectionChains = (connection: Connection) => {
  const chains = connection?.chains ?? []
  const proxyHops = connection?.metadata?.proxyHops
  return chains.length && proxyHops?.length
    ? [chains[0], ...proxyHops, ...chains.slice(1)]
    : chains
}

// 511 ln():链尾是站点集(路由策略)时才算命中的分流策略
export const getConnectionRoutingPolicy = (connection: Connection) => {
  const chains = connection?.chains ?? []
  const last = chains[chains.length - 1]
  return last && siteSetNames.value.has(last) ? last : undefined
}

// 511 mL():去掉末尾分流策略后的节点链(仍带 proxyHops)
export const getConnectionNodeChains = (connection: Connection) => {
  const chains = getConnectionChains(connection)
  return getConnectionRoutingPolicy(connection) ? chains.slice(0, -1) : chains
}

// 511 _L():按「代理链方向」设置排序(正向时倒过来)
export const orderConnectionChain = (names: string[]) =>
  proxyChainDirection.value === PROXY_CHAIN_DIRECTION.REVERSE ? names : [...names].reverse()

// 511 El()/vL():连接链与出站列的排序/展示字符串
export const getConnectionChainsString = (connection: Connection) =>
  orderConnectionChain(getConnectionChains(connection)).join(' → ')
export const getConnectionOutboundString = (connection: Connection) =>
  [
    getConnectionRoutingPolicy(connection),
    orderConnectionChain(getConnectionNodeChains(connection)).join(' → '),
  ]
    .filter(Boolean)
    .join(' · ')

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
