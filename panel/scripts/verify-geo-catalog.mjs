// Geo 分类目录的静态门禁：版本、数量、排序、三语说明与 526 最终基线一致。
//   node scripts/verify-geo-catalog.mjs
import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const here = path.dirname(fileURLToPath(import.meta.url))
const root = path.resolve(here, '../..')
const source = fs.readFileSync(path.resolve(here, '../src/constant/geo-catalog.ts'), 'utf8')
const pin = fs.readFileSync(path.resolve(root, 'backend/packaging/versions.env'), 'utf8')
const workflow = fs.readFileSync(
  path.resolve(root, '.github/workflows/release-backend.yml'),
  'utf8',
)

const fail = (msg) => {
  console.error(`verify-geo-catalog: ${msg}`)
  process.exit(1)
}

const version = /export const GEO_CATALOG_VERSION = '([0-9a-f]{40})'/.exec(source)?.[1]
if (!version) fail('缺少 GEO_CATALOG_VERSION')
const expected = /^GEODATA_PIN_REF="([0-9a-f]{40})"$/m.exec(pin)?.[1]
if (!expected) fail('versions.env 缺少 GEODATA_PIN_REF')
if (version !== expected) fail(`目录版本 ${version} 与 GEODATA_PIN_REF ${expected} 不一致`)
if (!/^\s*GEODATA_SOURCE: pinned$/m.test(workflow)) fail('发布工作流未固定 GEODATA_SOURCE: pinned')

const parse = (name) => {
  const start = source.indexOf(`export const ${name}: readonly GeoCategoryRow[] = [`)
  if (start < 0) fail(`缺少 ${name}`)
  const bodyStart = source.indexOf('\n', start) + 1
  const end = source.indexOf('\n]', bodyStart)
  if (end < 0) fail(`${name} 未闭合`)
  const rows = []
  for (const line of source.slice(bodyStart, end).split('\n')) {
    if (!line.trim()) continue
    const m = /^\s*\[(.*)\],\s*$/.exec(line)
    if (!m) fail(`${name} 行格式无效:${line.slice(0, 80)}`)
    const cells = [...m[1].matchAll(/'((?:\\.|[^'\\])*)'/g)].map((x) =>
      x[1].replace(/\\'/g, "'").replace(/\\\\/g, '\\'),
    )
    rows.push(cells)
  }
  return rows
}

const site = parse('GEOSITE_CATEGORIES')
const ip = parse('GEOIP_CATEGORIES')
if (site.length !== 2041) fail(`GEOSITE_CATEGORIES 数量 ${site.length}，应为 526 最终基线 2041`)
if (ip.length !== 261) fail(`GEOIP_CATEGORIES 数量 ${ip.length}，应为 526 最终基线 261`)

const checkRows = (kind, rows) => {
  const names = rows.map((r) => r[0])
  if (new Set(names).size !== names.length) fail(`${kind} 名称重复`)
  if (JSON.stringify(names) !== JSON.stringify([...names].sort())) fail(`${kind} 名称未排序`)
  for (const row of rows) {
    if (!row[0]) fail(`${kind} 行缺少名称`)
    if (row.length === 1 && row[0].includes('@')) continue
    if (row.length !== 4) fail(`${kind} 行缺少三语列:${row[0]}`)
    if (row.slice(1).some((c) => !c)) fail(`${kind} 行有空白三语说明:${row[0]}`)
  }
}
checkRows('GEOSITE_CATEGORIES', site)
// 467 条 @ 变体只写名称，由 helper/geoCatalog.ts 用基础名 + 属性文案组合。
const siteBare = site.filter((r) => r.length === 1).length
if (siteBare !== 467) fail(`GeoSite 纯名称条目 ${siteBare}，应为 526 的 467`)
const names = new Set(site.map((r) => r[0]))
for (const n of [
  'category-telemetry',
  'category-telemetry@telemetry',
  'category-ads-and-telemetry',
  'hypergryph@!cn',
])
  if (!names.has(n)) fail(`缺少 526 分类 ${n}`)
for (const n of ['github@ads', 'github-copilot@ads', 'whatsapp@ads'])
  if (names.has(n)) fail(`526 已移除分类仍存在 ${n}`)
const ipNames = new Set(ip.map((r) => r[0]))
if (!ipNames.has('cn-without-bgp')) fail('缺少 526 GeoIP 分类 cn-without-bgp')

const locales = ['zh.ts', 'zh-tw.ts', 'en.ts']
for (const f of locales) {
  const text = fs.readFileSync(path.resolve(here, '../src/i18n', f), 'utf8')
  for (const key of [
    'geoCategoryAttrAds',
    'geoCategoryAttrTelemetry',
    'geoCategoryAttrCn',
    'geoCategoryAttrNotCn',
  ])
    if (!text.includes(`${key}:`)) fail(`${f} 缺少 ${key}`)
}
console.log(`geo-catalog ok: ${version} geosite=${site.length} geoip=${ip.length} bare=${siteBare}`)
