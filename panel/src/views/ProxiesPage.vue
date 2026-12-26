<template>
  <div class="flex h-full min-h-0 flex-col overflow-hidden">
    <ProxiesCtrl />
    <div
      ref="proxiesRef"
      v-tab-content="proxiesTabShow"
      class="max-md:scrollbar-hidden min-h-0 flex-1 overflow-x-hidden"
      :class="disableProxiesPageScroll ? 'overflow-y-hidden' : 'overflow-y-scroll'"
      :style="padding"
      @scroll.passive="handleScroll"
    >
      <!-- 这一页的一切都来自内核的 clash_api:内核没在跑,这里就是空的。与其留一片
           空白让人以为"配置没生效",不如直说,并把去启动的路放在这儿。 -->
      <div
        v-if="kernelEmpty && proxiesTabShow !== PROXY_TAB_TYPE.PROVIDER"
        class="flex flex-col items-center gap-3 py-16 text-center"
      >
        <CpuChipIcon class="text-base-content/30 h-10 w-10" />
        <p class="text-base-content/70 text-sm">
          {{ $t(coreRunning === false ? 'proxiesKernelStopped' : 'proxiesKernelNoData') }}
        </p>
        <RouterLink
          :to="{ name: ROUTE_NAME.settings, query: { tab: SETTINGS_TAB.kernel } }"
          class="btn btn-primary btn-sm"
        >
          {{ $t('proxiesGoToKernel') }}
        </RouterLink>
      </div>
      <!-- 分列:设置里选的列数,组按 index % 列数 轮流落到各列(策略 / 节点两个页签) -->
      <template v-else-if="displayColumns > 1 && proxiesTabShow !== PROXY_TAB_TYPE.PROVIDER">
        <div
          class="app-page-content app-card-gap grid"
          :class="displayColumns === 3 ? 'grid-cols-3' : 'grid-cols-2'"
        >
          <div
            v-for="idx in displayColumns"
            :key="idx"
            class="app-card-gap flex flex-1 flex-col"
          >
            <component
              v-for="name in filterContent(
                proxiesTabShow === PROXY_TAB_TYPE.NODE ? nodeGroups : renderGroups,
                idx - 1,
              )"
              :is="renderComponent"
              :key="name"
              :name="name"
            />
          </div>
        </div>
      </template>
      <!-- 订阅标签渲染 Open-Box 自己的订阅(见 store/openboxSubscriptions.ts 的说明:
           Clash 的 provider 概念在 Open-Box 里不存在)。分列和策略 / 节点页签同一个设置(GitHub #33) -->
      <div
        v-else-if="proxiesTabShow === PROXY_TAB_TYPE.PROVIDER"
        class="app-page-content app-card-gap grid"
        :class="
          displayColumns === 3
            ? 'grid-cols-3'
            : displayColumns === 2
              ? 'grid-cols-2'
              : 'grid-cols-1'
        "
      >
        <EmptyState
          v-if="!openboxSubscriptionsEnabled.length"
          :icon="CircleStackIcon"
          class="col-span-full"
        >
          <RouterLink
            v-if="openboxSubscriptions.length"
            :to="{ name: ROUTE_NAME.settings, query: { tab: SETTINGS_TAB.subscriptions } }"
            class="btn btn-primary btn-sm"
          >
            {{ $t('subscriptionsManageTab') }}
          </RouterLink>
          <template v-else>
            {{ $t('subscriptionEmptyHint') }}
          </template>
        </EmptyState>
        <div
          v-for="idx in displayColumns"
          :key="idx"
          class="app-card-gap flex flex-1 flex-col"
        >
          <SubscriptionCard
            v-for="sub in filterContent(openboxSubscriptionsEnabled, idx - 1)"
            :key="sub.id"
            :subscription="sub"
            :refreshing="refreshingSubId === sub.id"
            :max-total="maxTotal"
            @refresh="handleSubscriptionRefresh(sub.id)"
          />
        </div>
      </div>
      <div
        class="app-page-content app-card-gap grid grid-cols-1"
        v-else
      >
        <component
          v-for="name in proxiesTabShow === PROXY_TAB_TYPE.NODE ? nodeGroups : renderGroups"
          :is="renderComponent"
          :key="name"
          :name="name"
        />
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { fetchServiceStatus, refreshSubscription } from '@/api/openbox'
import EmptyState from '@/components/common/EmptyState.vue'
import ProxyGroup from '@/components/proxies/ProxyGroup.vue'
import ProxyGroupForMobile from '@/components/proxies/ProxyGroupForMobile.vue'
import ProxyProvider from '@/components/proxies/ProxyProvider.vue'
import ProxiesCtrl from '@/components/sidebar/ProxiesCtrl.tsx'
import SubscriptionCard from '@/components/subscription/SubscriptionCard.vue'
import { usePaddingForViews } from '@/composables/paddingViews'
import {
  disableProxiesPageScroll,
  enabledSubscriptionNodeNames,
  isProxiesPageMounted,
  nodeGroups,
  renderGroups,
} from '@/composables/proxies'
import { useProxySwipe } from '@/composables/swipe'
import { PROXY_TAB_TYPE, ROUTE_NAME, SETTINGS_TAB } from '@/constant'
import { showNotification } from '@/helper/notification'
import { isMiddleScreen } from '@/helper/utils'
import { pollLatencyHistoryVersion } from '@/store/latencyHistory'
import { loadNodeScores } from '@/store/nodeScore'
import { loadOpenboxNodeGroups, loadOpenboxSiteSets } from '@/store/openboxSiteSets'
import {
  loadOpenboxSubscriptions,
  notifySubscriptionSaved,
  openboxSubscriptions,
  openboxSubscriptionsEnabled,
  openboxSubscriptionsError,
  useSubscriptionUpdates,
} from '@/store/openboxSubscriptions'
import {
  fetchProxies,
  getDescendantProxyNames,
  getProxyAutoRefreshSchedule,
  proxiesTabShow,
  proxyMap,
} from '@/store/proxies'
import { proxyGroupColumnsCurrent } from '@/store/settings'
import { subscribeUnlockSchedule } from '@/store/unlockSchedule'
import { CircleStackIcon, CpuChipIcon } from '@heroicons/vue/24/outline'
import { useDocumentVisibility, useIntervalFn, useSessionStorage } from '@vueuse/core'
import { isEmpty } from 'lodash'
import { computed, nextTick, onMounted, onUnmounted, ref, watch } from 'vue'
import { RouterLink } from 'vue-router'

const { padding } = usePaddingForViews({
  offsetTop: 0,
  offsetBottom: 0,
})

// 订阅标签用的是 Open-Box 自己的订阅列表(不是 Clash provider),进页面就拉一次。
onMounted(async () => {
  void loadOpenboxSubscriptions()
  // 节点管理的数据要先到,fetchProxies 才能给条目配上图标;顺序反了图标就等下一次刷新
  await Promise.all([loadOpenboxSiteSets(), loadOpenboxNodeGroups()])
  void fetchProxies()
})

// 订阅 / 节点在别处变了(别的标签页、后台自动更新)自动同步:订阅列表静默刷新,节点变了再重拉节点数据
useSubscriptionUpdates({
  reloadSubscriptions: async () => {
    await loadOpenboxSubscriptions(true)
    return !openboxSubscriptionsError.value
  },
  reloadNodes: async () => {
    await Promise.all([loadOpenboxSiteSets(), loadOpenboxNodeGroups()])
    await fetchProxies()
  },
})

// 内核没在跑时 proxyMap 是空的。空的时候问一次内核状态,把"没在跑"和"在跑但没数据"
// 分开说——前者去启动,后者是配置问题。
const kernelEmpty = computed(() => isEmpty(proxyMap.value))
const coreRunning = ref<boolean | null>(null)
watch(
  kernelEmpty,
  async (empty) => {
    if (!empty) return
    try {
      coreRunning.value = (await fetchServiceStatus()).core.running
    } catch {
      coreRunning.value = null
    }
  },
  { immediate: true },
)

const refreshingSubId = ref<string | null>(null)
const handleSubscriptionRefresh = async (id: string) => {
  if (refreshingSubId.value) return
  refreshingSubId.value = id
  try {
    const res = await refreshSubscription(id)
    await loadOpenboxSubscriptions()
    await notifySubscriptionSaved(res.changed, 'refreshed', res.skipped, res.applied, res.warning)
  } catch (e) {
    showNotification({
      content: 'subscriptionRefreshFailed',
      type: 'alert-error',
      params: { message: e instanceof Error ? e.message : String(e) },
    })
  } finally {
    refreshingSubId.value = null
  }
}

const proxiesRef = ref()
const maxTotal = computed(() =>
  Math.max(
    0,
    ...openboxSubscriptionsEnabled.value.map((sub) =>
      sub.usage?.total && sub.usage.total > 0 ? sub.usage.total : 0,
    ),
  ),
)
const documentVisible = useDocumentVisibility()
useProxySwipe(proxiesRef, Object.values(PROXY_TAB_TYPE), proxiesTabShow, (type) => {
  proxiesTabShow.value = type
})

// 516:卸载后不再接续刷新;轮询 / 自动刷新回来时发现隐藏、卸载或已被新的一轮顶掉就丢弃这次结果
let disposed = false
let pollSeq = 0
let autoRefreshSeq = 0

// 服务端按 interval 定时测速(latency-scheduler),结果什么时候落下来页面不知道:sing-box 每个节点
// 只留最新一次,按历史间隔推算下次刷新那套在 sing-box 上根本推不出来。所以页面可见时每 15 秒问
// 一次服务端历史的版本号(一个很小的 JSON),变了才重新拉节点数据(顺带拉整份历史)。
useIntervalFn(async () => {
  if (disposed || documentVisible.value !== 'visible') return
  const seq = pollSeq
  if (await pollLatencyHistoryVersion()) {
    if (disposed || seq !== pollSeq || documentVisible.value !== 'visible') return
    void fetchProxies({ force: true }).catch(() => {})
    void loadNodeScores(true)
  }
}, 15_000)
const autoRefreshTimer = ref<number>()
const scrollStatus = useSessionStorage('cache/proxies-scroll-status', {
  [PROXY_TAB_TYPE.POLICY]: 0,
  [PROXY_TAB_TYPE.NODE]: 0,
  [PROXY_TAB_TYPE.PROVIDER]: 0,
})
const AUTO_REFRESH_GRACE_MS = 30 * 1000
type AutoRefreshSchedule = {
  dueAt: number
  intervalMs: number
}

const handleScroll = () => {
  scrollStatus.value[proxiesTabShow.value] = proxiesRef.value.scrollTop
}

const waitTickUntilReady = (startTime = performance.now()) => {
  if (
    performance.now() - startTime > 300 ||
    proxiesRef.value.scrollHeight > scrollStatus.value[proxiesTabShow.value]
  ) {
    proxiesRef.value.scrollTo({
      top: scrollStatus.value[proxiesTabShow.value],
      behavior: 'smooth',
    })
  } else {
    requestAnimationFrame(() => {
      waitTickUntilReady(startTime)
    })
  }
}

watch(proxiesTabShow, () =>
  nextTick(() => {
    waitTickUntilReady()
    fetchProxies()
  }),
)

const nextAutoRefreshSchedule = computed<AutoRefreshSchedule | null>(() => {
  const candidateNames = new Set<string>()

  if (proxiesTabShow.value === PROXY_TAB_TYPE.PROVIDER) {
    enabledSubscriptionNodeNames.value.forEach((tag) => candidateNames.add(tag))
  } else {
    const rootNames =
      proxiesTabShow.value === PROXY_TAB_TYPE.NODE ? nodeGroups.value : renderGroups.value

    rootNames.forEach((name) => {
      candidateNames.add(name)
      getDescendantProxyNames(name).forEach((descendantName) => {
        candidateNames.add(descendantName)
      })
    })
  }

  let nextSchedule: AutoRefreshSchedule | null = null

  candidateNames.forEach((name) => {
    const schedule = getProxyAutoRefreshSchedule(name)

    if (!schedule) {
      return
    }

    if (!nextSchedule || schedule.dueAt < nextSchedule.dueAt) {
      nextSchedule = schedule
    }
  })

  return nextSchedule
})

const clearAutoRefreshTimer = () => {
  if (autoRefreshTimer.value) {
    window.clearTimeout(autoRefreshTimer.value)
    autoRefreshTimer.value = undefined
  }
}

const scheduleAutoRefresh = () => {
  clearAutoRefreshTimer()

  if (disposed || documentVisible.value !== 'visible') {
    return
  }

  const schedule = nextAutoRefreshSchedule.value

  if (!schedule) {
    return
  }

  const now = Date.now()
  let nextRefreshAt = schedule.dueAt + AUTO_REFRESH_GRACE_MS

  if (nextRefreshAt <= now) {
    const cyclesBehind = Math.floor((now - nextRefreshAt) / schedule.intervalMs) + 1

    nextRefreshAt += cyclesBehind * schedule.intervalMs
  }

  const delay = Math.max(1000, nextRefreshAt - now)
  const run = ++autoRefreshSeq

  autoRefreshTimer.value = window.setTimeout(async () => {
    if (disposed || run !== autoRefreshSeq) return

    if (documentVisible.value !== 'visible') {
      scheduleAutoRefresh()
      return
    }

    try {
      await fetchProxies()
    } catch {
    } finally {
      if (!disposed && run === autoRefreshSeq) scheduleAutoRefresh()
    }
  }, delay)
}

isProxiesPageMounted.value = false
let releaseUnlockSchedule: (() => void) | null = null

onMounted(() => {
  // 解锁筛选策略状态(代理卡片「已筛选/已拒绝」标记与策略穿透的前置上游):进页面订阅共享轮询
  releaseUnlockSchedule = subscribeUnlockSchedule()
  // 上游 v0.1.494:节点标签显示「延迟 | 评分」,进页面时拉一次评分表(30 秒内不重复拉)
  void loadNodeScores()
  setTimeout(() => {
    isProxiesPageMounted.value = true
    nextTick(() => {
      waitTickUntilReady()
      fetchProxies()
    })
  })
})

watch([nextAutoRefreshSchedule, documentVisible], () => {
  scheduleAutoRefresh()
})

onUnmounted(() => {
  releaseUnlockSchedule?.()
  releaseUnlockSchedule = null
  disposed = true
  pollSeq += 1
  autoRefreshSeq += 1
  clearAutoRefreshTimer()
})

const renderComponent = computed(() => {
  if (proxiesTabShow.value === PROXY_TAB_TYPE.PROVIDER) {
    return ProxyProvider
  }

  if (isMiddleScreen.value && displayColumns.value > 1) {
    return ProxyGroupForMobile
  }

  return ProxyGroup
})

// 实际摆几列:设置里的列数,三个页签(策略 / 节点 / 订阅)共用;手机端单独一份设置(最多两列),
// 条目不够多也不硬拆。以前只有策略页签分列,节点页签选了双列也是单列(GitHub #33)
const columnItemCount = computed(() => {
  if (proxiesTabShow.value === PROXY_TAB_TYPE.NODE) return nodeGroups.value.length
  if (proxiesTabShow.value === PROXY_TAB_TYPE.PROVIDER)
    return openboxSubscriptionsEnabled.value.length
  return renderGroups.value.length
})
const displayColumns = computed(() => {
  if (columnItemCount.value < 2) return 1
  // 列数设置 PC / 手机各一份,已按设备取好并限制在各自上限内;条目不够多也不硬拆
  return Math.min(proxyGroupColumnsCurrent.value, columnItemCount.value)
})

const filterContent: <T>(all: T[], target: number) => T[] = (all, target) => {
  return all.filter((_, index: number) => index % displayColumns.value === target)
}
</script>
