import { fetchServerApi } from '@/store/auth'

export interface ApiKeyModuleDef {
  id: string
  category: 'workspace' | 'settings' | string
  supportsWrite: boolean
  sensitive: boolean
  highRisk: boolean
  defaultNonSensitiveRead: boolean
}

export type ApiKeyModulePermissions = Record<string, string[]>

export interface ApiKeyGroup {
  id: string
  name: string
  description: string
  accessMode: 'read_only' | 'read_write' | string
  modules: ApiKeyModulePermissions
  scopes: string[]
  boundKeyCount: number
  createdAt: string
  updatedAt: string
}

export interface ApiKeyItem {
  id: string
  name: string
  groupId: string
  groupName: string
  accessMode: 'read_only' | 'read_write' | string
  modules: ApiKeyModulePermissions
  keyPrefix: string
  enabled: boolean
  expired: boolean
  expiresAt?: string
  createdAt: string
  updatedAt: string
  lastUsedAt?: string
  lastUsedIp?: string
  requestCount: number
  deniedCount: number
  activeStreams: number
}

export interface ApiKeysListResponse {
  list: ApiKeyItem[]
  maxKeys: number
  passwordAuthEnabled: boolean
}

export interface ApiKeyGroupsResponse {
  list: ApiKeyGroup[]
  maxGroups: number
  modules: ApiKeyModuleDef[]
  passwordAuthEnabled: boolean
}

export interface ApiKeyAuditEntry {
  id: string
  at: string
  event: string
  keyId?: string
  keyName?: string
  groupId?: string
  groupName?: string
  method?: string
  path?: string
  status?: number
  clientIp?: string
  detail?: string
  fields?: string[]
}

export interface ApiKeyRejection {
  clientIp: string
  code: string
  count: number
  firstAt: string
  lastAt: string
  samplePath: string
}

export interface ApiKeyAuditResponse {
  source: 'persistent' | 'rejections' | string
  page: number
  pageSize: number
  total: number
  items?: ApiKeyAuditEntry[]
  rejections?: ApiKeyRejection[]
}

export interface ApiKeyAuditQuery {
  source?: string
  keyId?: string
  groupId?: string
  event?: string
  q?: string
  page?: number
  pageSize?: number
}

const extractErrorMessage = (data: unknown): string => {
  if (!data || typeof data !== 'object') return ''
  if ('error' in data && (data as { error?: unknown }).error) return String((data as { error: unknown }).error)
  if ('message' in data && (data as { message?: unknown }).message) return String((data as { message: unknown }).message)
  return ''
}

async function requestJson<T>(input: string, init?: RequestInit): Promise<T> {
  const response = await fetchServerApi(input, {
    ...init,
    headers: {
      'Content-Type': 'application/json',
      Accept: 'application/json',
      ...init?.headers,
    },
  })
  const data = await response.json().catch(() => null)
  if (!response.ok) {
    throw Object.assign(new Error(extractErrorMessage(data) || `request failed: ${response.status}`), {
      status: response.status,
      code: data && typeof data === 'object' && 'code' in data ? (data as { code?: string }).code : undefined,
    })
  }
  return data as T
}

export const fetchApiKeyGroups = (signal?: AbortSignal) =>
  requestJson<ApiKeyGroupsResponse>('/api/openbox/api-key-groups', { signal })

export const createApiKeyGroup = (body: { name: string; description: string; accessMode: string; modules: ApiKeyModulePermissions }) =>
  requestJson<{ item: ApiKeyGroup }>('/api/openbox/api-key-groups', { method: 'POST', body: JSON.stringify(body) })

export const updateApiKeyGroup = (
  id: string,
  body: { name: string; description: string; accessMode: string; modules: ApiKeyModulePermissions },
) =>
  requestJson<{ item: ApiKeyGroup; revokedStreams: number }>(`/api/openbox/api-key-groups/${encodeURIComponent(id)}`, {
    method: 'PATCH',
    body: JSON.stringify(body),
  })

export const deleteApiKeyGroup = (id: string) =>
  requestJson<{ ok: boolean }>(`/api/openbox/api-key-groups/${encodeURIComponent(id)}`, { method: 'DELETE' })

export const fetchApiKeys = (signal?: AbortSignal) =>
  requestJson<ApiKeysListResponse>('/api/openbox/api-keys', { signal })

export const createApiKey = (body: {
  name: string
  groupId?: string
  accessMode?: string
  modules?: ApiKeyModulePermissions
  expiresInDays?: number
}) => requestJson<{ item: ApiKeyItem; secret: string }>('/api/openbox/api-keys', { method: 'POST', body: JSON.stringify(body) })

export const updateApiKey = (
  id: string,
  body: {
    name?: string
    enabled?: boolean
    groupId?: string
    accessMode?: string
    modules?: ApiKeyModulePermissions
    expiresInDays?: number
  },
) =>
  requestJson<{ item: ApiKeyItem; revokedStreams: number }>(`/api/openbox/api-keys/${encodeURIComponent(id)}`, {
    method: 'PATCH',
    body: JSON.stringify(body),
  })

export const revealApiKey = (id: string) =>
  requestJson<{ id: string; secret: string }>(`/api/openbox/api-keys/${encodeURIComponent(id)}/reveal`, {
    method: 'POST',
    body: '{}',
  })

export const rotateApiKey = (id: string) =>
  requestJson<{ item: ApiKeyItem; revokedStreams: number; secret: string }>(
    `/api/openbox/api-keys/${encodeURIComponent(id)}/rotate`,
    { method: 'POST', body: '{}' },
  )

export const deleteApiKey = (id: string) =>
  requestJson<{ ok: boolean; revokedStreams: number }>(`/api/openbox/api-keys/${encodeURIComponent(id)}`, {
    method: 'DELETE',
  })

export const disableAllApiKeys = () =>
  requestJson<{ disabledCount: number; ok: boolean; revokedStreams: number }>('/api/openbox/api-keys/disable-all', {
    method: 'POST',
    body: '{}',
  })

export const fetchApiKeyAudit = (query: ApiKeyAuditQuery, signal?: AbortSignal) => {
  const params = new URLSearchParams()
  if (query.source) params.set('source', query.source)
  if (query.keyId) params.set('keyId', query.keyId)
  if (query.groupId) params.set('groupId', query.groupId)
  if (query.event) params.set('event', query.event)
  if (query.q) params.set('q', query.q)
  if (query.page) params.set('page', String(query.page))
  if (query.pageSize) params.set('pageSize', String(query.pageSize))
  const qs = params.toString()
  return requestJson<ApiKeyAuditResponse>(`/api/openbox/api-keys/audit${qs ? `?${qs}` : ''}`, { signal })
}
