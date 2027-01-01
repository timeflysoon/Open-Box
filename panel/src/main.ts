import 'tippy.js/animations/scale.css'
import 'tippy.js/dist/tippy.css'
import './assets/main.css'
import './assets/mobile-sheet.css'
import './assets/theme.css'
import {
  initializePersistentStorage,
  runWithPersistentStorageTrackingSuppressed,
} from './helper/persistentStorage'
import { initializeServerAuthState } from './store/auth'
import { vSegmented, vTabContent } from './directives/segmented'
import tip from './directives/tip'

const cleanupLegacyServiceWorkers = async () => {
  if (typeof window === 'undefined' || !('serviceWorker' in navigator)) {
    return
  }

  try {
    const registrations = await navigator.serviceWorker.getRegistrations()

    await Promise.allSettled(registrations.map((registration) => registration.unregister()))

    if ('caches' in window) {
      const cacheKeys = await caches.keys()
      await Promise.allSettled(cacheKeys.map((cacheKey) => caches.delete(cacheKey)))
    }
  } catch {
    // Ignore cleanup failures and continue bootstrapping the app.
  }
}

const loadSharedRuntimeModules = async () => {
  // 上游入口静态导入 runtime-streams，设置 store 的默认值、背景图 watch 都在
  // initializePersistentStorage 之前完成初始化；这里保持同样的启动时序。
  await Promise.all([
    import('@/store/settings'),
    import('@/store/proxies'),
    import('@/store/connections'),
    import('@/store/logs'),
    import('@/composables/siteLatency'),
    import('@/helper/indexeddb'),
  ])
}

const bootstrap = async () => {
  await loadSharedRuntimeModules()
  await cleanupLegacyServiceWorkers()
  await initializeServerAuthState()
  await initializePersistentStorage()

  await runWithPersistentStorageTrackingSuppressed(async () => {
    await import('@/helper/dayjs')

    const [{ createApp, nextTick }, { default: App }, { loadFonts }, { i18n, initLanguage }, router] =
      await Promise.all([
        import('vue'),
        import('./App.vue'),
        import('./assets/load-fonts'),
        import('./i18n'),
        import('./router'),
      ])

    loadFonts()
    await initLanguage()

    const app = createApp(App)

    app.use(router.default)
    app.use(i18n)
    app.directive('tip', tip)
    app.directive('segmented', vSegmented)
    app.directive('tab-content', vTabContent)
    app.mount('#app')
    await nextTick()
  })
}

void bootstrap()
