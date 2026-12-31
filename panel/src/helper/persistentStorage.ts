import {
  fetchServerApi,
  serverAccessPasswordEnabled,
  serverAuthenticated,
  serverAuthVerified,
  serverPasswordSet,
} from '@/store/auth'

const STORAGE_PREFIXES = ['config/']
const STORAGE_API_URL = '/api/storage'
const SYNC_DELAY_MS = 400
const LEGACY_ACCESS_AUTH_KEY = 'config/access-password-authenticated'
const PENDING_STORAGE_KEY = 'openbox-storage-pending-v2'
const LEGACY_PENDING_STORAGE_KEY = 'openbox-storage-pending'
const RETRY_DELAYS_MS = [3_000, 10_000, 30_000, 60_000]
const PATCH_FALLBACK_STATUSES = new Set([404, 405, 501])

// 上游 v0.1.526 的受管设置键白名单：只同步面板已知的配置项，避免任意 config/ 键
// 或迁移标记混进服务端快照。末尾的 speedtest-expected-status 是本仓库既有设置项。
const MANAGED_STORAGE_KEYS = new Set<string>([
  'config/auto-connection-check',
  'config/auto-disconnect-idle-udp',
  'config/auto-disconnect-idle-udp-time',
  'config/auto-import-settings',
  'config/auto-ip-check',
  'config/auto-upgrade',
  'config/auto-upgrade-core',
  'config/automatic-disconnection',
  'config/background-mask-dark',
  'config/background-mask-light',
  'config/background-opacity',
  'config/bandwidth-poor-threshold',
  'config/bandwidth-adequate-threshold',
  'config/blur-intensity',
  'config/check-upgrade-core',
  'config/collapse-group-map',
  'config/connecticon-table-size',
  'config/connection-card-layout',
  'config/connection-table-columns',
  'config/connection-card-layout-v2',
  'config/connection-card-layout-v3',
  'config/connection-card-layout-mobile',
  'config/connection-sort-direction',
  'config/connection-sort-type',
  'config/connection-table-columns-v2',
  'config/corner-radius',
  'config/cpu-load-low-threshold',
  'config/cpu-load-medium-threshold',
  'config/custom-background-enabled',
  'config/custom-background-image',
  'config/custom-global-node-name',
  'config/dashboard-transparent',
  'config/direct-test-url',
  'config/disable-pull-to-refresh',
  'config/display-all-features',
  'config/display-global-by-mode',
  'config/emoji',
  'config/font',
  'config/geoip-info-api',
  'config/global-radius',
  'config/group-proxies-by-provider',
  'config/group-test-urls',
  'config/hidden-group-map',
  'config/hidden-settings-items',
  'config/hide-dns-connections',
  'config/hide-unavailable-proxies',
  'config/icon-reflect-list',
  'config/import-settings-url',
  'config/independent-latency-test',
  'config/ipv6-map',
  'config/ipv6-test',
  'config/is-sidebar-collapsed',
  'config/sidebar-display',
  'config/language',
  'config/log-level',
  'config/log-layout-mobile',
  'config/log-layout-pc',
  'config/log-search-history',
  'config/low-latency',
  'config/manage-hidden-group-mode',
  'config/medium-latency',
  'config/min-proxy-card-width',
  'config/node-card-min-width',
  'config/node-score-fair-threshold',
  'config/node-score-poor-threshold',
  'config/overview-card-order',
  'config/provider-proxy-category-collapse-map',
  'config/provider-proxy-category-controls-collapsed-map',
  'config/provider-proxy-category-enabled',
  'config/provider-proxy-category-enabled-map',
  'config/provider-proxy-category-feature-enabled',
  'config/provider-proxy-category-order-map',
  'config/provider-proxy-category-wildcard',
  'config/provider-proxy-category-wildcard-map',
  'config/proxy-card-size',
  'config/proxy-chain-direction',
  'config/proxy-group-columns',
  'config/proxy-group-columns-mobile',
  'config/proxy-group-icon-margin',
  'config/proxy-group-icon-size',
  'config/proxy-preview-type',
  'config/proxy-sort-type',
  'config/quick-filter-enabled',
  'config/quick-filter-regex',
  'config/scroll-animation-effect',
  'config/settings-menu-order',
  'config/source-ip-label-list',
  'config/speedtest-timeout',
  'config/speedtest-url',
  'config/speedtest-expected-status',
  'config/swipe-in-pages',
  'config/table-column-pinning',
  'config/table-column-width',
  'config/table-width-mode',
  'config/test-sites',
  'config/theme-mode',
  'config/traffic-count-direct',
  'config/truncate-proxy-name',
  'config/two-columns',
  'config/use-connection-card',
  'config/use-connection-card-mobile',
  'config/use-large-proxy-group-icon',
  'config/use-smart-group-sort',
])

type StorageSnapshot = Record<string, string>

let syncTimer: number | undefined
let hydrationRetryTimer: number | undefined
let storagePatchInstalled = false
let activeStorageTask: Promise<unknown> | undefined
let activeHydration: Promise<boolean> | undefined
// 内部整份替换本地快照 / 应用启动挂载期间暂停跟踪，避免把默认值或回填当成用户修改回传。
let trackingSuppressionDepth = 0
// 远端快照尚未成功水合（例如空本地存储且启动时后端不可用），恢复连接后先拉远端再合并离线修改。
let hydrationPending = false
let hydrationRetryAttempt = 0
let syncFailureAttempt = 0
const dirtyKeys = new Set<string>()
const removedKeys = new Set<string>()

const hasManagedPrefix = (key: string) => STORAGE_PREFIXES.some((prefix) => key.startsWith(prefix))
const isSyncableKey = (key: string) => hasManagedPrefix(key) && MANAGED_STORAGE_KEYS.has(key)
const isStorageSyncBlocked = () =>
  !serverAuthVerified.value ||
  !serverPasswordSet.value ||
  (serverAccessPasswordEnabled.value && !serverAuthenticated.value)

const readLocalSnapshot = () => {
  const snapshot: StorageSnapshot = {}

  for (let index = 0; index < localStorage.length; index++) {
    const key = localStorage.key(index)

    if (!key || !hasManagedPrefix(key)) continue

    const value = localStorage.getItem(key)

    if (value !== null) {
      snapshot[key] = value
    }
  }

  return snapshot
}

export const getManagedStorageSnapshot = () => {
  return readLocalSnapshot()
}

export const normalizeManagedStorageSnapshot = (snapshot: Record<string, unknown>) => {
  const normalized: StorageSnapshot = {}

  Object.entries(snapshot).forEach(([key, value]) => {
    if (key === LEGACY_ACCESS_AUTH_KEY) {
      return
    }

    if (!isSyncableKey(key) || typeof value !== 'string') {
      return
    }

    normalized[key] = value
  })

  return normalized
}

export const stabilizeManagedStorageSnapshot = (
  snapshot: StorageSnapshot,
  fallbackSnapshot: StorageSnapshot = {},
) => {
  void fallbackSnapshot

  const stabilized: StorageSnapshot = {}

  Object.entries(snapshot).forEach(([key, value]) => {
    if (isSyncableKey(key)) {
      stabilized[key] = value
    }
  })

  return stabilized
}

const replaceLocalSnapshotRaw = (snapshot: StorageSnapshot) => {
  Object.keys(readLocalSnapshot()).forEach((key) => {
    if (!(key in snapshot)) {
      localStorage.removeItem(key)
    }
  })

  Object.entries(snapshot).forEach(([key, value]) => {
    localStorage.setItem(key, value)
  })

  localStorage.removeItem(LEGACY_ACCESS_AUTH_KEY)
}

const replaceLocalSnapshot = (snapshot: StorageSnapshot, dispatchStorageEvents = false) => {
  const previous = dispatchStorageEvents ? readLocalSnapshot() : null

  trackingSuppressionDepth += 1

  try {
    replaceLocalSnapshotRaw(snapshot)

    if (
      dispatchStorageEvents &&
      previous &&
      typeof StorageEvent === 'function' &&
      typeof window.dispatchEvent === 'function'
    ) {
      Object.entries(snapshot).forEach(([key, value]) => {
        const oldValue = key in previous ? previous[key] : null

        if (oldValue === value) return

        try {
          window.dispatchEvent(
            new StorageEvent('storage', {
              key,
              oldValue,
              newValue: value,
              storageArea: localStorage,
            }),
          )
        } catch {
          // Synthetic storage events are only an in-page update hint.
        }
      })
    }
  } finally {
    trackingSuppressionDepth = Math.max(0, trackingSuppressionDepth - 1)
  }
}

export const applyManagedStorageSnapshot = (snapshot: StorageSnapshot) => {
  replaceLocalSnapshotRaw(snapshot)
}

const fetchRemoteSnapshot = async () => {
  const response = await fetchServerApi(STORAGE_API_URL, {
    cache: 'no-store',
    headers: {
      Accept: 'application/json',
    },
  })

  if (!response.ok) {
    throw new Error(`Failed to fetch persisted storage: ${response.status}`)
  }

  const data = (await response.json()) as {
    entries?: StorageSnapshot
  }

  return data.entries || {}
}

const saveRemoteSnapshot = async (
  snapshot: StorageSnapshot,
  options: {
    keepalive?: boolean
  } = {},
) => {
  const response = await fetchServerApi(STORAGE_API_URL, {
    method: 'PUT',
    headers: {
      'Content-Type': 'application/json',
    },
    body: JSON.stringify({ entries: snapshot }),
    keepalive: options.keepalive ?? false,
  })

  if (!response.ok) {
    throw new Error(`Failed to save persisted storage: ${response.status}`)
  }
}

const writePendingStorageState = () => {
  try {
    if (!dirtyKeys.size && !removedKeys.size) {
      localStorage.removeItem(PENDING_STORAGE_KEY)
    } else {
      localStorage.setItem(
        PENDING_STORAGE_KEY,
        JSON.stringify({
          dirty: [...dirtyKeys],
          removed: [...removedKeys],
        }),
      )
    }
  } catch {
    // localStorage may be unavailable in restricted browser modes.
  }
}

const restorePendingStorageState = () => {
  try {
    localStorage.removeItem(LEGACY_PENDING_STORAGE_KEY)

    const pending = JSON.parse(localStorage.getItem(PENDING_STORAGE_KEY) || 'null') as {
      dirty?: unknown
      removed?: unknown
    } | null

    if (Array.isArray(pending?.dirty)) {
      pending.dirty.forEach((key) => {
        if (typeof key === 'string' && isSyncableKey(key)) {
          dirtyKeys.add(key)
        }
      })
    }

    if (Array.isArray(pending?.removed)) {
      pending.removed.forEach((key) => {
        if (typeof key === 'string' && isSyncableKey(key)) {
          removedKeys.add(key)
        }
      })
    }
  } catch {
    // Ignore malformed legacy pending state.
  }
}

const hasPendingStorageChanges = () => dirtyKeys.size > 0 || removedKeys.size > 0

const flushPendingChanges = async (options: { keepalive?: boolean } = {}) => {
  const entries: StorageSnapshot = {}
  const currentSnapshot = readLocalSnapshot()

  dirtyKeys.forEach((key) => {
    const value = currentSnapshot[key]

    if (typeof value === 'string') {
      entries[key] = value
    } else {
      removedKeys.add(key)
    }
  })

  const removed = [...removedKeys].filter((key) => !(key in entries))

  if (!Object.keys(entries).length && !removed.length) return

  const response = await fetchServerApi(STORAGE_API_URL, {
    method: 'PATCH',
    headers: {
      'Content-Type': 'application/json',
    },
    body: JSON.stringify({ entries, removed }),
    keepalive: options.keepalive ?? false,
  })

  if (PATCH_FALLBACK_STATUSES.has(response.status)) {
    if (hydrationPending) {
      throw new Error(`Refused full PUT fallback before remote storage hydration: ${response.status}`)
    }

    await saveRemoteSnapshot(currentSnapshot, options)
  } else if (!response.ok) {
    throw new Error(`Failed to sync persisted storage: ${response.status}`)
  }

  const latestSnapshot = readLocalSnapshot()

  Object.entries(entries).forEach(([key, value]) => {
    if (latestSnapshot[key] === value) {
      dirtyKeys.delete(key)
    }
  })

  removed.forEach((key) => {
    if (!(key in latestSnapshot)) {
      dirtyKeys.delete(key)
      removedKeys.delete(key)
    }
  })

  writePendingStorageState()
}

const runStorageTask = async <T>(task: () => Promise<T>): Promise<T> => {
  while (activeStorageTask) {
    try {
      await activeStorageTask
    } catch {
      // A failed earlier request must not prevent the next serialized sync from running.
    }
  }

  const current = task()
  activeStorageTask = current

  try {
    return await current
  } finally {
    if (activeStorageTask === current) {
      activeStorageTask = undefined
    }
  }
}

const flushPendingChangesNow = (options: { keepalive?: boolean } = {}) => {
  return runStorageTask(() => flushPendingChanges(options))
}

const cancelHydrationRetry = () => {
  if (hydrationRetryTimer) {
    window.clearTimeout(hydrationRetryTimer)
    hydrationRetryTimer = undefined
  }
}

const scheduleHydrationRetry = () => {
  if (!hydrationPending || isStorageSyncBlocked()) return

  cancelHydrationRetry()

  const delay = RETRY_DELAYS_MS[Math.min(hydrationRetryAttempt++, RETRY_DELAYS_MS.length - 1)]

  hydrationRetryTimer = window.setTimeout(() => {
    hydrationRetryTimer = undefined
    void hydrateDeferredStorage({ flushAfter: true })
  }, delay)
}

const runDeferredHydration = async (): Promise<boolean> => {
  try {
    const remoteSnapshot = await fetchRemoteSnapshot()

    if (isStorageSyncBlocked()) {
      hydrationPending = false
      cancelHydrationRetry()
      return false
    }

    const localSnapshot = readLocalSnapshot()
    const filteredRemote = stabilizeManagedStorageSnapshot(remoteSnapshot)

    if (Object.keys(filteredRemote).length > 0) {
      const mergedSnapshot = { ...filteredRemote }

      dirtyKeys.forEach((key) => {
        if (key in localSnapshot) {
          mergedSnapshot[key] = localSnapshot[key]
        } else {
          delete mergedSnapshot[key]
        }
      })

      removedKeys.forEach((key) => {
        delete mergedSnapshot[key]
      })

      replaceLocalSnapshot(mergedSnapshot, true)

      if (JSON.stringify(filteredRemote) !== JSON.stringify(remoteSnapshot)) {
        await runStorageTask(() => saveRemoteSnapshot(filteredRemote))
      }
    }

    hydrationPending = false
    hydrationRetryAttempt = 0
    writePendingStorageState()

    return true
  } catch (error) {
    if (isStorageSyncBlocked()) {
      hydrationPending = false
      cancelHydrationRetry()
      return false
    }

    console.warn('Persistent storage backend still unavailable, retrying initial sync later', error)
    scheduleHydrationRetry()
    return false
  }
}

const hydrateDeferredStorage = (options: { flushAfter?: boolean } = {}): Promise<boolean> => {
  if (!hydrationPending) {
    if (options.flushAfter && hasPendingStorageChanges()) {
      flushImmediately(false)
    }

    return Promise.resolve(true)
  }

  if (isStorageSyncBlocked()) {
    hydrationPending = false
    cancelHydrationRetry()
    return Promise.resolve(false)
  }

  cancelHydrationRetry()

  if (!activeHydration) {
    activeHydration = runDeferredHydration().finally(() => {
      activeHydration = undefined
    })
  }

  const task = activeHydration

  return task.then((success) => {
    if (success && options.flushAfter && hasPendingStorageChanges()) {
      flushImmediately(false)
    }

    return success
  })
}

const runScheduledSync = async () => {
  syncTimer = undefined

  if (hydrationPending && !(await hydrateDeferredStorage())) {
    return
  }

  await flushPendingChangesNow()
}

const scheduleDebouncedSync = (delay = SYNC_DELAY_MS) => {
  if (syncTimer) {
    window.clearTimeout(syncTimer)
  }

  syncTimer = window.setTimeout(() => {
    void runScheduledSync()
      .then(() => {
        if (!hydrationPending) {
          syncFailureAttempt = 0
        }
      })
      .catch((error) => {
        console.warn('Failed to sync persisted storage', error)

        if (hasPendingStorageChanges() && !hydrationPending) {
          scheduleDebouncedSync(
            RETRY_DELAYS_MS[Math.min(syncFailureAttempt++, RETRY_DELAYS_MS.length - 1)],
          )
        }
      })
  }, delay)
}

const flushImmediately = (keepalive = false) => {
  if (hydrationPending && !keepalive) {
    if (syncTimer) {
      window.clearTimeout(syncTimer)
      syncTimer = undefined
    }

    void hydrateDeferredStorage({ flushAfter: true })
    return
  }

  if (!hasPendingStorageChanges()) return

  if (syncTimer) {
    window.clearTimeout(syncTimer)
    syncTimer = undefined
  }

  flushPendingChangesNow({ keepalive }).catch(() => {
    if (hydrationPending) {
      scheduleHydrationRetry()
    } else {
      scheduleDebouncedSync(RETRY_DELAYS_MS[0])
    }
  })
}

const installStoragePatch = () => {
  if (storagePatchInstalled) return

  storagePatchInstalled = true

  const storageProto = Storage.prototype
  const nativeGetItem = storageProto.getItem
  const nativeSetItem = storageProto.setItem
  const nativeRemoveItem = storageProto.removeItem
  const nativeClear = storageProto.clear

  storageProto.setItem = function (this: Storage, key: string, value: string) {
    const tracked =
      trackingSuppressionDepth === 0 &&
      !isStorageSyncBlocked() &&
      this === localStorage &&
      isSyncableKey(key)
    const previous = tracked && hydrationPending ? nativeGetItem.call(this, key) : null

    nativeSetItem.call(this, key, value)

    if (tracked && !(hydrationPending && (previous === null || previous === String(value)))) {
      dirtyKeys.add(key)
      removedKeys.delete(key)
      writePendingStorageState()
      scheduleDebouncedSync()
    }
  } as Storage['setItem']

  storageProto.removeItem = function (this: Storage, key: string) {
    const tracked =
      trackingSuppressionDepth === 0 &&
      !isStorageSyncBlocked() &&
      this === localStorage &&
      isSyncableKey(key)
    const previous = tracked && hydrationPending ? nativeGetItem.call(this, key) : null

    nativeRemoveItem.call(this, key)

    if (tracked && !(hydrationPending && previous === null)) {
      removedKeys.add(key)
      dirtyKeys.delete(key)
      writePendingStorageState()
      scheduleDebouncedSync()
    }
  } as Storage['removeItem']

  storageProto.clear = function (this: Storage) {
    const trackedKeys =
      trackingSuppressionDepth === 0 &&
      !isStorageSyncBlocked() &&
      !hydrationPending &&
      this === localStorage
        ? Object.keys(readLocalSnapshot()).filter(isSyncableKey)
        : []

    nativeClear.call(this)

    if (trackedKeys.length > 0) {
      trackedKeys.forEach((key) => {
        removedKeys.add(key)
        dirtyKeys.delete(key)
      })
      writePendingStorageState()
      scheduleDebouncedSync()
    }
  } as Storage['clear']

  window.addEventListener('beforeunload', () => flushImmediately(true))
  window.addEventListener('pagehide', () => flushImmediately(true))
  window.addEventListener('online', () => flushImmediately(false))
  if (typeof document !== 'undefined') {
    document.addEventListener('visibilitychange', () => {
      flushImmediately(document.visibilityState === 'hidden')
    })
  }
}

export const persistManagedStorageSnapshot = async (snapshot: StorageSnapshot) => {
  await runStorageTask(async () => {
    await saveRemoteSnapshot(snapshot)
    hydrationPending = false
    cancelHydrationRetry()
  })
}

export const runWithPersistentStorageTrackingSuppressed = async <T>(
  callback: () => Promise<T>,
): Promise<T> => {
  trackingSuppressionDepth += 1

  try {
    return await callback()
  } finally {
    trackingSuppressionDepth = Math.max(0, trackingSuppressionDepth - 1)
  }
}

export const initializePersistentStorage = async () => {
  restorePendingStorageState()

  const localSnapshot = readLocalSnapshot()

  if (!isStorageSyncBlocked()) {
    try {
      const remoteSnapshot = await fetchRemoteSnapshot()
      const filteredRemote = stabilizeManagedStorageSnapshot(remoteSnapshot)

      if (Object.keys(filteredRemote).length > 0) {
        const mergedSnapshot = { ...filteredRemote }

        dirtyKeys.forEach((key) => {
          if (key in localSnapshot) {
            mergedSnapshot[key] = localSnapshot[key]
          } else {
            delete mergedSnapshot[key]
          }
        })

        removedKeys.forEach((key) => {
          delete mergedSnapshot[key]
        })

        // 初次水合也要派发 StorageEvent:设置 ref 在 bootstrap 时已按本地/默认值初始化，
        // 只改 localStorage 不会让 Vue 的 ref 更新（面板背景地址/开关等会继续显示旧值）。
        replaceLocalSnapshot(mergedSnapshot, true)

        if (JSON.stringify(filteredRemote) !== JSON.stringify(remoteSnapshot)) {
          await saveRemoteSnapshot(filteredRemote)
        }
      } else if (Object.keys(localSnapshot).length > 0) {
        const filteredLocal = stabilizeManagedStorageSnapshot(localSnapshot)
        replaceLocalSnapshotRaw(filteredLocal)
        await saveRemoteSnapshot(filteredLocal)
        dirtyKeys.clear()
        removedKeys.clear()
      }
    } catch (error) {
      if (isStorageSyncBlocked()) return

      if (Object.keys(localSnapshot).length === 0) {
        console.warn(
          'Persistent storage backend unavailable with empty browser storage; deferring remote hydration until connection recovers',
          error,
        )
        hydrationPending = true
        installStoragePatch()
        scheduleHydrationRetry()
        return
      }

      console.warn('Persistent storage backend unavailable, keeping browser storage and syncing later', error)
    }

    installStoragePatch()
    writePendingStorageState()
    if (hasPendingStorageChanges()) {
      scheduleDebouncedSync()
    }
  }
}
