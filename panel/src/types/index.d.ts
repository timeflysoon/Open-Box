export type Config = {
  port: number
  'socks-port': number
  'redir-port': number
  'tproxy-port': number
  'mixed-port': number
  'allow-lan': boolean
  'bind-address': string
  mode: string
  'mode-list': string[]
  modes: string[]
  'log-level': string
  ipv6: boolean
  tun: {
    enable: boolean
  }
}

export type History = {
  time: string
  delay: number
  node?: string
  reason?: string
  url?: string
  expected?: string
  src?: string
}[]

export type Proxy = {
  name: string
  type: string
  history: History
  extra: Record<
    string,
    {
      alive: boolean
      history: History
    }
  >
  all?: string[]
  // 负载均衡组:内核按成员给出的当前活跃连接数(对齐上游 v0.1.388)
  loadBalance?: { name: string; active: number }[]
  udp: boolean
  xudp?: boolean
  now: string
  fixed?: string
  icon: string
  // Open-Box:站点集 / 节点组自己设的图标缩放(像素偏移),画图标时加到尺寸上
  iconScale?: number
  hidden?: boolean
  testUrl?: string
  'dialer-proxy'?: string
  'provider-name'?: string
}

export type SubscriptionInfo = {
  Download?: number
  Upload?: number
  Total?: number
  Expire?: number
}

export type ProxyProvider = {
  subscriptionInfo?: SubscriptionInfo
  name: string
  proxies: Proxy[]
  testUrl: string
  updatedAt: string
  vehicleType: string
}

export type Rule = {
  type: string
  payload: string
  proxy: string
  size: number
  uuid: string
  // sing-box-reFind
  disabled?: boolean
  // mihomo
  index: number
  extra?: {
    disabled: false
    hitAt: string
    hitCount: number
    missAt: string
    missCount: number
  }
}

export type RuleProvider = {
  behavior: string
  format: string
  name: string
  ruleCount: number
  type: string
  updatedAt: string
  url?: string
  vehicleType: string
}

export type ConnectionRawMessage = {
  id: string
  download: number
  upload: number
  chains: string[]
  rule: string
  rulePayload: string
  start: string
  metadata: {
    destinationGeoIP: string
    destinationIP: string
    destinationIPASN: string
    destinationPort: string
    dnsMode: string
    dscp: number
    host: string
    inboundIP: string
    inboundName: string
    inboundPort: string
    inboundUser: string
    network: string
    process: string
    processPath: string
    remoteDestination: string
    sniffHost: string
    sourceGeoIP: string
    sourceIP: string
    sourceIPASN: string
    sourcePort: string
    specialProxy: string
    specialRules: string
    type: string
    uid: number
    smartBlock: string
    // mihomo / 511 连接元数据的可选字段:链式上游跳数、FakeIP、内核自身发起的连接
    fakeIP?: string
    proxyHops?: string[]
    origin?: string
  }
}

export type Connection = ConnectionRawMessage & {
  downloadSpeed: number
  uploadSpeed: number
}

export type Log = {
  type: string
  payload: string
  // 节点探测产生的日志,后端会带上这个标记
  probe?: boolean
  // 这条日志对应连接经过的出站链(内核带上时才有)
  chains?: string[]
  // 发起连接的终端 IP(内核带上时才有)
  sourceIP?: string
}

// rawPayload 是后端原文(下载日志用),payload 是把 IP 换成终端名称之后的文本
export type LogWithSeq = Log & { seq: number; time: string; rawPayload: string }

export type DNSQuery = {
  AD: boolean
  CD: boolean
  RA: boolean
  RD: boolean
  TC: boolean
  status: number
  Question: {
    Name: string
    Qtype: number
    Qclass: number
  }[]
  Answer?: {
    TTL: number
    data: string
    name: string
    type: number
  }[]
}

export type SourceIPLabel = {
  key: string
  label: string
  id: string
}

// smart core
export interface NodeRank {
  Name: string
  Rank: string
  Weight: number
}
