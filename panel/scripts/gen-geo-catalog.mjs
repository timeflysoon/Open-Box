// 重新生成 src/constant/geo-catalog.ts(geosite/geoip 的可选值目录)。
//
//   node scripts/gen-geo-catalog.mjs
//
// 两份数据拼起来:
//   1. **可选值名单** —— 从 MetaCubeX/meta-rules-dat 的 geo/ 目录树取(与随包规则库
//      GEODATA_REF 同一个仓库/快照,见 backend/packaging/versions.env)。默认固定到
//      526 最终基线 0683769f…;设了 GEO_CATALOG_VERSION 可换提交号。设了
//      GEO_SOURCE_DIR 时改从本地解包出来的 geo/ 或源码目录(geoip/、geosite/)读,
//      不联网,适合离线复跑/校验。
//   2. **中文/英文/繁体说明** —— 优先沿用现有 geo-catalog.ts 里已有的那份(它来自
//      Wan.Family.OS 的 vpn_geo_category_notes,1500+ 条 AI 生成后校对过的分类说明);
//      设了 GEO_NOTES_JSON 环境变量时改从那个文件读,格式是
//      [{ kind, name, note: { 'zh-CN', 'zh-TW', 'en-US' } }, ...]。
//      从那边导出的 SQL:
//        select json_agg(json_build_object('kind',kind,'name',name,'note',note_i18n))
//        from vpn_geo_category_notes;
//   geoip 在 sing-box 侧只有国家代码,说明用国名(同样沿用现有文件里的)。
//
// 输出同时带上 GEO_CATALOG_VERSION(与 526 dist 的模块导出一致),命名与排序跟
// MetaCubeX 快照目录一致,避免“下拉框能选但部署时拉不到”或“规则库有但选不到”。
import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const here = path.dirname(fileURLToPath(import.meta.url))
const target = path.resolve(here, '../src/constant/geo-catalog.ts')

const DEFAULT_GEO_CATALOG_VERSION = '0683769f25b4b938e7242632837e846df546de38'
const version = process.env.GEO_CATALOG_VERSION || DEFAULT_GEO_CATALOG_VERSION
if (!/^[0-9a-f]{40}$/.test(version))
  throw new Error(`GEO_CATALOG_VERSION 必须是 40 位小写提交号:${version}`)
const marker = '// 与随包 Geo 规则库快照（MetaCubeX/meta-rules-dat）一致的版本号。'

const fromLocal = (dir) => {
  const base = fs.existsSync(path.join(dir, 'geo')) ? path.join(dir, 'geo') : dir
  const names = (kind) => {
    const p = path.join(base, kind)
    if (!fs.existsSync(p)) throw new Error(`本地 Geo 源码缺少 ${p}`)
    return fs
      .readdirSync(p)
      .filter((n) => n.endsWith('.json'))
      .map((n) => n.slice(0, -'.json'.length))
      .sort()
  }
  return [names('geosite'), names('geoip')]
}

const fromGitHub = async () => {
  const api = 'https://api.github.com/repos/MetaCubeX/meta-rules-dat'
  const headers = {
    'User-Agent': 'Open-Box-gen-geo-catalog',
    Accept: 'application/vnd.github+json',
  }
  const get = async (url) => {
    const res = await fetch(url, { headers })
    if (!res.ok) throw new Error(`MetaCubeX/meta-rules-dat: HTTP ${res.status} (${url})`)
    return res.json()
  }
  const root = await get(`${api}/git/trees/${version}`)
  const geo = (root.tree || []).find((t) => t.path === 'geo' && t.type === 'tree')
  if (!geo) throw new Error(`MetaCubeX/meta-rules-dat@${version} 没有 geo/ 目录`)
  const tree = await get(`${api}/git/trees/${geo.sha}?recursive=1`)
  if (tree.truncated)
    throw new Error('MetaCubeX/meta-rules-dat geo/ 目录被截断了,得换分页方式再抓一次')
  const names = (kind) =>
    tree.tree
      .filter((t) => t.type === 'blob' && t.path.startsWith(`${kind}/`) && t.path.endsWith('.json'))
      .map((t) => t.path.slice(kind.length + 1, -'.json'.length))
      .sort()
  return [names('geosite'), names('geoip')]
}

// 现有文件里的说明:[名称, 简体, 英文, 繁体?]
const readExisting = () => {
  const notes = { geosite: new Map(), geoip: new Map() }
  if (!fs.existsSync(target)) return notes
  const text = fs.readFileSync(target, 'utf8')
  let kind = null
  for (const line of text.split('\n')) {
    if (line.includes('GEOSITE_CATEGORIES')) kind = 'geosite'
    else if (line.includes('GEOIP_CATEGORIES')) kind = 'geoip'
    const m = kind && /^\s*\[(.+)\],\s*$/.exec(line)
    if (!m) continue
    const cells = m[1].split("','").map((c) => c.replace(/^'|'$/g, '').replace(/\\'/g, "'"))
    // 只登记真有文字的:没说明的条目要能在下面被数出来
    if (cells.length > 1) {
      notes[kind].set(cells[0], {
        'zh-CN': cells[1] || '',
        'en-US': cells[2] || '',
        'zh-TW': cells[3] || '',
      })
    }
  }
  return notes
}

const fromJson = () => {
  const file = process.env.GEO_NOTES_JSON
  if (!file) return null
  const rows = JSON.parse(fs.readFileSync(file, 'utf8'))
  const notes = { geosite: new Map(), geoip: new Map() }
  for (const r of rows) notes[r.kind]?.set(r.name, r.note || {})
  return notes
}

const esc = (s) =>
  String(s || '')
    .replace(/\\/g, '\\\\')
    .replace(/'/g, "\\'")
const row = (name, note) => {
  const zh = note?.['zh-CN'] || ''
  const tw = note?.['zh-TW'] || ''
  const en = note?.['en-US'] || ''
  const cells = [name, zh, en]
  if (tw) cells.push(tw)
  while (cells.length > 1 && cells[cells.length - 1] === '') cells.pop()
  return `  [${cells.map((c) => `'${esc(c)}'`).join(',')}],`
}

const [site, ip] = process.env.GEO_SOURCE_DIR
  ? fromLocal(path.resolve(process.env.GEO_SOURCE_DIR))
  : await fromGitHub()
const existing = readExisting()
const extra = fromJson()
const noteFor = (kind, name) => extra?.[kind].get(name) || existing[kind].get(name)

const old = fs.existsSync(target) ? fs.readFileSync(target, 'utf8') : ''
const at = old.indexOf(marker)
const header = at >= 0 ? old.slice(0, at) : old.split('export type GeoCategoryRow')[0]
const headerText = header.trimEnd()

fs.writeFileSync(
  target,
  `${headerText}\n${marker}\nexport const GEO_CATALOG_VERSION = '${version}'

export type GeoCategoryRow = readonly [string, string?, string?, string?]

export const GEOSITE_CATEGORIES: readonly GeoCategoryRow[] = [
${site.map((n) => row(n, noteFor('geosite', n))).join('\n')}
]

export const GEOIP_CATEGORIES: readonly GeoCategoryRow[] = [
${ip.map((n) => row(n, noteFor('geoip', n))).join('\n')}
]
`,
)
const missing = site.filter((n) => !noteFor('geosite', n)).length
console.log(
  `geo ${version.slice(0, 12)}  geosite ${site.length}(缺说明 ${missing})  geoip ${ip.length}  ->  ${path.relative(process.cwd(), target)}`,
)
