import { fetchServerApi } from '@/store/auth'
import { customBackgroundEnabled, customBackgroundURL } from '@/store/settings'
import dayjs from 'dayjs'
import { computed, ref, watch } from 'vue'

const LEGACY_BACKGROUND_IMAGE_API_URL = '/api/background-image'
const BACKGROUND_GALLERY_API_URL = '/api/background-images'
const BACKGROUND_ID_PATTERN = /^bg-[a-z0-9][a-z0-9_-]{3,55}$/

export interface BackgroundGalleryItem {
  id: string
  name: string
  mime: string
  size: number
  createdAt: number
  url?: string
}

export interface BackgroundGalleryState {
  ok?: boolean
  activeId: string
  maxCount: number
  items: BackgroundGalleryItem[]
  customBackgroundURL?: string
  deduplicated?: boolean
  item?: BackgroundGalleryItem
}

const parseGalleryResponse = async (response: Response): Promise<BackgroundGalleryState> => {
  const data = (await response.json().catch(() => null)) as {
    ok?: boolean
    activeId?: unknown
    maxCount?: unknown
    items?: unknown
    customBackgroundURL?: unknown
    deduplicated?: unknown
    item?: BackgroundGalleryItem
    message?: string
  } | null
  if (!response.ok) {
    throw new Error(data?.message || `HTTP ${response.status}`)
  }
  return {
    ok: data?.ok,
    activeId: typeof data?.activeId === 'string' ? data.activeId : '',
    maxCount: Number(data?.maxCount) || 20,
    items: Array.isArray(data?.items) ? (data.items as BackgroundGalleryItem[]) : [],
    customBackgroundURL:
      typeof data?.customBackgroundURL === 'string' ? data.customBackgroundURL : undefined,
    deduplicated: !!data?.deduplicated,
    item: data?.item,
  }
}

const listBackgroundGallery = async (signal?: AbortSignal): Promise<BackgroundGalleryState> => {
  const response = await fetchServerApi(BACKGROUND_GALLERY_API_URL, {
    signal,
    cache: 'no-store',
    headers: { Accept: 'application/json' },
  })
  return parseGalleryResponse(response)
}

const createBackgroundImage = async (
  image: string,
  name?: string,
  signal?: AbortSignal,
): Promise<BackgroundGalleryState> => {
  const response = await fetchServerApi(BACKGROUND_GALLERY_API_URL, {
    method: 'POST',
    signal,
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ image, name: name || '' }),
  })
  return parseGalleryResponse(response)
}

const activateBackgroundImage = async (id: string): Promise<BackgroundGalleryState> => {
  const response = await fetchServerApi(`${BACKGROUND_GALLERY_API_URL}/${encodeURIComponent(id)}/active`, {
    method: 'PUT',
  })
  return parseGalleryResponse(response)
}

const deleteBackgroundImage = async (id: string): Promise<BackgroundGalleryState> => {
  const response = await fetchServerApi(`${BACKGROUND_GALLERY_API_URL}/${encodeURIComponent(id)}`, {
    method: 'DELETE',
  })
  return parseGalleryResponse(response)
}

export const extractBackgroundImageId = (value: string) => {
  const prefix = `${LOCAL_IMAGE}-`
  if (!value.startsWith(prefix)) return ''
  const id = value.slice(prefix.length)
  return BACKGROUND_ID_PATTERN.test(id) ? id : ''
}

const useIndexedDB = (dbKey: string) => {
  let dbPromise: Promise<IDBDatabase> | undefined
  const openDatabase = () =>
    new Promise<IDBDatabase>((resolve, reject) => {
      const request = indexedDB.open(dbKey, 1)
      request.onupgradeneeded = () => {
        const db = request.result
        if (!db.objectStoreNames.contains(dbKey)) {
          db.createObjectStore(dbKey, { keyPath: 'key' })
        }
      }
      request.onsuccess = () => resolve(request.result)
      request.onerror = () => reject(request.error)
    })

  const executeTransaction = async <T>(
    mode: IDBTransactionMode,
    operation: (store: IDBObjectStore) => IDBRequest<T>,
  ) => {
    dbPromise ??= openDatabase().catch((error) => {
      dbPromise = undefined
      throw error
    })
    const db = await dbPromise
    return new Promise<T>((resolve, reject) => {
      const transaction = db.transaction(dbKey, mode)
      const store = transaction.objectStore(dbKey)
      const request = operation(store)
      transaction.oncomplete = () => resolve(request.result)
      transaction.onabort = () => reject(transaction.error ?? request.error)
    })
  }

  return {
    put: (key: string, value: string) =>
      executeTransaction<IDBValidKey>('readwrite', (store) => store.put({ key, value })),
    get: async (key: string) =>
      (
        await executeTransaction<{ key: string; value: string } | undefined>('readonly', (store) =>
          store.get(key),
        )
      )?.value,
    clear: () => executeTransaction<undefined>('readwrite', (store) => store.clear()),
  }
}

const backgroundDB = useIndexedDB('base64')
const backgroundImageKey = 'background-image'

export const LOCAL_IMAGE = 'local-image'

// ---- 旧版单图接口(/api/background-image + IndexedDB)----
// 530 起图库走 /api/background-images；只有旧版本存下来的 local-image-<时间戳> 还回退到这里读取。

const getBase64FromServer = async (signal?: AbortSignal) => {
  const response = await fetchServerApi(LEGACY_BACKGROUND_IMAGE_API_URL, {
    signal,
    cache: 'no-store',
    headers: { Accept: 'application/json' },
  })

  if (!response.ok) {
    throw new Error(`Failed to fetch background image: ${response.status}`)
  }

  const data = (await response.json()) as { image?: string }
  return data.image || ''
}

const getBase64FromIndexedDB = async (signal?: AbortSignal) => {
  try {
    const remoteImage = await getBase64FromServer(signal)

    if (signal?.aborted) {
      return ''
    }

    if (remoteImage) {
      await backgroundDB.put(backgroundImageKey, remoteImage).catch(() => {})
      return remoteImage
    }

    await backgroundDB.clear().catch(() => {})
    return ''
  } catch (error) {
    if (signal?.aborted) {
      return ''
    }

    console.warn('Failed to fetch background image from server storage', error)
  }

  try {
    return (await backgroundDB.get(backgroundImageKey)) || ''
  } catch {
    return ''
  }
}

const date = dayjs().format('YYYY-MM-DD')
const backgroundInDB = ref('')
const backgroundURL = computed(() => (customBackgroundEnabled.value ? customBackgroundURL.value : ''))

watch(
  backgroundURL,
  async (value, _old, onCleanup) => {
    // 新图库 ID 直接走 /api/background-images/<id>;只有旧版时间戳值才需要取回 base64
    if (!value.includes(LOCAL_IMAGE) || extractBackgroundImageId(value)) {
      backgroundInDB.value = ''
      return
    }

    const controller = new AbortController()
    onCleanup(() => controller.abort())

    const image = await getBase64FromIndexedDB(controller.signal)

    if (!controller.signal.aborted) {
      backgroundInDB.value = image
    }
  },
  { immediate: true },
)

const escapeCSSURL = (value: string) => value.replace(/['\\\r\n)]/g, (char) => `\\${char}`)
const isHTTPURL = (value: string) => {
  try {
    const url = new URL(value)
    return url.protocol === 'http:' || url.protocol === 'https:'
  } catch {
    return false
  }
}
const withDateVersion = (url: string) => {
  try {
    const parsed = new URL(url)
    parsed.searchParams.set('v', date)
    return parsed.toString()
  } catch {
    return `${url}${url.includes('?') ? '&' : '?'}v=${date}`
  }
}

// 返回 CSS url(...) 字符串；App.vue 把它写进 --app-bg-image,由 #app-content.custom-background::before 显示。
// 无背景或远程地址不合法时返回空串。
export const backgroundImage = computed(() => {
  const value = backgroundURL.value.trim()
  if (!value) return ''

  const galleryId = extractBackgroundImageId(value)
  if (galleryId) {
    return `url('${BACKGROUND_GALLERY_API_URL}/${encodeURIComponent(galleryId)}')`
  }

  if (value.includes(LOCAL_IMAGE)) {
    return backgroundInDB.value ? `url('${escapeCSSURL(backgroundInDB.value)}')` : ''
  }

  if (isHTTPURL(value)) {
    return `url('${escapeCSSURL(withDateVersion(value))}')`
  }

  return ''
})

export const backgroundImageStyle = computed(() =>
  backgroundImage.value ? `background-image: ${backgroundImage.value};` : '',
)

export const fetchBackgroundGallery = listBackgroundGallery
export const uploadBackgroundImage = createBackgroundImage
export const activateBackground = activateBackgroundImage
export const deleteBackground = deleteBackgroundImage

export interface ConnectionHistoryData {
  key: string
  download: number
  upload: number
  count: number
}

export enum ConnectionHistoryType {
  SourceIP = 'sourceIP',
  Destination = 'destination',
  Process = 'process',
  Outbound = 'outbound',
}

const connectionHistoryDB = useIndexedDB('connection-history')

export const saveConnectionHistoryToIndexedDB = async (
  uuid: string,
  aggregationType: ConnectionHistoryType,
  data: ConnectionHistoryData[],
) => {
  const jsonData = JSON.stringify(data)
  return connectionHistoryDB.put(`${uuid}-${aggregationType}`, jsonData)
}

export const getConnectionHistoryFromIndexedDB = async (
  uuid: string,
  aggregationType: ConnectionHistoryType,
): Promise<ConnectionHistoryData[]> => {
  const jsonData = await connectionHistoryDB.get(`${uuid}-${aggregationType}`)
  if (!jsonData) {
    return []
  }
  try {
    return JSON.parse(jsonData) as ConnectionHistoryData[]
  } catch {
    return []
  }
}

export const clearConnectionHistoryFromIndexedDB = async () => {
  return connectionHistoryDB.clear()
}
