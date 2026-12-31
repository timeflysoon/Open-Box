// 第三方图标库(igoutu = icons8 中文站、iconify)的搜索 / 下载 / 本地图标管理。
// 与上游 v0.1.509 的 /api/openbox/icons/* 一一对应,响应形状见 backend/internal/api/icons。
//
// 只有「下载」会落到本地(后端存成 dataUrl);搜索结果随时会变,不该被缓存。
import { i18n } from '@/i18n'
import { fetchServerApi } from '@/store/auth'

// 本地图标的值前缀。和国旗(HK)、地球(globe:asia)、公司(brand:google)同一层
export const CUSTOM_PREFIX = 'custom:'

export type CustomIcon = {
  id: string
  code: string
  source: 'igoutu' | 'iconify' | string
  sourceId: string
  name: string
  enName: string
  keywords: string[]
  platform: string
  mime: string
  dataUrl: string
  updatedAt: number
  inUse: boolean
  refCount: number
  refs: string[]
}

// 在线搜索结果。igoutu / iconify 两个库的字段略有不同,共用的放前面
export type OnlineIcon = {
  category?: string
  code: string
  customId: string
  downloaded: boolean
  id: string
  isColor?: boolean
  name: string
  platform?: string
  previewUrl: string
  // igoutu
  commonName?: string
  // iconify
  collectionName?: string
  iconName?: string
  prefix?: string
}

export type SearchResult = {
  query: string
  total: number
  items: OnlineIcon[]
}

const errorMessage = async (response: Response, fallback: string) => {
  try {
    const body = (await response.json()) as { error?: string; message?: string }
    const text = (body?.error || body?.message || '').trim()
    return text || fallback
  } catch {
    return fallback
  }
}

export const isCustomIcon = (value?: string): boolean => /^custom:/i.test(String(value || '').trim())

// 'custom:igoutu-17904' → 'igoutu-17904'
export const customIconId = (value?: string): string =>
  String(value || '')
    .trim()
    .slice(CUSTOM_PREFIX.length)

export const fetchCustomIcons = async (): Promise<CustomIcon[]> => {
  const response = await fetchServerApi('/api/openbox/icons/custom', { cache: 'no-store' })
  if (!response.ok) throw new Error(await errorMessage(response, `HTTP ${response.status}`))
  const body = (await response.json()) as { icons?: CustomIcon[] }
  return Array.isArray(body?.icons) ? body.icons : []
}

export const searchIgoutuIcons = async (
  keyword: string,
  opts: { amount?: number; offset?: number; signal?: AbortSignal } = {},
): Promise<SearchResult> => {
  const q = keyword.trim()
  if (!q) return { query: '', total: 0, items: [] }
  const params = new URLSearchParams({ q })
  if (opts.amount) params.set('amount', String(opts.amount))
  if (opts.offset) params.set('offset', String(opts.offset))
  const response = await fetchServerApi(`/api/openbox/icons/igoutu/search?${params.toString()}`, {
    cache: 'no-store',
    signal: opts.signal,
  })
  if (!response.ok) throw new Error(await errorMessage(response, `HTTP ${response.status}`))
  const body = (await response.json()) as Partial<SearchResult>
  return {
    query: typeof body.query === 'string' ? body.query : q,
    total: typeof body.total === 'number' ? body.total : 0,
    items: Array.isArray(body.items) ? body.items : [],
  }
}

export const searchIconifyIcons = async (
  keyword: string,
  opts: { limit?: number; start?: number; signal?: AbortSignal } = {},
): Promise<SearchResult> => {
  const q = keyword.trim()
  if (!q) return { query: '', total: 0, items: [] }
  const params = new URLSearchParams({ q })
  if (opts.limit) params.set('limit', String(opts.limit))
  if (opts.start) params.set('start', String(opts.start))
  const response = await fetchServerApi(`/api/openbox/icons/iconify/search?${params.toString()}`, {
    cache: 'no-store',
    signal: opts.signal,
  })
  if (!response.ok) throw new Error(await errorMessage(response, `HTTP ${response.status}`))
  const body = (await response.json()) as Partial<SearchResult>
  return {
    query: typeof body.query === 'string' ? body.query : q,
    total: typeof body.total === 'number' ? body.total : 0,
    items: Array.isArray(body.items) ? body.items : [],
  }
}

type DownloadResult = { icon: CustomIcon; icons: CustomIcon[] }

const download = async (url: string, payload: Record<string, unknown>): Promise<DownloadResult> => {
  const response = await fetchServerApi(url, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(payload),
  })
  if (!response.ok) throw new Error(await errorMessage(response, `HTTP ${response.status}`))
  const body = (await response.json()) as { icon?: CustomIcon; icons?: CustomIcon[] }
  if (!body?.icon) throw new Error(i18n.global.t('iconDownloadInvalidResponse'))
  return { icon: body.icon, icons: Array.isArray(body.icons) ? body.icons : [] }
}

export const downloadIgoutuIcon = (item: OnlineIcon, query = '') =>
  download('/api/openbox/icons/igoutu/download', {
    id: item.id,
    name: item.name,
    commonName: item.commonName,
    platform: item.platform,
    category: item.category,
    query: query.trim(),
  })

export const downloadIconifyIcon = (item: OnlineIcon, query = '') =>
  download('/api/openbox/icons/iconify/download', {
    id: item.id,
    name: item.name,
    collectionName: item.collectionName,
    category: item.category,
    query: query.trim(),
  })

export type DeleteResult = { icons?: CustomIcon[]; code?: string }

// 删除本地图标:被配置引用时后端回 409,body 里带 refs / refCount,这里原样抛出去给界面解释
export class IconDeleteError extends Error {
  refs: string[]
  refCount: number
  blocked: boolean

  constructor(message: string, opts: { refs?: string[]; refCount?: number; blocked?: boolean } = {}) {
    super(message)
    this.refs = opts.refs || []
    this.refCount = typeof opts.refCount === 'number' ? opts.refCount : this.refs.length
    this.blocked = Boolean(opts.blocked)
  }
}

export const deleteCustomIcon = async (value: string): Promise<DeleteResult> => {
  const id = customIconId(value)
  const response = await fetchServerApi(`/api/openbox/icons/custom/${encodeURIComponent(id)}`, {
    method: 'DELETE',
  })
  if (response.ok) return (await response.json()) as DeleteResult
  let body: { error?: string; message?: string; refs?: unknown; refCount?: unknown } = {}
  try {
    body = await response.json()
  } catch {
    // 非 JSON 的失败按普通错误处理
  }
  const refs = Array.isArray(body?.refs) ? body.refs.filter((s): s is string => typeof s === 'string') : []
  const count = typeof body?.refCount === 'number' ? body.refCount : refs.length
  throw new IconDeleteError((body?.error || body?.message || `HTTP ${response.status}`).trim(), {
    refs,
    refCount: count,
    blocked: response.status === 409,
  })
}

// 还没把本地图标读进内存时的兜底图片地址(后端按记录里的 mime 直接吐字节)
export const customIconURL = (value: string): string =>
  `/api/openbox/icons/custom/${encodeURIComponent(customIconId(value))}`
