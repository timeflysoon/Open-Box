<template>
  <!-- 代理页「订阅」页签的卡片,样子对齐 zashboard 的 provider 卡片:点卡片展开这条订阅的
       节点列表,折叠时是一排圆点;右上角测延迟 / 刷新订阅 / 去编辑。编辑和删除有后果,
       留在订阅设置页做,这里只把人带过去。 -->
  <CollapseCard
    :name="subscription.name"
    :content-scrollable="false"
    :class="subscription.enabled === false && 'card-inactive'"
  >
    <template v-slot:title>
      <div class="flex flex-col gap-1">
        <div class="flex items-center justify-between gap-2 max-md:flex-wrap">
          <div
            class="flex min-w-0 flex-1 items-center gap-2 overflow-hidden"
            :class="(editable || deletable || toggleable) && 'max-md:w-full max-md:basis-full'"
          >
            <!-- 订阅管理页可拖拽排序:把手放在标题最左;点它不要把卡片展开 -->
            <Bars3Icon
              v-if="sortable"
              class="drag-handle text-base-content/40 h-4 w-4 shrink-0 cursor-move"
              @click.stop
            />
            <!-- 字号和「节点」页签里节点组卡片的标题一致:名字 text-base,附注 text-xs -->
            <div
              ref="titleRowRef"
              class="relative flex min-w-0 flex-1 items-center gap-1 overflow-hidden"
            >
              <span
                ref="nameSizerRef"
                aria-hidden="true"
                class="subscription-title-measure text-base"
              >{{ subscription.name }}</span>
              <span
                ref="nameElRef"
                class="item-title min-w-0 truncate text-base"
                :style="nameElStyle"
                :title="subscription.name"
              >{{ subscription.name }}</span>
              <!-- 来源徽标:登录账号 / 订阅链接 / 手动节点,与 v0.1.378 一致 -->
              <span class="badge badge-ghost badge-sm shrink-0 whitespace-nowrap">{{ $t(sourceKindKey) }}</span>
              <span class="text-base-content/60 shrink-0 text-xs whitespace-nowrap tabular-nums">({{ countText }})</span>
              <!-- 订阅整体评分(与上游 v0.1.510 一致):覆盖率不足 80% 且不是沿用的旧分就不显示;悬停给等级/上次评分说明 -->
              <span
                v-if="scoreInfo"
                class="ml-1 shrink-0 text-sm font-semibold whitespace-nowrap tabular-nums"
                :class="scoreInfo.color"
                v-tip="scoreInfo.tip"
                data-subscription-score
              >{{ scoreInfo.score }}<span class="ml-0.5 text-xs font-normal">{{ $t('qualityPoints') }}</span></span>
              <!-- 订阅记的节点比运行中的内核加载的多(内核不支持的协议、或还没重启):给个提示,不说"内核里没有节点" -->
              <span
                v-if="noProxyOutbound"
                class="badge badge-error badge-soft badge-sm ml-1 shrink-0 whitespace-nowrap"
                data-subscription-no-proxy-outbound
                v-tip="$t('subscriptionNoProxyOutboundTip')"
              >{{ $t('subscriptionNoProxyOutboundBadge') }}</span>
              <span
                v-if="unloadedCount > 0 && allProxies.length > 0"
                v-tip="$t('subscriptionUnloadedNodesTip', { total: subscription.nodeCount, loaded: allProxies.length, unloaded: unloadedCount })"
                class="badge badge-warning badge-outline badge-sm shrink-0 whitespace-nowrap"
              >{{ $t('subscriptionUnloadedNodesBadge', { count: unloadedCount }) }}</span>
              <span
                v-if="subscription.enabled === false"
                class="badge badge-outline badge-sm shrink-0"
              >{{ $t('subscriptionDisabledBadge') }}</span>
            </div>
          </div>
          <!-- 右边:一排按钮 -->
          <div class="flex shrink-0 items-center app-inline-gap max-md:ml-auto">
            <!-- 启用 / 停用:停用的订阅节点不进内核(重启内核生效),订阅记录和节点池都留着 -->
            <button
              v-if="toggleable"
              type="button"
              class="btn btn-ghost btn-square btn-sm z-30"
              :class="subscription.enabled !== false && 'text-success'"
              v-tip="$t('subscriptionEnabledToggle')"
              :aria-label="$t('subscriptionEnabledToggle')"
              @click.stop="$emit('toggle', subscription.enabled === false)"
            >
              <PowerIcon class="h-4 w-4" />
            </button>
            <button
              type="button"
              class="btn btn-ghost btn-square btn-sm z-30"
              v-tip="$t('proxiesSubscriptionLatencyTest')"
              :aria-label="$t('proxiesSubscriptionLatencyTest')"
              :disabled="!allProxies.length && !subscription.nodeCount"
              @click.stop="handleLatencyTest"
            >
              <span
                v-if="isLatencyTesting"
                class="loading loading-spinner loading-xs"
              ></span>
              <BoltIcon class="h-4 w-4" />
            </button>
            <button
              type="button"
              class="btn btn-ghost btn-square btn-sm z-30"
              v-tip="$t('refreshSubscription')"
              :aria-label="$t('refreshSubscription')"
              :disabled="refreshing"
              @click.stop="$emit('refresh')"
            >
              <ArrowPathIcon :class="['h-4 w-4', refreshing && 'animate-spin']" />
            </button>
            <button
              v-if="editable"
              type="button"
              class="btn btn-ghost btn-square btn-sm z-30"
              v-tip="$t('subscriptionEditTitle')"
              :aria-label="$t('subscriptionEditTitle')"
              @click.stop="$emit('edit')"
            >
              <PencilSquareIcon class="h-4 w-4" />
            </button>
            <!-- 删除只在订阅管理页给;代理页的卡片是只读入口 -->
            <button
              v-if="deletable"
              type="button"
              class="btn btn-ghost btn-square btn-sm z-30 hover:text-error"
              v-tip="$t('delete')"
              :aria-label="$t('delete')"
              @click.stop="$emit('delete')"
            >
              <TrashIcon class="h-4 w-4" />
            </button>
          </div>
        </div>
        <!-- 第二行:左边「更新于 … · 每天 04:00 自动更新」,右边流量用量 / 到期 + 进度条 -->
        <div class="text-base-content/60 flex items-start justify-between gap-3 text-xs">
          <div class="min-w-0 truncate text-left">
            {{ $t('updated') }} {{ updatedAtText }}<template v-if="scheduleText"> · {{ scheduleText }}</template><template v-if="subscription.account?.planName"> · {{ subscription.account.planName }}</template>
          </div>
          <div
            v-if="usageInfo"
            class="flex shrink-0 flex-col items-end gap-1 whitespace-nowrap"
          >
            <div class="flex items-center gap-2">
              <span
                :class="
                  usageInfo.tone === 'warn' ? 'text-warning' : usageInfo.tone === 'error' ? 'text-error' : 'text-base-content/70'
                "
              >{{ usageInfo.text }}</span>
              <span
                v-if="usageInfo.expireText"
                :class="usageInfo.expired ? 'text-error' : ''"
              >{{ usageInfo.expireText }}</span>
            </div>
            <progress
              v-if="usageInfo.percent !== null"
              class="progress h-1 max-w-full"
              :class="
                usageInfo.tone === 'error'
                  ? 'progress-error'
                  : usageInfo.tone === 'warn'
                    ? 'progress-warning'
                    : 'progress-success'
              "
              :style="{ width: `${usageInfo.barWidth}px` }"
              :value="usageInfo.percent"
              max="100"
            ></progress>
          </div>
        </div>
      </div>
    </template>
    <template v-slot:preview>
      <ProxyPreview
        v-if="renderProxies.length"
        :nodes="renderProxies"
        :relaxed-dots-spacing="true"
      />
      <div
        v-else-if="kernelLoaded"
        class="text-base-content/50 mt-[var(--app-card-space)] text-sm"
      >
        {{ $t(emptyHintKey) }}
      </div>
    </template>
    <template v-slot:content>
      <ProxyNodeList
        v-if="renderProxies.length"
        :nodes="renderProxies"
        :member-count="renderProxies.length"
      >
        <template #default="{ node, autoScroll }">
          <ProxyNodeCard
            :auto-scroll="autoScroll"
            :name="node"
            :group-name="subscription.name"
          />
        </template>
      </ProxyNodeList>
      <div
        v-else-if="kernelLoaded"
        class="text-base-content/50 text-sm"
      >
        {{ $t(emptyHintKey) }}
      </div>
    </template>
  </CollapseCard>
</template>

<script setup lang="ts">
import type { OpenboxSubscription } from '@/api/openbox'
import CollapseCard from '@/components/common/CollapseCard.vue'
import ProxyNodeCard from '@/components/proxies/ProxyNodeCard.vue'
import ProxyNodeList from '@/components/proxies/ProxyNodeList.vue'
import ProxyPreview from '@/components/proxies/ProxyPreview.vue'
import { useRenderProxies } from '@/composables/renderProxies'
import { getColorForNodeScore, getNodeScoreGrade } from '@/helper'
import { prettyBytesHelper } from '@/helper/utils'
import { loadOpenboxNodeGroups, nodeProviders } from '@/store/openboxSiteSets'
import { loadNodeScores, loadSubscriptionScores, subscriptionScore, useSubscriptionScores } from '@/store/nodeScore'
import { proxiesFilter, proxyMap, proxyNodesLatencyTest } from '@/store/proxies'
import { hideUnavailableProxies } from '@/store/settings'
import { ArrowPathIcon, Bars3Icon, BoltIcon, PencilSquareIcon, PowerIcon, TrashIcon } from '@heroicons/vue/24/outline'
import dayjs from 'dayjs'
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'

const props = defineProps<{
  subscription: OpenboxSubscription
  refreshing?: boolean
  // 编辑按钮只在订阅管理页给(上游代理页的订阅卡片没有)
  editable?: boolean
  deletable?: boolean
  // 显示拖拽把手(订阅管理页的列表用)
  sortable?: boolean
  // 显示启用 / 停用开关(订阅管理页)
  toggleable?: boolean
  // 所有订阅里最大的总流量(字节):进度条按它等比缩短,最大的那条满宽
  maxTotal?: number
}>()

defineEmits<{
  refresh: []
  edit: []
  delete: []
  toggle: [enabled: boolean]
}>()

// 这条订阅的节点 = 内核里正在跑的、归属于它的出站。内核没跑就是空的,卡片上只剩订阅
// 自己记的节点数。
const allProxies = computed(() =>
  [...nodeProviders.value.entries()]
    .filter(([tag, provider]) => provider === props.subscription.name && proxyMap.value[tag])
    .map(([tag]) => tag),
)
const { renderProxies, proxiesCount } = useRenderProxies(allProxies)

// 名字后面的来源徽标:有登录账号 → 登录;有订阅链接 → 订阅;否则是手动添加的节点。
// urlEntries 也算「有订阅链接」:链接全部停用时 url / urls 是空的,但条目还在,不能显示成「节点」
const sourceKindKey = computed(() => {
  const sub = props.subscription
  if (sub.account) return 'subscriptionTabLogin'
  if (sub.url || sub.urls?.length || sub.urlEntries?.length) return 'subscriptionTabSource'
  return 'subscriptionTabNodes'
})

// 关闭了官网直连或订阅链接直连,却没有配置可用代理出口:卡片上给「无出口」胶囊提示(512)。
// 粘贴来源没有官网/订阅链接,不显示;没登录的订阅不看 directWebsite(没有官网地址)。
const noProxyOutbound = computed(() => {
  const sub = props.subscription
  const login = Boolean(sub.account)
  if (!login && !sub.url && !sub.urls?.length && !sub.urlEntries?.length) return false
  const directOff = (login && sub.directWebsite === false) || sub.directSubscription === false
  return directOff && !sub.proxyOutbound?.trim()
})

// 空了的原因:没有节点 / 没测速或都测不通被「隐藏不可用节点」藏光了(没写过滤词时只可能是这个) / 过滤词没匹配上
const emptyHintKey = computed(() => {
  if (props.subscription.enabled === false) return 'proxiesSubscriptionDisabledHint'
  if (!allProxies.value.length) return 'proxiesSubscriptionNoNodes'
  if (hideUnavailableProxies.value && !proxiesFilter.value) return 'proxiesSubscriptionAllHidden'
  return 'proxiesSubscriptionNoMatch'
})
// 内核数据还没拉到(proxyMap 为空)时只显示订阅自己记的节点数,不说"内核里没有节点"
const kernelLoaded = computed(() => Object.keys(proxyMap.value).length > 0)
const countText = computed(() =>
  allProxies.value.length
    ? proxiesCount.value
    : kernelLoaded.value
      ? `0/${props.subscription.nodeCount}`
      : String(props.subscription.nodeCount),
)
// 订阅记的节点数 - 内核已加载的数。只在内核数据拉到、订阅启用时算;停用的订阅本来就不进内核
const unloadedCount = computed(() =>
  kernelLoaded.value && props.subscription.enabled !== false ? Math.max(0, props.subscription.nodeCount - allProxies.value.length) : 0,
)
const updatedAtText = computed(() => dayjs(props.subscription.updatedAt).fromNow())

// 订阅整体评分(上游 v0.1.510 卡片上「58 分」那一段):分数、覆盖率都来自 /api/openbox/node-quality,
// 由 store/nodeScore 的共享缓存和轮询提供。覆盖不足 80% 且不是沿用的旧分就不显示——那时分数不代表现状。
// 颜色/等级按「设置 → 前端面板 → 检测阈值」的节点评分阈值分档,与节点评分卡一致。
const scoreInfo = computed(() => {
  const entry = subscriptionScore(props.subscription.id)
  if (!entry || entry.score === null || !Number.isFinite(entry.score) || (!entry.stale && entry.coverage < 0.8)) return null
  const score = Math.round(entry.score)
  const grade = getNodeScoreGrade(entry.score)
  const gradeText = t(grade ? `qualityGrade_${grade}` : `qualityGrade_${entry.grade}`)
  const tip = entry.stale
    ? entry.scoreAt
      ? `${t('qualityPreviousScore')} · ${dayjs(entry.scoreAt).format('YYYY-MM-DD HH:mm')}`
      : t('qualityPreviousScore')
    : entry.provisional
      ? `${gradeText} · ${t('qualityProvisional')} — ${t('qualityProvisionalTip')}`
      : gradeText
  return { score, color: getColorForNodeScore(entry.score, entry.stale), tip }
})

// 定期更新的计划,写成一句:每天 04:00 自动更新 / 每 3 天 04:00 自动更新 / 每 6 小时自动更新
const { t } = useI18n()
const scheduleText = computed(() => {
  const plan = props.subscription.autoUpdate
  if (!plan || !plan.enabled) return ''
  if (plan.mode === 'hours') return t('subscriptionAutoUpdateHourly', { hours: plan.hours || 6 })
  const time = `${String(plan.hour).padStart(2, '0')}:00`
  return plan.days > 1
    ? t('subscriptionAutoUpdateEvery', { days: plan.days, time })
    : t('subscriptionAutoUpdateDaily', { time })
})

// 机场在订阅响应头里给的流量用量 / 到期时间(服务端刷新订阅时记下来,放在 subscription.usage)。
// 字段都可能缺:总量缺就只显示「已用」,没有进度条;到期缺就不显示到期。
const formatBytes = (value: number) => prettyBytesHelper(Math.max(0, value), { maximumFractionDigits: 1 })
const BAR_FULL_WIDTH = 320
const usageInfo = computed(() => {
  const usage = props.subscription.usage
  if (!usage) return null
  const used = (usage.upload ?? 0) + (usage.download ?? 0)
  const hasUsed = usage.upload !== null || usage.download !== null
  const total = usage.total && usage.total > 0 ? usage.total : null
  const percent = total ? Math.min(100, Math.round((used / total) * 100)) : null
  const tone = percent === null ? 'normal' : percent >= 100 ? 'error' : percent >= 90 ? 'warn' : 'normal'
  const text = total
    ? t('subscriptionUsage', { used: formatBytes(used), total: formatBytes(total), left: formatBytes(total - used) })
    : hasUsed
      ? t('subscriptionUsageNoTotal', { used: formatBytes(used) })
      : ''
  const expire = usage.expire && usage.expire > 0 ? usage.expire : null
  const expired = expire !== null && expire * 1000 < Date.now()
  const expireText =
    expire === null
      ? ''
      : expired
        ? t('subscriptionExpired', { date: dayjs(expire * 1000).format('YYYY-MM-DD') })
        : t('subscriptionExpireAt', {
            date: dayjs(expire * 1000).format('YYYY-MM-DD'),
            left: dayjs(expire * 1000).fromNow(true),
          })
  if (!text && !expireText) return null
  const barWidth =
    total && props.maxTotal && props.maxTotal > 0
      ? Math.max(40, Math.round((Math.min(total, props.maxTotal) / props.maxTotal) * BAR_FULL_WIDTH))
      : BAR_FULL_WIDTH
  return { text, percent, tone, expireText, expired, barWidth }
})

// 521:标题行优先保障订阅名称的显示宽度。用隐藏的 sizer 量名称自然宽,
// 给名称 span 设 minWidth=min(自然宽,64px);窄屏时操作按钮那行才单独换行占满。
// 上游 521 同时会在空间不足时隐藏多 WAN 出口胶囊,那属于例外 H(多 WAN 出口管理),
// 这里不引入任何多 WAN 字段/UI,只保留通用的名称宽度保护。
const NAME_FLOOR_PX = 64
const titleRowRef = ref<HTMLElement>()
const nameSizerRef = ref<HTMLElement>()
const nameElRef = ref<HTMLElement>()
const nameFloorPx = ref(0)
const nameElStyle = computed(() =>
  nameFloorPx.value > 0 ? { minWidth: `${nameFloorPx.value}px` } : undefined,
)
let titleResizeObserver: ResizeObserver | null = null
const measureNameWidth = () => {
  const row = titleRowRef.value
  if (!row) return
  const rowWidth = row.getBoundingClientRect().width || row.clientWidth
  if (!(rowWidth > 0)) return
  const sizer = nameSizerRef.value
  const natural = sizer
    ? Math.ceil(sizer.getBoundingClientRect().width || sizer.offsetWidth)
    : 0
  const floor = natural > 0 ? Math.min(natural, NAME_FLOOR_PX) : 0
  if (nameFloorPx.value !== floor) nameFloorPx.value = floor
}
const attachTitleObserver = () => {
  if (!titleResizeObserver && typeof ResizeObserver !== 'undefined') {
    titleResizeObserver = new ResizeObserver(() => measureNameWidth())
  }
  if (titleResizeObserver) {
    titleResizeObserver.disconnect()
    if (titleRowRef.value) {
      titleResizeObserver.observe(titleRowRef.value)
      for (const child of Array.from(titleRowRef.value.children)) {
        if (child !== nameElRef.value) titleResizeObserver.observe(child)
      }
    }
  }
  measureNameWidth()
}
const detachTitleObserver = () => {
  titleResizeObserver?.disconnect()
  titleResizeObserver = null
}
onMounted(() => {
  if (titleRowRef.value) attachTitleObserver()
})
onBeforeUnmount(detachTitleObserver)
watch(
  [
    titleRowRef,
    () => props.subscription.name,
    countText,
    () => scoreInfo.value?.score,
    () => usageInfo.value?.text,
    noProxyOutbound,
    unloadedCount,
    () => props.subscription.enabled,
  ],
  () => {
    if (titleRowRef.value) attachTitleObserver()
    else detachTitleObserver()
  },
  { flush: 'post' },
)

const isLatencyTesting = ref(false)
// 卡片在页面上期间订阅评分轮询:后台节点质量每 10 秒更新,这里每 30 秒刷一次,
// 测速完也能立刻看到新的订阅评分(与上游 v0.1.510 一致)
useSubscriptionScores()
const handleLatencyTest = async () => {
  if (isLatencyTesting.value) return
  isLatencyTesting.value = true
  try {
    // 先刷新「节点 → 订阅」归属:内核没起、代理列表还是空的时候,也能按订阅自己记的节点测速(与 v0.1.351 一致)
    await loadOpenboxNodeGroups()
    const owned = [...nodeProviders.value.entries()]
      .filter(([, provider]) => provider === props.subscription.name)
      .map(([tag]) => tag)
    const nodes = owned.length ? owned : renderProxies.value
    if (!nodes.length) return
    await proxyNodesLatencyTest(props.subscription.name, nodes, {
      displayName: props.subscription.name,
      keyName: `subscription:${props.subscription.id}`,
    })
    // 测完立刻拉一次评分:新延迟要等后台下一轮才进评分,这里先按最新结果重算。
    // 订阅整体分和节点分各拉一次(上游是 re({force:!0}),顺带会把订阅分一起刷了)
    void loadNodeScores(true)
    void loadSubscriptionScores(true)
  } finally {
    isLatencyTesting.value = false
  }
}
</script>

<style scoped>
.subscription-title-measure {
  position: absolute;
  top: 0;
  left: 0;
  width: max-content;
  visibility: hidden;
  pointer-events: none;
  white-space: nowrap;
}
</style>
