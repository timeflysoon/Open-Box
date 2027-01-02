// 「不进 FakeIP 的域名」(档案 dns.fakeIpFilter)的输入辅助。
// 条目原样写进 mihomo 的 rule 模式 fake-ip-filter,这里只做一次性的「旧写法 → rule 写法」输入辅助,
// 不是运行时转换;真正的校验以后端为准(保存时报第几行)。
//
// 为什么需要转换:OpenClash（以及 mihomo 默认的 blacklist 模式）用的是「域名列表」语法,
// mihomo 自己按 trie 解释 *、+. 、. 这些前缀;而 Open-Box 用 rule 模式（因为自动条目要同时
// 表达 fake-ip 和 real-ip 两种动作）,rule 模式只认 DOMAIN-* / GEOSITE / RULE-SET 这套写法。
// 两套语法不通用,所以粘贴过来的列表必须逐条翻成 rule 写法。
//
// 转换规则（与 mihomo 的 trie 语义对齐）:
//   DOMAIN-* / RULE-SET,x,动作   → 原样保留（含 fake-ip 动作的另列为「方向相反」）
//   x.com              → DOMAIN,x.com,real-ip                    精确
//   +.x.com            → DOMAIN-SUFFIX,x.com,real-ip             精确（+ 含自身与所有子域）
//   .x.com             → DOMAIN-WILDCARD,*.x.com,real-ip         精确（trie 把前导点当 +，不含自身）
//   *.x.com            → DOMAIN-WILDCARD,*.x.com,real-ip         范围略宽（glob 的 * 可跨点）
//   time.*.com 等      → DOMAIN-WILDCARD,原样,real-ip             范围略宽（同上）
//   geosite:x          → RULE-SET,geosite-x,real-ip              精确（用随包的 .srs 规则集）
//   rule-set:x         → RULE-SET,x,real-ip                      精确（需规则集已注册）
//   Mijia Cloud        → 丢弃                                     含空格且不是合法域名
//
// 注意第一行:已经是 rule 写法的行必须原样收下。曾经漏了这一条,用户粘贴
// 「DOMAIN-SUFFIX,ssyou.online,real-ip」时被当成「含逗号、不像域名」全判成需手动改写。
// 回归用例见 panel/scripts/fake-ip-filter-cases.mjs。

export const FAKE_IP_FILTER_MAX_LINES = 500

export interface BlacklistManualLine {
  line: number
  text: string
  // 为什么不能转换:引用外部集合 / 不是域名
  reason: 'invalid'
}

// 已经是 rule 写法的行(「类型,值,动作」三段)。
// 用户很可能粘的不是 blacklist,而是从别处抄来的 rule 行,或者把本工具上次的输出又粘回来。
// 这种行本身就是要的结果,应原样收下(action 保持用户写的 fake-ip / real-ip),
// 不能因为「含逗号、不像域名」就判成需手动改写。
export interface BlacklistRuleLine {
  line: number
  text: string
  rule: string
  // 已经是 fake-ip 动作:与「不进 FakeIP」相反,列出来让用户确认
  inverse: boolean
}

// 与后端 internal/fakeipfilter 认可的写法对齐:
//   DOMAIN / DOMAIN-SUFFIX / DOMAIN-KEYWORD / DOMAIN-REGEX / DOMAIN-WILDCARD / RULE-SET
// GEOSITE 不收(随包是 .srs,没有 geosite.dat)
const RULE_TYPES = [
  'DOMAIN',
  'DOMAIN-SUFFIX',
  'DOMAIN-KEYWORD',
  'DOMAIN-REGEX',
  'DOMAIN-WILDCARD',
  'RULE-SET',
]

export interface BlacklistWideLine {
  line: number
  text: string
  // 转换后的 rule 写法（DOMAIN-WILDCARD 的 * 会跨点）
  rule: string
}

// OutLine 是转换结果里「按原顺序」的一行。
// kind:
//   ok      精确转换
//   wide    转换了但范围略宽(DOMAIN-WILDCARD 的 * 可跨点)
//   passthru 本来就是 rule 写法,原样收下
// 三者**必须保持输入里的原始顺序**:rule 模式自上而下匹配、先命中先生效,
// 把宽规则统一挪到末尾会改变匹配结果。
export interface BlacklistOutLine {
  line: number
  text: string
  rule: string
  kind: 'ok' | 'wide' | 'passthru'
}

export interface BlacklistConvertResult {
  // 按原始顺序排列的可追加结果(ok / wide / passthru 混在一起,顺序即输入顺序)
  lines: BlacklistOutLine[]
  // 以下三个只是**分类视图**,给界面分组说明用;要追加请用 lines
  converted: string[]
  passthrough: string[]
  inverse: BlacklistRuleLine[]
  wide: BlacklistWideLine[]
  // 无法转换,只能丢弃
  manual: BlacklistManualLine[]
}

const HOST_RE = /^[a-z0-9_]([a-z0-9_.-]*[a-z0-9_])?$/

// 去掉通配前缀后的主体是否像一个域名（允许中间有 * ?）
const isDomainLike = (body: string): boolean => {
  if (!body) return false
  if (/\s/.test(body)) return false
  // 至少得有一个非通配字符
  return /[a-z0-9_]/.test(body.replace(/[*?]/g, ''))
}

export const convertBlacklist = (text: string): BlacklistConvertResult => {
  // lines 是**唯一**的可追加来源,按输入顺序 push;其余几个数组只是分类视图。
  const lines: BlacklistOutLine[] = []
  const converted: string[] = []
  const passthrough: string[] = []
  const inverse: BlacklistRuleLine[] = []
  const wide: BlacklistWideLine[] = []
  const manual: BlacklistManualLine[] = []
  const seen = new Set<string>()

  const addConverted = (rule: string, line: number, src: string): boolean => {
    if (seen.has(rule)) return false
    seen.add(rule)
    converted.push(rule)
    lines.push({ line, text: src, rule, kind: 'ok' })
    return true
  }
  const addWide = (line: number, src: string, rule: string) => {
    if (seen.has(rule)) return
    seen.add(rule)
    wide.push({ line, text: src, rule })
    lines.push({ line, text: src, rule, kind: 'wide' })
  }

  // 已经是 rule 写法的行 → 原样收下
  //   三段式「类型,值,动作」,类型是后端认可的那几种,动作是 fake-ip / real-ip。
  //   必须在下面各项之前判断:否则「DOMAIN-SUFFIX,ssyou.online,real-ip」会走到最后
  //   的 HOST_RE,因为含逗号被判成「不是合法的域名」——那是最常见的一种误判。
  const asRule = (src: string): BlacklistRuleLine | null => {
    const parts = src.split(',')
    if (parts.length < 3) return null
    const typ = parts[0].trim().toUpperCase()
    const action = parts[parts.length - 1].trim().toLowerCase()
    // 值取中间整体:DOMAIN-REGEX 的值可以合法地含逗号
    const value = parts.slice(1, -1).join(',').trim()
    if (!RULE_TYPES.includes(typ) || !value) return null
    if (action !== 'real-ip' && action !== 'fake-ip') return null
    return { line: 0, text: src, rule: `${typ},${value},${action}`, inverse: action === 'fake-ip' }
  }

  text.split(/\r?\n/).forEach((raw, index) => {
    const line = raw.trim()
    if (!line || line.startsWith('#')) return
    const lineNo = index + 1
    const lower = line.toLowerCase()

    const already = asRule(line)
    if (already) {
      if (seen.has(already.rule)) return
      seen.add(already.rule)
      if (already.inverse) {
        inverse.push({ ...already, line: lineNo })
      } else {
        passthrough.push(already.rule)
        converted.push(already.rule)
        lines.push({ line: lineNo, text: line, rule: already.rule, kind: 'passthru' })
      }
      return
    }

    // 集合引用:geosite:x → GEOSITE,x / rule-set:x → RULE-SET,x
    const ref = /^(geosite|rule-set|ruleset):(.+)$/i.exec(line)
    if (ref) {
      const kind = ref[1].toLowerCase()
      const tag = ref[2].trim()
      if (!tag) {
        manual.push({ line: lineNo, text: line, reason: 'invalid' })
        return
      }
      // geosite:x → RULE-SET,geosite-x
      //   不用 mihomo 的 GEOSITE 类型:它读的是内核自己的 geosite.dat,而 Open-Box 随包的是
      //   .srs 规则集(命名 geosite-<分类>),两套数据不通用;找不到 geosite.dat 内核会起不来。
      if (kind === 'geosite') addConverted(`RULE-SET,geosite-${tag},real-ip`, lineNo, line)
      else addConverted(`RULE-SET,${tag},real-ip`, lineNo, line)
      return
    }

    // +.x → DOMAIN-SUFFIX（精确）
    if (lower.startsWith('+.')) {
      const host = lower.slice(2)
      if (isDomainLike(host) && !/[*?]/.test(host)) {
        addConverted(`DOMAIN-SUFFIX,${host},real-ip`, lineNo, line)
      } else if (isDomainLike(host)) {
        // +.stun.*.* 这种:含通配,只能走通配规则
        addWide(lineNo, line, `DOMAIN-WILDCARD,${host},real-ip`)
      } else {
        manual.push({ line: lineNo, text: line, reason: 'invalid' })
      }
      return
    }

    // .x → DOMAIN-WILDCARD,*.x（精确:trie 里前导点等于 +，不含自身）
    if (lower.startsWith('.')) {
      const host = lower.slice(1)
      if (isDomainLike(host) && !/[*?]/.test(host)) {
        addConverted(`DOMAIN-WILDCARD,*.${host},real-ip`, lineNo, line)
      } else if (isDomainLike(host)) {
        addWide(lineNo, line, `DOMAIN-WILDCARD,*.${host},real-ip`)
      } else {
        manual.push({ line: lineNo, text: line, reason: 'invalid' })
      }
      return
    }

    // *.x / time.*.com / PDC._msDCS.*.* → DOMAIN-WILDCARD（* 会跨点，范围略宽）
    if (lower.includes('*') || lower.includes('?')) {
      if (isDomainLike(lower)) {
        addWide(lineNo, line, `DOMAIN-WILDCARD,${lower},real-ip`)
      } else {
        manual.push({ line: lineNo, text: line, reason: 'invalid' })
      }
      return
    }

    // 纯域名 → DOMAIN（精确）
    if (HOST_RE.test(lower)) {
      addConverted(`DOMAIN,${lower},real-ip`, lineNo, line)
      return
    }

    manual.push({ line: lineNo, text: line, reason: 'invalid' })
  })

  return { lines, converted, passthrough, inverse, wide, manual }
}

// 文本框内容 ↔ 档案里存的 entries(按行切开的字符串数组,注释和空行原样存)。
// 末尾的空行没有意义,存的时候去掉;中间的空行和注释保留,这样用户的排版不会被改。
export const linesToEntries = (text: string): string[] => {
  const lines = text.split(/\r?\n/).map((l) => l.replace(/\s+$/, ''))
  while (lines.length && lines[lines.length - 1] === '') lines.pop()
  return lines
}

// 真正会写进配置的条数:不含注释和空行
export const countEffectiveEntries = (entries: string[]): number =>
  entries.filter((l) => {
    const t = l.trim()
    return t !== '' && !t.startsWith('#')
  }).length

// 后端校验失败时的报错形如「dns.fakeIpFilter.entries 有错误:\n第 3 行:……」,
// 卡片里只显示「第 N 行」那几行;不是这个格式的报错原样返回。
export const extractLineErrors = (message: string): string[] => {
  const m = message.split(/\r?\n/).filter((l) => /第\s*\d+\s*行/.test(l))
  return m.length ? m : [message]
}

// ---- 逐行校验(与后端 internal/fakeipfilter 同口径)----
//
// 为什么要有它:后端只在保存时校验,用户得点一次「保存」才知道哪一行错了,
// 而错的那一行还得自己在几十上百行里找。这里在输入时就逐行判定,
// 让面板给错误的行加底色,改对了底色就消失。
//
// 判定必须**比后端宽松或相同**,不能比后端严:前端判错、后端却接受,用户会被卡住。
// 所以下面只做后端明确会拒绝的那几件事。
export type FakeIpFilterMode = 'blacklist' | 'whitelist' | 'rule'

export interface FakeIpFilterLineError {
  // 行号(从 1 起,与文本框的行号列一致)
  line: number
  text: string
  message: string
}

// 与后端 parseLine 认可的类型一致;GEOSITE 不在内(随包是 .srs,没有 geosite.dat)

const DOMAIN_RE = /^[a-z0-9_]([a-z0-9_.-]*[a-z0-9_])?$/
const MARKER_RE = /^[A-Za-z0-9_*+.-]+$/

const hasDomainChar = (s: string): boolean => /[a-z0-9_]/.test(s.replace(/[*?]/g, ''))

const checkRuleLine = (line: string): string | null => {
  const first = line.indexOf(',')
  const last = line.lastIndexOf(',')
  if (first < 0 || first === last) return '格式应为「类型,值,动作」，例如 DOMAIN-SUFFIX,example.com,real-ip'
  const typ = line.slice(0, first).trim().toUpperCase()
  const value = line.slice(first + 1, last).trim()
  const action = line.slice(last + 1).trim().toLowerCase()
  // 一行只报一个原因,顺序固定为「格式 → 类型 → 值 → 动作」:改完前一层才会看到后一层。
  if (typ === 'GEOSITE') return '不支持 GEOSITE；请改用 RULE-SET,geosite-<分类>'
  if (!RULE_TYPES.includes(typ)) return `不支持的类型 ${typ}`
  if (!value) return '值不能为空'
  if (typ === 'DOMAIN-REGEX') {
    try {
      new RegExp(value)
    } catch {
      return '正则无法编译'
    }
  } else if (typ === 'RULE-SET') {
    if (!/^[A-Za-z0-9._!@-]+$/.test(value)) return '规则集名只能含字母、数字和 ._!@-'
  } else if (typ === 'DOMAIN-WILDCARD') {
    if (!hasDomainChar(value)) return '至少要有一个字母或数字'
  } else if (typ === 'DOMAIN-KEYWORD') {
    if (/[,\s]/.test(value)) return '关键字不能含逗号或空白'
  } else if (!DOMAIN_RE.test(value.toLowerCase())) {
    return `域名 ${value} 不合法`
  }
  if (action !== 'real-ip' && action !== 'fake-ip') return '动作只能是 real-ip 或 fake-ip'
  return null
}

const checkMarkerLine = (line: string): string | null => {
  if (line.includes(',')) return '这一行像是「类型,值,动作」的规则写法；当前是域名名单模式，改成「规则模式」才能写动作'
  // 空格一律不收(与后端同口径):「Mijia Cloud」不是域名,应写成 Mijia.Cloud。
  if (/\s/.test(line)) return '域名中不能含空格，请用 . 连接（如 Mijia Cloud 应写成 Mijia.Cloud）'
  if (!MARKER_RE.test(line)) return '域名只能含字母、数字、_ - . 和通配符 * +'
  // 裸 * 在集合模式放行(与后端 parseDomainMarkers 同口径):内核域名树里 * 只占一个标签,
  // 只命中不带点的单标签主机名(nas / router / localhost),正是官方名单那一行的用途。
  // rule 模式的 DOMAIN-WILDCARD,* 是 glob、可跨点,那边继续拒绝。`*.*` / `+.*` 仍拒。
  if (line !== '*' && !hasDomainChar(line)) return '至少要有一个字母或数字'
  return null
}

// checkFakeIpFilterLines 逐行校验,返回有问题的行(空行与 # 注释不算)。
export const checkFakeIpFilterLines = (text: string, mode: FakeIpFilterMode): FakeIpFilterLineError[] => {
  const out: FakeIpFilterLineError[] = []
  text.split(/\r?\n/).forEach((raw, i) => {
    const line = raw.trim()
    if (!line || line.startsWith('#')) return
    // 行内字节上限与后端一致
    if (new TextEncoder().encode(raw).length > 256) {
      out.push({ line: i + 1, text: raw, message: '单行最多 256 字节' })
      return
    }
    const msg = mode === 'rule' ? checkRuleLine(line) : checkMarkerLine(line)
    if (msg) out.push({ line: i + 1, text: raw, message: msg })
  })
  return out
}

// ---- 宽规则行标记 ----
//
// 「范围略宽」指的是 DOMAIN-WILDCARD 里含 `*` 的行:rule 模式的 * 可跨点,
// 比 Clash 的 *.x(只盖一级)宽。这类行值得在文本框里用另一种颜色标出来,
// 让用户一眼看到哪些不是精确规则——但**绝不改变它们在文本里的位置**:
// rule 自上而下先命中先生效,顺序一动结果就变。
//
// 颜色沿用系统语义色 --color-info(转换弹窗里「范围略宽」那段用的就是 text-info)。
const WIDE_TYPES = ['DOMAIN-WILDCARD']

// wideLineSet 返回需要标色的行号集合(1 起)。
export const wideLineSet = (text: string, mode: FakeIpFilterMode): Set<number> => {
  const out = new Set<number>()
  if (mode !== 'rule') return out
  text.split(/\r?\n/).forEach((raw, i) => {
    const line = raw.trim()
    if (!line || line.startsWith('#')) return
    const first = line.indexOf(',')
    const last = line.lastIndexOf(',')
    if (first < 0 || first === last) return
    const typ = line.slice(0, first).trim().toUpperCase()
    const value = line.slice(first + 1, last).trim()
    if (WIDE_TYPES.includes(typ) && value.includes('*')) out.add(i + 1)
  })
  return out
}

// ---- 去重:相同行只保留第一次出现 ----
//
// 为什么必须去重:同一个域名/同一条规则写两遍,后一条永远匹配不到(先命中先生效),
// 除了把行数撑大一倍没有任何意义;而「从 blacklist 转换」重复点几次就会把整份
// 名单再追加一遍(140 → 280 → 420),这在实际使用里非常容易发生。
//
// 口径(不看语法,所有重复行都去):
//   - 两行去掉首尾空白、忽略大小写后文字相同,就是重复行(含 # 开头的注释行,同样去重)
//     忽略大小写不是语法判断,是内核本来就这么看:mihomo 的 DOMAIN / DOMAIN-SUFFIX /
//     DOMAIN-WILDCARD / DOMAIN-KEYWORD 和黑白名单的域名树,规则值与被查域名都会先转小写,
//     `*.LAN` 与 `*.lan` 对内核是同一条;留着后一条只会成为看不出来的重复
//   - **保留第一次出现的位置**,删除后面的一条或多条重复行 —— 这样顺序永远不变
//   - 只有空行不参与去重(它没有内容,只是分隔),原样保留
export interface DedupeResult {
  lines: string[]
  // 被删掉的行数
  removed: number
}

export const dedupeLines = (text: string): DedupeResult => {
  const out: string[] = []
  const seen = new Set<string>()
  let removed = 0
  text.split(/\r?\n/).forEach((raw) => {
    const line = raw.replace(/\s+$/, '')
    const trimmed = line.trim()
    // 空行只是分隔,不参与去重
    if (!trimmed) {
      out.push(line)
      return
    }
    // 注释行、域名、规则行一视同仁;忽略大小写(与内核一致)
    const key = trimmed.toLowerCase()
    if (seen.has(key)) {
      removed++
      return
    }
    seen.add(key)
    out.push(line)
  })
  return { lines: out, removed }
}
