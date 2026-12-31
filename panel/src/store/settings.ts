import {
  CONNECTIONS_TABLE_ACCESSOR_KEY,
  DEFAULT_CONNECTION_CARD_MOBILE,
  DEFAULT_CONNECTION_CARD_PC,
  DEFAULT_CONNECTION_TABLE_COLUMNS,
  EMOJIS,
  FONTS,
  GLOBAL,
  IP_INFO_API,
  IS_APPLE_DEVICE,
  LANG,
  OVERVIEW_CARD,
  PROXY_CARD_SIZE,
  PROXY_CHAIN_DIRECTION,
  PROXY_PREVIEW_TYPE,
  PROXY_SORT_TYPE,
  SETTINGS_MENU_KEY,
  TABLE_SIZE,
  TARGET_ROUTING_COLUMN,
  TABLE_WIDTH_MODE,
  DIRECT_TEST_URL, TEST_URL,
} from '@/constant'
import type { ConnectionCardColumn, ConnectionCardRow } from '@/constant'
import { detectDefaultLanguage, getMinCardWidth, isMiddleScreen, isPreferredDark } from '@/helper/utils'
import type { SourceIPLabel } from '@/types'
import { StorageSerializers, useStorage } from '@vueuse/core'
import { computed, ref, watch } from 'vue'

// global
// 主题只有三档:跟随系统 / 亮色 / 暗色。亮色 = daisyUI 的 emerald,暗色 = forest;
// 不再有主题列表和自定义主题。默认跟随系统(对齐上游 v0.1.509)。
export type ThemeMode = 'system' | 'light' | 'dark'
export const THEME_MODES: ThemeMode[] = ['system', 'light', 'dark']
export const LIGHT_THEME = 'emerald'
export const DARK_THEME = 'forest'
export const themeMode = useStorage<ThemeMode>('config/theme-mode', 'system')
export const theme = computed(() => {
  if (themeMode.value === 'dark') return DARK_THEME
  if (themeMode.value === 'system' && isPreferredDark.value) return DARK_THEME
  return LIGHT_THEME
})

// 「跟随系统」是独立于具体语种的偏好值；旧安装里已保存的 zh-CN / en-US / zh-TW 仍按手动选择处理。
export const LANGUAGE_SYSTEM = 'system' as const
export const systemLanguage = ref<LANG>(detectDefaultLanguage(navigator.language))
const languagePreferenceStorage = useStorage<string>('config/language', LANGUAGE_SYSTEM)
export const languagePreference = computed({
  get: () => languagePreferenceStorage.value || LANGUAGE_SYSTEM,
  set: (value: string) => {
    languagePreferenceStorage.value = value === LANGUAGE_SYSTEM ? LANGUAGE_SYSTEM : value
  },
})
export const language = computed<LANG>({
  get: () => {
    const preference = languagePreference.value
    if (preference !== LANGUAGE_SYSTEM && Object.values(LANG).includes(preference as LANG)) {
      return preference as LANG
    }
    return systemLanguage.value
  },
  set: (value: LANG) => {
    languagePreference.value = value
  },
})
// 首次进面板侧边栏默认展开(窄屏仍强制折叠,见下方 isMiddleScreen)
export const isSidebarCollapsedConfig = useStorage('config/is-sidebar-collapsed', false)
// 左侧栏下方显示什么:off 都不显示 / hardware 硬件负载 / network 网络状态 / both 两个都显示(默认)
export type SidebarDisplay = 'off' | 'hardware' | 'network' | 'both'
const sidebarDisplayConfig = useStorage<string>('config/sidebar-display', 'both')
export const sidebarDisplay = computed<SidebarDisplay>({
  get: () => {
    const value = sidebarDisplayConfig.value
    return value === 'off' || value === 'network' || value === 'hardware' ? value : 'both'
  },
  set: (value) => {
    sidebarDisplayConfig.value = value
  },
})
// 概览「每日流量」的「统计直连流量」开关:关掉后走内置直连出站的流量不计入(服务端查询时扣掉,库里数据不动)
export const trafficCountDirect = useStorage('config/traffic-count-direct', true)
export const isSidebarCollapsed = computed({
  get: () => {
    if (isMiddleScreen.value) {
      return true
    }

    return isSidebarCollapsedConfig.value
  },
  set: (value) => {
    isSidebarCollapsedConfig.value = value
  },
})
const fontConfig = useStorage<FONTS>('config/font', FONTS.MI_SANS)
export const font = computed({
  get: () => {
    const mode = import.meta.env.MODE
    if (Object.values(FONTS).includes(mode as FONTS)) {
      return mode as FONTS
    }
    // 对齐上游 v0.1.488:上游把面板字体固定成 SystemUI(`config/font` 存着但取的时候永远返回
    // "SystemUI"),设置里也没有字体选项,发布包里更没有任何 MiSans / Sarasa / PingFang / Fira 的
    // 字体资源。main 原来默认 MiSans,于是同一段文字比上游窄将近 9%(概览日期 74px vs 81px),
    // 整个面板的字宽都对不上。这里跟着上游走系统字体;`build:misans-only` 这类显式模式仍然可用。
    return FONTS.SYSTEM_UI
  },
  set: (val) => {
    fontConfig.value = val
  },
})
export const emoji = useStorage<EMOJIS>(
  'config/emoji',
  IS_APPLE_DEVICE ? EMOJIS.TWEMOJI : EMOJIS.NOTO_COLOR_EMOJI,
)
export const customBackgroundURL = useStorage('config/custom-background-image', '')
export const customBackgroundEnabled = useStorage('config/custom-background-enabled', true)
// 背景显示调节(对齐上游 v0.1.530):透明度 0~100,毛玻璃 0~40,亮/暗主题遮罩 0~90。
// 旧版 dashboard-transparent 默认 90;530 改成 80,并新增背景透明度与两种主题遮罩。
export const BACKGROUND_OPACITY_DEFAULT = 80
export const FOREGROUND_OPACITY_DEFAULT = 80
export const BLUR_INTENSITY_DEFAULT = 10
export const BACKGROUND_MASK_LIGHT_DEFAULT = 20
export const BACKGROUND_MASK_DARK_DEFAULT = 60
const BACKGROUND_MASK_MAX = 90
const clampNumberSetting = (value: unknown, fallback: number, min: number, max: number) => {
  const numeric = Number(value)
  return Number.isFinite(numeric) ? Math.min(max, Math.max(min, Math.round(numeric))) : fallback
}
const dashboardTransparentConfig = useStorage('config/dashboard-transparent', FOREGROUND_OPACITY_DEFAULT)
export const dashboardTransparent = computed({
  get: () => clampNumberSetting(dashboardTransparentConfig.value, FOREGROUND_OPACITY_DEFAULT, 0, 100),
  set: (value: number) => {
    dashboardTransparentConfig.value = clampNumberSetting(value, FOREGROUND_OPACITY_DEFAULT, 0, 100)
  },
})
const backgroundOpacityConfig = useStorage('config/background-opacity', BACKGROUND_OPACITY_DEFAULT)
export const backgroundOpacity = computed({
  get: () => clampNumberSetting(backgroundOpacityConfig.value, BACKGROUND_OPACITY_DEFAULT, 0, 100),
  set: (value: number) => {
    backgroundOpacityConfig.value = clampNumberSetting(value, BACKGROUND_OPACITY_DEFAULT, 0, 100)
  },
})
const backgroundMaskLightConfig = useStorage('config/background-mask-light', BACKGROUND_MASK_LIGHT_DEFAULT)
export const backgroundMaskLight = computed({
  get: () =>
    clampNumberSetting(backgroundMaskLightConfig.value, BACKGROUND_MASK_LIGHT_DEFAULT, 0, BACKGROUND_MASK_MAX),
  set: (value: number) => {
    backgroundMaskLightConfig.value = clampNumberSetting(value, BACKGROUND_MASK_LIGHT_DEFAULT, 0, BACKGROUND_MASK_MAX)
  },
})
const backgroundMaskDarkConfig = useStorage('config/background-mask-dark', BACKGROUND_MASK_DARK_DEFAULT)
export const backgroundMaskDark = computed({
  get: () => clampNumberSetting(backgroundMaskDarkConfig.value, BACKGROUND_MASK_DARK_DEFAULT, 0, BACKGROUND_MASK_MAX),
  set: (value: number) => {
    backgroundMaskDarkConfig.value = clampNumberSetting(value, BACKGROUND_MASK_DARK_DEFAULT, 0, BACKGROUND_MASK_MAX)
  },
})
const blurIntensityConfig = useStorage('config/blur-intensity', BLUR_INTENSITY_DEFAULT)
export const blurIntensity = computed({
  get: () => clampNumberSetting(blurIntensityConfig.value, BLUR_INTENSITY_DEFAULT, 0, 40),
  set: (value: number) => {
    blurIntensityConfig.value = clampNumberSetting(value, BLUR_INTENSITY_DEFAULT, 0, 40)
  },
})
export const resetBackgroundDisplaySettings = () => {
  backgroundOpacity.value = BACKGROUND_OPACITY_DEFAULT
  dashboardTransparent.value = FOREGROUND_OPACITY_DEFAULT
  blurIntensity.value = BLUR_INTENSITY_DEFAULT
  backgroundMaskLight.value = BACKGROUND_MASK_LIGHT_DEFAULT
  backgroundMaskDark.value = BACKGROUND_MASK_DARK_DEFAULT
}
// 全局圆角基数(px):对齐上游默认 16。字段/选择器 = 本值,卡片 = +1,面板 = +2,见 App.vue 的 appStyles。
// 上游把存储键从 config/global-radius 换成 config/corner-radius:旧键里存的 15 / 16 都是旧默认值,
// 迁移时一律回到 16;其余自定义值按 0~50 夹取后沿用。
const DEFAULT_CORNER_RADIUS = 16
const MAX_CORNER_RADIUS = 50
const clampCornerRadius = (value: number) =>
  Number.isFinite(value)
    ? Math.min(MAX_CORNER_RADIUS, Math.max(0, Math.round(value)))
    : DEFAULT_CORNER_RADIUS
const legacyCornerRadius = (() => {
  try {
    return Number(localStorage.getItem('config/global-radius') ?? NaN)
  } catch {
    return NaN
  }
})()
const cornerRadiusConfig = useStorage(
  'config/corner-radius',
  legacyCornerRadius === 15 || legacyCornerRadius === 16
    ? DEFAULT_CORNER_RADIUS
    : clampCornerRadius(legacyCornerRadius),
)
export const globalRadius = computed({
  get: () => clampCornerRadius(cornerRadiusConfig.value),
  set: (value: number) => {
    cornerRadiusConfig.value = clampCornerRadius(value)
  },
})
export const autoUpgrade = useStorage('config/auto-upgrade', false)
export const checkUpgradeCore = useStorage('config/check-upgrade-core', true)
export const autoUpgradeCore = useStorage('config/auto-upgrade-core', false)
export const swipeInPages = useStorage('config/swipe-in-pages', true)
export const disablePullToRefresh = useStorage('config/disable-pull-to-refresh', true)
export const displayAllFeatures = useStorage('config/display-all-features', false)
export const scrollAnimationEffect = useStorage('config/scroll-animation-effect', true)
export const IPInfoAPI = useStorage<string>('config/geoip-info-api', IP_INFO_API.NETCOFFEE)
// 旧版本存过 ip.sb / ipwho.is / ipapi.is:这些来源已下线,读到就改回 Net.Coffee(同步执行,避免下拉框先显示空白)
watch(
  IPInfoAPI,
  (value) => {
    if (value !== IP_INFO_API.NETCOFFEE) IPInfoAPI.value = IP_INFO_API.NETCOFFEE
  },
  { immediate: true, flush: 'sync' },
)
export const autoDisconnectIdleUDP = useStorage('config/auto-disconnect-idle-udp', false)
export const autoDisconnectIdleUDPTime = useStorage('config/auto-disconnect-idle-udp-time', 300)

// overview
export const autoIPCheck = useStorage('config/auto-ip-check', true)
export const autoConnectionCheck = useStorage('config/auto-connection-check', true)
const defaultOverviewCardOrder: { card: OVERVIEW_CARD; visible: boolean }[] = [
  {
    card: OVERVIEW_CARD.ChartsCard,
    visible: true,
  },
  {
    card: OVERVIEW_CARD.NetworkCard,
    visible: true,
  },
  {
    card: OVERVIEW_CARD.ProviderTrafficOverview,
    visible: true,
  },
  {
    card: OVERVIEW_CARD.TopologyCharts,
    visible: true,
  },
  {
    card: OVERVIEW_CARD.ConnectionHistory,
    visible: true,
  },
  {
    card: OVERVIEW_CARD.RuleHitCountCard,
    visible: true,
  },
]

export const overviewCardOrder = useStorage<{ card: OVERVIEW_CARD; visible: boolean }[]>(
  'config/overview-card-order',
  defaultOverviewCardOrder,
)

// 确保所有卡片都在配置中，缺失的卡片添加到末尾
const allCardTypes = Object.values(OVERVIEW_CARD)
const existingCardTypes = new Set(overviewCardOrder.value.map((item) => item.card))
const missingCards = allCardTypes.filter((card) => !existingCardTypes.has(card))

if (missingCards.length > 0) {
  const newCards = missingCards.map((card) => ({
    card,
    visible: true,
  }))
  overviewCardOrder.value = [...overviewCardOrder.value, ...newCards]
}

// proxies
export const collapseGroupMap = useStorage<Record<string, boolean>>('config/collapse-group-map', {})
// 代理组分几列(GitHub #10:策略组多了单列要翻很久)。PC 端最多 3 列、手机端最多 2 列,各存一份,
// 按当前设备取用(对齐上游 v0.1.378)。老设置 config/two-columns 是个开关,第一次读到时按它换算,
// 老用户的 PC 布局不会突然变
const legacyTwoColumnProxyGroup = useStorage('config/two-columns', false)
const clampColumns = (value: number, max: number) => Math.min(max, Math.max(1, Math.trunc(value) || 1))
const proxyGroupColumnsPCRaw = useStorage<number>(
  'config/proxy-group-columns',
  legacyTwoColumnProxyGroup.value ? 2 : 1,
)
const proxyGroupColumnsMobileRaw = useStorage<number>('config/proxy-group-columns-mobile', 1)
export const proxyGroupColumnsPC = computed({
  get: () => clampColumns(proxyGroupColumnsPCRaw.value, 3),
  set: (value: number) => {
    proxyGroupColumnsPCRaw.value = clampColumns(value, 3)
  },
})
export const proxyGroupColumnsMobile = computed({
  get: () => clampColumns(proxyGroupColumnsMobileRaw.value, 2),
  set: (value: number) => {
    proxyGroupColumnsMobileRaw.value = clampColumns(value, 2)
  },
})
// 当前设备实际用哪个设置:窄屏(手机)用手机的列数,否则用 PC 的
export const proxyGroupColumnsCurrent = computed(() =>
  isMiddleScreen.value ? proxyGroupColumnsMobile.value : proxyGroupColumnsPC.value,
)
export const speedtestUrl = useStorage<string>('config/speedtest-url', TEST_URL)
// 内置直连出站用的测速地址(见 constant/index.ts 的说明)
export const directTestUrl = useStorage<string>('config/direct-test-url', DIRECT_TEST_URL)
export const independentLatencyTest = useStorage('config/independent-latency-test', false)
export const speedtestTimeout = useStorage<number>('config/speedtest-timeout', 5000)
// 可接受的测速状态码(来自档案 testExpectedStatus,写法 200-399 / 204):测速时随 jobs 交给后端判
export const speedtestExpectedStatus = useStorage<string>('config/speedtest-expected-status', '')
export const proxySortType = useStorage<PROXY_SORT_TYPE>(
  'config/proxy-sort-type',
  PROXY_SORT_TYPE.LATENCY_ASC,
)
// 旧 main 把错误的 defaultsort 默认值写进了浏览器 localStorage；511/462 默认是延迟升序。
// 升级后一次性纠正旧的 defaultsort，用户之后手动选择“按配置排序”仍会正常保存。
if (typeof window !== 'undefined') {
  const migratedKey = 'config/proxy-sort-type-default-fixed'
  if (!window.localStorage.getItem(migratedKey)) {
    if (proxySortType.value === PROXY_SORT_TYPE.DEFAULT) {
      proxySortType.value = PROXY_SORT_TYPE.LATENCY_ASC
    }
    window.localStorage.setItem(migratedKey, '1')
  }
}
export const automaticDisconnection = useStorage('config/automatic-disconnection', true)
export const truncateProxyName = useStorage('config/truncate-proxy-name', true)
export const proxyPreviewType = useStorage('config/proxy-preview-type', PROXY_PREVIEW_TYPE.DOTS)
export const hideUnavailableProxies = useStorage('config/hide-unavailable-proxies', false)
export const lowLatency = useStorage('config/low-latency', 500)
export const mediumLatency = useStorage('config/medium-latency', 1000)
// 带宽(Mbps)着色阈值:≤ poor 红,≤ adequate 橙,更高为绿
export const bandwidthPoorThreshold = useStorage('config/bandwidth-poor-threshold', 5)
export const bandwidthAdequateThreshold = useStorage('config/bandwidth-adequate-threshold', 20)
// CPU 负载着色阈值(%):低于 low 绿,低于 medium 橙,更高红;默认 50 / 90(与上游 v0.1.413 一致)
const CPU_LOAD_DEFAULTS = [50, 90]
export const cpuLoadLowThreshold = useStorage('config/cpu-load-low-threshold', CPU_LOAD_DEFAULTS[0])
export const cpuLoadMediumThreshold = useStorage(
  'config/cpu-load-medium-threshold',
  CPU_LOAD_DEFAULTS[1],
)
const clampInt = (value: number, min: number, max: number) =>
  Math.min(max, Math.max(min, Math.round(value)))
// 读出来时保证 0 ≤ low < medium ≤ 100;存的值不合法(被手改过)就退回默认
export const cpuLoadThresholds = computed<[number, number]>(() => {
  const medium = clampInt(
    Number.isFinite(cpuLoadMediumThreshold.value) ? cpuLoadMediumThreshold.value : CPU_LOAD_DEFAULTS[1],
    1,
    100,
  )
  const low = clampInt(
    Number.isFinite(cpuLoadLowThreshold.value) ? cpuLoadLowThreshold.value : CPU_LOAD_DEFAULTS[0],
    0,
    medium - 1,
  )
  return [low, medium]
})
export const setCpuLoadThreshold = (index: 0 | 1, value: number) => {
  if (!Number.isFinite(value)) return
  const [low, medium] = cpuLoadThresholds.value
  if (index === 0) cpuLoadLowThreshold.value = clampInt(value, 0, medium - 1)
  else cpuLoadMediumThreshold.value = clampInt(value, low + 1, 100)
}
// 节点评分着色/分档阈值(分):低于 poor 为「较低」红,低于 fair 为「一般」橙,更高为「优秀」绿;默认 30 / 80(与上游 v0.1.486 一致)
// 上游 v0.1.494 把「评分较高」的阈值从 80 降到 70(30 分以下较低、70 分以上较高)
const NODE_SCORE_DEFAULTS = [30, 70]
export const nodeScorePoorThreshold = useStorage('config/node-score-poor-threshold', NODE_SCORE_DEFAULTS[0])
export const nodeScoreFairThreshold = useStorage('config/node-score-fair-threshold', NODE_SCORE_DEFAULTS[1])
// 读出来时保证 0 ≤ poor < fair ≤ 100;存的值不合法(被手改过)就退回默认
export const nodeScoreThresholds = computed<[number, number]>(() => {
  const rawFair = Number(nodeScoreFairThreshold.value)
  const fair = clampInt(Number.isFinite(rawFair) ? rawFair : NODE_SCORE_DEFAULTS[1], 1, 100)
  const rawPoor = Number(nodeScorePoorThreshold.value)
  const poor = clampInt(Number.isFinite(rawPoor) ? rawPoor : NODE_SCORE_DEFAULTS[0], 0, fair - 1)
  return [poor, fair]
})
export const setNodeScoreThreshold = (index: 0 | 1, value: number) => {
  if (!Number.isFinite(value)) return
  const [poor, fair] = nodeScoreThresholds.value
  if (index === 0) nodeScorePoorThreshold.value = clampInt(value, 0, fair - 1)
  else nodeScoreFairThreshold.value = clampInt(value, poor + 1, 100)
}
export const IPv6test = useStorage('config/ipv6-test', false)
export const proxyCardSize = useStorage<PROXY_CARD_SIZE>(
  'config/proxy-card-size',
  PROXY_CARD_SIZE.LARGE,
)
// 默认宽度从 145 改成 155 后换了新键:旧键里存的如果是旧默认值(145 / 130),说明用户没自己调过,
// 直接按当前卡片大小取新默认;其余数值是用户手调的,原样沿用
const LEGACY_MIN_CARD_WIDTHS = [145, 130]
const legacyMinCardWidth = localStorage.getItem('config/min-proxy-card-width')
export const minProxyCardWidth = useStorage<number>(
  'config/node-card-min-width',
  legacyMinCardWidth === null ||
    !Number.isFinite(Number(legacyMinCardWidth)) ||
    LEGACY_MIN_CARD_WIDTHS.includes(Number(legacyMinCardWidth))
    ? getMinCardWidth(proxyCardSize.value)
    : Number(legacyMinCardWidth),
)
export const manageHiddenGroup = useStorage('config/manage-hidden-group-mode', false)

export const displayGlobalByMode = useStorage('config/display-global-by-mode', false)
export const customGlobalNode = useStorage('config/custom-global-node-name', GLOBAL)

export const proxyGroupIconSize = useStorage('config/proxy-group-icon-size', 24)
export const proxyGroupIconMargin = useStorage('config/proxy-group-icon-margin', 6)
export const useLargeProxyGroupIcon = useStorage('config/use-large-proxy-group-icon', false)
// 策略 / 节点两个页签的组卡片到底用哪套标题:上游 v0.1.462 / v0.1.509 都是
// `!isMobile || useLargeProxyGroupIcon`——桌面端恒用大图标,只有窄屏才看设置里那个开关。
// 设置项本身照旧保留、照旧读写同一条 localStorage,只是不再决定桌面端的布局。
export const largeProxyGroupIcon = computed(
  () => !isMiddleScreen.value || useLargeProxyGroupIcon.value,
)
export const iconReflectList = useStorage<
  {
    icon: string
    name: string
    uuid: string
  }[]
>('config/icon-reflect-list', [])
export const groupProxiesByProvider = useStorage('config/group-proxies-by-provider', true)
export const useSmartGroupSort = useStorage('config/use-smart-group-sort', false)
export const providerProxyCategoryFeatureEnabled = useStorage(
  'config/provider-proxy-category-feature-enabled',
  true,
)
export const providerProxyCategoryWildcard = useStorage(
  'config/provider-proxy-category-wildcard',
  '',
)
export const providerProxyCategoryEnabled = useStorage(
  'config/provider-proxy-category-enabled',
  false,
)
export const providerProxyCategoryWildcardMap = useStorage<Record<string, string>>(
  'config/provider-proxy-category-wildcard-map',
  {},
)
export const providerProxyCategoryEnabledMap = useStorage<Record<string, boolean>>(
  'config/provider-proxy-category-enabled-map',
  {},
)
export const providerProxyCategoryCollapseMap = useStorage<Record<string, boolean>>(
  'config/provider-proxy-category-collapse-map',
  {},
)
export const providerProxyCategoryControlsCollapsedMap = useStorage<Record<string, boolean>>(
  'config/provider-proxy-category-controls-collapsed-map',
  {},
)
export const providerProxyCategoryOrderMap = useStorage<Record<string, string[]>>(
  'config/provider-proxy-category-order-map',
  {},
)
export const groupTestUrls = useStorage<
  {
    name: string
    url: string
    uuid: string
  }[]
>('config/group-test-urls', [])

// connections
// 511:PC 与手机默认都用卡片视图,各存各的;连接页和排序只读下面按屏幕宽度取值的 useConnectionCard
export const useConnectionCardPC = useStorage('config/use-connection-card', true)
export const useConnectionCardMobile = useStorage('config/use-connection-card-mobile', true)
export const useConnectionCard = computed(() =>
  isMiddleScreen.value ? useConnectionCardMobile.value : useConnectionCardPC.value,
)
export const proxyChainDirection = useStorage(
  'config/proxy-chain-direction',
  PROXY_CHAIN_DIRECTION.NORMAL,
)
export const tableSize = useStorage<TABLE_SIZE>('config/connecticon-table-size', TABLE_SIZE.SMALL)
export const tableWidthMode = useStorage('config/table-width-mode', TABLE_WIDTH_MODE.AUTO)
// 表格列与卡片布局的存储对齐上游 v0.1.423:
// - 表格列:旧键 config/connection-table-columns(含「关闭」列)迁到 -v2,「关闭」列固定在最左、不进列设置
// - 卡片布局:旧键 config/connection-card-layout(-v2) 是「每行一个列表」,新键 -v3 / -mobile 是「每行三列」,
//   电脑端与手机端各存各的;读不到新键时从旧键换算
const OLD_DEFAULT_TABLE_COLUMNS =
  '["close","sourceIP","chains","host","dlSpeed","ulSpeed","dl","ul","connectTime"]'
const OLD_DEFAULT_CARD_LAYOUTS = [
  '[["sourceIP","outbound","host"],["connectTime","dlSpeed","ulSpeed"]]',
  '[["sourceIP","host","connectTime"],["chains","dlSpeed","ulSpeed"],["type","dl","ul"]]',
]
const objectStorage = { serializer: StorageSerializers.object }
const tableColumnsV1 = useStorage<unknown>('config/connection-table-columns', null, undefined, objectStorage)
const tableColumnsV2 = useStorage<unknown>('config/connection-table-columns-v2', null, undefined, objectStorage)
const cardLayoutV1 = useStorage<unknown>('config/connection-card-layout', null, undefined, objectStorage)
const cardLayoutV2 = useStorage<unknown>('config/connection-card-layout-v2', null, undefined, objectStorage)
const cardLayoutPC = useStorage<unknown>('config/connection-card-layout-v3', null, undefined, objectStorage)
const cardLayoutMobile = useStorage<unknown>('config/connection-card-layout-mobile', null, undefined, objectStorage)

const VALID_COLUMNS = new Set<string>(Object.values(CONNECTIONS_TABLE_ACCESSOR_KEY))
const normalizeTableColumns = (value: unknown) =>
  Array.isArray(value)
    ? (value.filter(
        (key) => key !== CONNECTIONS_TABLE_ACCESSOR_KEY.Close && VALID_COLUMNS.has(key),
      ) as CONNECTIONS_TABLE_ACCESSOR_KEY[])
    : []
const normalizeCardColumn = (value: unknown) =>
  Array.isArray(value)
    ? (value.filter(
        (key) =>
          key === TARGET_ROUTING_COLUMN ||
          (key !== CONNECTIONS_TABLE_ACCESSOR_KEY.Close && VALID_COLUMNS.has(key)),
      ) as ConnectionCardColumn[])
    : []

export const connectionTableColumns = computed<CONNECTIONS_TABLE_ACCESSOR_KEY[]>({
  get() {
    const old = tableColumnsV1.value
    const source =
      tableColumnsV2.value ?? (JSON.stringify(old) === OLD_DEFAULT_TABLE_COLUMNS ? null : old)
    const columns = normalizeTableColumns(source ?? DEFAULT_CONNECTION_TABLE_COLUMNS)
    return columns.length ? columns : DEFAULT_CONNECTION_TABLE_COLUMNS
  },
  set(value) {
    tableColumnsV2.value = value
  },
})

export const connectionCardLines = computed<ConnectionCardRow[]>({
  get() {
    const stored = isMiddleScreen.value ? cardLayoutMobile.value : cardLayoutPC.value
    if (Array.isArray(stored) && stored.length) {
      return stored.map((row) => [
        normalizeCardColumn(row?.[0]),
        normalizeCardColumn(row?.[1]),
        normalizeCardColumn(row?.[2]),
      ])
    }
    if (isMiddleScreen.value) return DEFAULT_CONNECTION_CARD_MOBILE
    const old = cardLayoutV2.value ?? cardLayoutV1.value
    if (
      !Array.isArray(old) ||
      !old.length ||
      OLD_DEFAULT_CARD_LAYOUTS.includes(JSON.stringify(old))
    ) {
      return DEFAULT_CONNECTION_CARD_PC
    }
    const rows = old.flatMap((line) => {
      const keys = normalizeCardColumn(line)
      const chunks: ConnectionCardRow[] = []
      for (let i = 0; i < keys.length; i += 3) {
        const [first, second, third] = keys.slice(i, i + 3)
        chunks.push([[first], third ? [second] : [], third ? [third] : second ? [second] : []])
      }
      return chunks
    })
    return rows.length ? rows : [[[], [], []]]
  },
  set(value) {
    if (isMiddleScreen.value) cardLayoutMobile.value = value
    else cardLayoutPC.value = value
  },
})

export const sourceIPLabelList = useStorage<SourceIPLabel[]>('config/source-ip-label-list', [])

// rules

// logs
export const logSearchHistory = useStorage<string[]>('config/log-search-history', [])

// settings visibility
// 使用扁平结构，key 格式为 "大设置项.小设置项" 或 "大设置项"（仅大设置项）
// 默认所有项都可见，只有隐藏的项才会记录在此对象中
export const hiddenSettingsItems = useStorage<Record<string, boolean>>(
  'config/hidden-settings-items',
  {},
)

// settings menu order
// 存储设置菜单项的顺序
export const settingsMenuOrder = useStorage<SETTINGS_MENU_KEY[]>('config/settings-menu-order', [
  SETTINGS_MENU_KEY.general,
  SETTINGS_MENU_KEY.overview,
  SETTINGS_MENU_KEY.backend,
  SETTINGS_MENU_KEY.proxies,
  SETTINGS_MENU_KEY.connections,
])
