// 地区组的 DNS 上游:常量、规整和校验对齐上游 v0.1.511 的 ShareRegionDnsList / 后端校验。
// 支持 UDP / TCP / DoT(tls):DoT 可填域名、IP 或 tls:// 地址;用域名解析时还要填 bootstrap DNS。
import type { OpenboxShareDnsBootstrap, OpenboxShareGroupDns, OpenboxShareDnsUpstream } from '@/api/clientApp'

// 记号 wan = 手机此刻所在网络的系统 DNS:固定 UDP 53
export const WAN_UPSTREAM = 'wan'
export const DEFAULT_DNS_PORT = 53
export const DEFAULT_DOT_PORT = 853
// 每一侧最多几个备用上游(和主上游一起并发竞速)
export const MAX_DNS_EXTRAS = 3

export type ShareDnsProtocol = 'udp' | 'tcp' | 'tls'

const IPV4_RE = /^(?:(?:25[0-5]|2[0-4]\d|1\d\d|[1-9]?\d)\.){3}(?:25[0-5]|2[0-4]\d|1\d\d|[1-9]?\d)$/
const IPV6_RE = /^[0-9a-f:]+$/i
const DOT_HOST_RE = /^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)*$/i

export const isDnsIp = (value: string) => {
  const host = String(value ?? '').trim()
  if (!host) return false
  if (IPV4_RE.test(host)) return host !== '0.0.0.0'
  if (!host.includes(':')) return false
  return IPV6_RE.test(host) && host !== '::' && host.split('::').length <= 2 && host.split(':').length <= 8
}

export const isDnsPort = (value: unknown) =>
  typeof value === 'number' && Number.isInteger(value) && value >= 1 && value <= 65535

export const isDnsProtocol = (value: unknown): value is ShareDnsProtocol =>
  value === 'udp' || value === 'tcp' || value === 'tls'

export const defaultDnsPort = (protocol: string) => (protocol === 'tls' ? DEFAULT_DOT_PORT : DEFAULT_DNS_PORT)

// 主机部分:IPv6 去掉方括号,其余 trim
export const hostPart = (value: string) => {
  const v = String(value ?? '').trim()
  if (v.startsWith('[') && v.endsWith(']')) return v.slice(1, -1)
  return v
}

// DoT 主机名或 IP(不含 scheme)
export const isDotHost = (value: string) => {
  const host = hostPart(value)
  if (!host || host.length > 253) return false
  if (isDnsIp(host)) return true
  return DOT_HOST_RE.test(host)
}

export interface ParsedDoTAddress {
  server: string
  port: number
}

// 解析 tls://host[:port];未写端口时用 fallbackPort。不合法返回 null。
export const parseDoTAddress = (value: unknown, fallbackPort = DEFAULT_DOT_PORT): ParsedDoTAddress | null => {
  const raw = String(value ?? '').trim()
  if (!/^tls:\/\//i.test(raw)) return null
  let u: URL
  try {
    u = new URL(raw)
  } catch {
    return null
  }
  if (u.protocol !== 'tls:' || u.username || u.password) return null
  if (u.pathname && u.pathname !== '') return null
  if (u.search || u.hash) return null
  let host = u.hostname
  if (host.startsWith('[') && host.endsWith(']')) host = host.slice(1, -1)
  if (!host) return null
  if (isDnsIp(host)) host = host.toLowerCase()
  else if (!isDotHost(host)) return null
  else host = host.toLowerCase()
  let port = fallbackPort
  if (u.port) {
    const p = Number(u.port)
    if (!isDnsPort(p)) return null
    port = p
  }
  if (!isDnsPort(port)) port = DEFAULT_DOT_PORT
  return { server: host, port }
}

export const normalizeBootstrap = (raw: unknown): OpenboxShareDnsBootstrap => {
  const r = raw && typeof raw === 'object' ? (raw as Record<string, unknown>) : {}
  return {
    server: typeof r.server === 'string' ? r.server : '',
    protocol: typeof r.protocol === 'string' ? r.protocol : 'udp',
    port: typeof r.port === 'number' ? r.port : DEFAULT_DNS_PORT,
  }
}

export interface NormalizedDnsUpstream {
  server: string
  protocol: ShareDnsProtocol
  port: number
  bootstrap: OpenboxShareDnsBootstrap
}

// 把一行输入规整成保存/校验用的形状(对齐 511 kRemotePoolV9jv8)
export const normalizeDnsUpstream = (u: {
  wan?: boolean
  server?: unknown
  protocol?: unknown
  port?: unknown
  bootstrap?: unknown
}, side: 'direct' | 'proxy'): NormalizedDnsUpstream => {
  if (u.wan) {
    return {
      server: WAN_UPSTREAM,
      protocol: 'udp',
      port: DEFAULT_DNS_PORT,
      bootstrap: normalizeBootstrap(u.bootstrap),
    }
  }
  const trimmed = typeof u.server === 'string' ? u.server.trim() : ''
  const protocol: ShareDnsProtocol = isDnsProtocol(u.protocol)
    ? u.protocol
    : !u.protocol && /^tls:\/\//i.test(trimmed)
      ? 'tls'
      : side === 'proxy'
        ? 'tcp'
        : 'udp'
  let port = isDnsPort(u.port) ? (u.port as number) : defaultDnsPort(protocol)
  let server = trimmed
  if (protocol === 'tls' && /^tls:\/\//i.test(trimmed)) {
    const parsed = parseDoTAddress(trimmed, port)
    if (parsed) {
      server = parsed.server
      port = parsed.port
    }
  }
  return { server, protocol, port, bootstrap: normalizeBootstrap(u.bootstrap) }
}

// 协议为 DoT 且地址是域名(不是 IP / 系统 DNS)时需要用 bootstrap DNS 解析
export const needsBootstrap = (entry: Pick<NormalizedDnsUpstream, 'protocol' | 'server' | 'port'>) => {
  if (entry.protocol !== 'tls') return false
  const raw = String(entry.server ?? '').trim()
  if (!raw || raw === WAN_UPSTREAM) return false
  let host = raw
  if (/^tls:\/\//i.test(raw)) {
    const parsed = parseDoTAddress(raw, entry.port)
    if (!parsed) return false
    host = parsed.server
  }
  host = hostPart(host)
  return !!host && host !== WAN_UPSTREAM && isDotHost(host) && !isDnsIp(host)
}

// 校验一条上游,返回 i18n 错误键或空串(对齐 511 mPrivatePoolMgr339ss)
export const dnsUpstreamError = (u: {
  wan?: boolean
  server?: unknown
  protocol?: unknown
  port?: unknown
  bootstrap?: unknown
}, side: 'direct' | 'proxy'): string => {
  if (u.wan) return ''
  const e = normalizeDnsUpstream(u, side)
  if (e.protocol === 'tls') {
    const rawServer = typeof u.server === 'string' ? u.server : ''
    const parsedScheme = parseDoTAddress(rawServer, e.port)
    const ok = parsedScheme !== null || (e.server !== WAN_UPSTREAM && isDotHost(hostPart(e.server)))
    if (!ok) return 'dnsUpstreamInvalidDotHost'
  } else if (!isDnsIp(e.server)) {
    return 'dnsUpstreamInvalid'
  }
  if (!isDnsPort(e.port)) return 'dnsUpstreamInvalidPort'
  if (needsBootstrap(e) && e.bootstrap.server !== WAN_UPSTREAM) {
    if (!e.bootstrap.server.trim()) return 'subscriptionNodeDnsNeedBootstrap'
    if (!isDnsIp(e.bootstrap.server)) return 'subscriptionNodeDnsInvalidBootstrap'
    if (!isDnsPort(e.bootstrap.port)) return 'dnsUpstreamInvalidPort'
  }
  return ''
}

// 一条上游保存成档案里的形状;需要 bootstrap 且不是系统 DNS 时才带上
export const dnsUpstreamOut = (e: NormalizedDnsUpstream) => {
  if (e.server === WAN_UPSTREAM) return { server: WAN_UPSTREAM, protocol: 'udp', port: DEFAULT_DNS_PORT }
  const out: OpenboxShareDnsUpstream = { server: e.server, protocol: e.protocol, port: e.port }
  if (needsBootstrap(e) && e.bootstrap.server !== WAN_UPSTREAM) {
    out.bootstrap = { ...e.bootstrap }
  }
  return out
}

// 两个地区的默认(服务端 regionDnsDefaults):含中国大陆——直连系统 DNS、代理 TCP 1.1.1.1;
// 不含——两侧都是系统 DNS
export const regionDnsDefaults = (region: 'cn' | 'intl'): OpenboxShareGroupDns => ({
  direct: WAN_UPSTREAM,
  directProtocol: 'udp',
  directPort: DEFAULT_DNS_PORT,
  directExtras: [],
  proxy: region === 'intl' ? WAN_UPSTREAM : '1.1.1.1',
  proxyProtocol: region === 'intl' ? 'udp' : 'tcp',
  proxyPort: DEFAULT_DNS_PORT,
  proxyExtras: [],
})
