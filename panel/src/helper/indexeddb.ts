import { fetchServerApi } from '@/store/auth'
import { customBackgroundEnabled, customBackgroundURL } from '@/store/settings'
import dayjs from 'dayjs'
import { computed, ref, watch } from 'vue'
const BACKGROUND_IMAGE_API_URL = '/api/background-image'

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

const saveBase64ToServer = async (image: string) => {
  const response = await fetchServerApi(BACKGROUND_IMAGE_API_URL, {
    method: 'PUT',
    headers: {
      'Content-Type': 'application/json',
    },
    body: JSON.stringify({ image }),
  })

  if (!response.ok) {
    const data = (await response.json().catch(() => null)) as { message?: string } | null
    throw new Error(data?.message || `HTTP ${response.status}`)
  }
}

const getBase64FromServer = async (signal?: AbortSignal) => {
  const response = await fetchServerApi(BACKGROUND_IMAGE_API_URL, {
    signal,
    cache: 'no-store',
    headers: {
      Accept: 'application/json',
    },
  })

  if (!response.ok) {
    throw new Error(`Failed to fetch background image: ${response.status}`)
  }

  const data = (await response.json()) as { image?: string }
  return data.image || ''
}

const deleteBase64FromServer = async () => {
  const response = await fetchServerApi(BACKGROUND_IMAGE_API_URL, {
    method: 'DELETE',
  })

  if (!response.ok) {
    throw new Error(`Failed to delete background image: ${response.status}`)
  }
}

export const saveBase64ToIndexedDB = async (val: string) => {
  await saveBase64ToServer(val)

  try {
    await backgroundDB.put(backgroundImageKey, val)
  } catch (error) {
    console.warn('Failed to cache background image in IndexedDB', error)
  }
}

export const getBase64FromIndexedDB = async (signal?: AbortSignal) => {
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

export const deleteBase64FromIndexedDB = async () => {
  await backgroundDB.clear()

  try {
    await deleteBase64FromServer()
  } catch (error) {
    console.warn('Failed to delete background image from server storage', error)
  }
}

const date = dayjs().format('YYYY-MM-DD')
const backgroundInDB = ref('')
const backgroundURL = computed(() => (customBackgroundEnabled.value ? customBackgroundURL.value : ''))

watch(
  backgroundURL,
  async (value, _old, onCleanup) => {
    if (!value.includes(LOCAL_IMAGE)) {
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
  {
    immediate: true,
  },
)

export const backgroundImage = computed(() => {
  const value = backgroundURL.value

  if (!value) {
    return ''
  }

  if (value.includes(LOCAL_IMAGE)) {
    return backgroundInDB.value ? `background-image: url('${backgroundInDB.value}');` : ''
  }

  return `background-image: url('${value}?v=${date}');`
})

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
