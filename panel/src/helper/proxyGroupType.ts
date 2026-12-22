// 组类型短名(对齐 511 ProxyPreview 的组类型映射):手动选择 / 自动优选 / 负载均衡 / 故障转移
const GROUP_TYPE_SHORT: Record<string, string> = {
  selector: 'groupType_selector_short',
  select: 'groupType_selector_short',
  urltest: 'groupType_urltest_short',
  loadbalance: 'groupType_loadbalance_short',
  fallback: 'groupType_failover_short',
  failover: 'groupType_failover_short',
}

export const groupTypeLabelKey = (type: string | null | undefined, failover = false): string | null => {
  if (failover) return 'groupType_failover_short'
  const key = String(type || '')
    .trim()
    .toLowerCase()
    .replace(/[\s_-]+/g, '')
  return GROUP_TYPE_SHORT[key] ?? null
}
