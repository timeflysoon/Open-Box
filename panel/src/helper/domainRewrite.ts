// 概览流量/DNS 页里「查询域名 → 实际 DNS 重写后的域名」显示(对齐上游 v0.1.511 的域名改写链)。
// 档案 dns.rewrite 更新后由 api/openbox.ts 的 fetchProfile / saveProfileWithResult 喂进来。
type RewriteRule = {
  enabled?: boolean
  source?: string
  domain?: string
  addresses?: string[]
}
type RewriteConfig = { enabled?: boolean; rules?: RewriteRule[] }

const LABEL = /^(?!-)[a-z0-9_-]{1,63}(?<!-)$/i
const WILDCARD = (s: string) => s.startsWith('*.')
const stripWildcard = (s: string) => s.slice(2)

const normalizeDomain = (raw: unknown, allowWildcard = false): string => {
  let s = String(raw ?? '').trim().toLowerCase().replace(/\.+$/, '')
  let wildcard = false
  if (allowWildcard && s.startsWith('*.')) {
    wildcard = true
    s = s.slice(2)
  }
  if (!s || s.length > 253 || s.includes('*') || !s.split('.').every((part) => LABEL.test(part))) return ''
  return wildcard ? `*.${s}` : s
}

const matchRule = (rules: RewriteRule[], query: string): RewriteRule | null => {
  let best: RewriteRule | null = null
  for (const rule of rules) {
    if (rule.enabled === false) continue
    const source = normalizeDomain(rule.source)
    if (!source) continue
    if (!WILDCARD(source)) {
      if (source === query) return rule
      continue
    }
    const suffix = stripWildcard(source)
    if (query.length > suffix.length + 1 && query.endsWith(`.${suffix}`)) {
      if (!best || suffix.length > stripWildcard(normalizeDomain(best.source)).length) best = rule
    }
  }
  return best
}

const rewriteDomain = (rule: RewriteRule, query: string): string => {
  const n = normalizeDomain(rule.domain)
  if (!n) return ''
  if (!WILDCARD(rule.domain || '')) return n
  const normalizedQuery = normalizeDomain(query)
  const suffix = WILDCARD(rule.source || '') ? stripWildcard(rule.source || '') : ''
  if (!suffix || !normalizedQuery.endsWith(`.${suffix}`)) return ''
  return normalizeDomain(query.slice(0, -suffix.length) + stripWildcard(n))
}

const rewriteChains = (host: string, config: RewriteConfig | undefined): string[][] => {
  if (!config || config.enabled === false) return []
  const rules = config.rules || []
  let current = normalizeDomain(host)
  const seen = new Set([current])
  const chains: string[][] = []
  for (let i = 0; current && i < 8; i++) {
    const rule = matchRule(rules, current)
    if (!rule) break
    const next = rule.domain ? rewriteDomain(rule, current) : ''
    const targets = next ? [next] : rule.domain ? [] : rule.addresses || []
    if (!targets.length) break
    chains.push(targets)
    if (!next || seen.has(next)) break
    seen.add(next)
    current = next
  }
  return chains
}

const withPort = (host: string, port?: string) => (port ? `${host.includes(':') ? `[${host}]` : host}:${port}` : host)

const formatHost = (raw: string, config: RewriteConfig | undefined): string => {
  const value = String(raw || '')
  const m = value.match(/^([a-z][a-z0-9+.-]*:\/\/)([^/?#]*)([\s\S]*)$/i)
  const authority = m ? m[2] : value
  const at = authority.lastIndexOf('@')
  const userinfo = at < 0 ? '' : authority.slice(0, at + 1)
  const hostPort = authority.slice(at + 1).match(/^([^:[\]\s/?#]+)(?::(\d+))?$/)
  if (!hostPort) return value
  const host = hostPort[1]
  const port = hostPort[2]
  const chains = rewriteChains(host, config)
  if (!chains.length) return value
  const build = (target: string) => `${m ? m[1] : ''}${userinfo}${withPort(target, port)}${m ? m[3] : ''}`
  return [value, ...chains.map((targets) => targets.map(build).join(', '))].join(' → ')
}

let active: RewriteConfig | undefined
let cache = new Map<string, string>()

export const setDnsRewriteRules = (rewrite: RewriteConfig | undefined | null): void => {
  const next = rewrite ? (JSON.parse(JSON.stringify(rewrite)) as RewriteConfig) : undefined
  if (next?.rules) {
    next.rules = next.rules.map((rule) => ({
      ...rule,
      source: normalizeDomain(rule.source, true),
      domain: normalizeDomain(rule.domain, true),
    }))
  }
  if (JSON.stringify(next) !== JSON.stringify(active)) {
    cache.clear()
    active = next
  }
}

export const displayRewrittenDomain = (raw: string): string => {
  const key = String(raw || '')
  const hit = cache.get(key)
  if (hit !== undefined) return hit
  const value = formatHost(key, active)
  if (cache.size >= 1000) cache.clear()
  cache.set(key, value)
  return value
}
