<template>
  <!-- 「连接」页:顶栏左边是 路由 / 连接 / 日志 三个页签(原来的「规则」「日志」两个侧边栏入口并进来了),
       右边是当前页签自己的搜索和按钮;下面是当前页签的内容。和上游 v0.1.376 一致。 -->
  <div
    class="connection-workspace relative flex h-full min-h-0 flex-col overflow-hidden"
    :class="{ 'connection-workspace-logs': activeTab === CONNECTION_WORKSPACE_TAB.logs }"
    :lang="locale"
    :style="{ '--connection-controls-min-width': CONTROLS_MIN_WIDTH[activeTab] }"
  >
    <SettingsMenu
      :menu-items="tabItems"
      :active-menu-key="activeTab"
      :track-controls="false"
      @menu-click="handleTabClick"
    >
      <!-- 窄屏:页签行右侧放当前页签的小工具(连接页是「活跃 / 已关闭」,日志页是分组页签),
           其余的搜索 / 按钮在下面单独一行;宽屏这个插槽被样式隐藏。和上游 v0.1.413 一致 -->
      <template #mobile-actions>
        <ConnectionTabs
          v-if="isMiddleScreen && activeTab === CONNECTION_WORKSPACE_TAB.connections"
        />
        <LogTabs v-if="isMiddleScreen && activeTab === CONNECTION_WORKSPACE_TAB.logs" />
      </template>
      <div class="connection-workspace-controls">
        <component :is="CONTROLS[activeTab]" />
      </div>
    </SettingsMenu>
    <div
      ref="tabContentRef"
      v-tab-content="activeTab"
      class="min-h-0 flex-1 overflow-hidden"
    >
      <component :is="CONTENTS[activeTab]" />
    </div>
  </div>
</template>

<script setup lang="ts">
import ConnectionsContent from '@/components/connections/ConnectionsContent.vue'
import LogTabs from '@/components/logs/LogTabs.vue'
import LogsContent from '@/components/logs/LogsContent.vue'
import RulesContent from '@/components/rules/RulesContent.vue'
import SettingsMenu from '@/components/settings/SettingsMenu.vue'
import ConnectionCtrl from '@/components/sidebar/ConnectionCtrl.tsx'
import ConnectionTabs from '@/components/sidebar/ConnectionTabs.vue'
import LogsCtrl from '@/components/sidebar/LogsCtrl.tsx'
import RulesCtrl from '@/components/sidebar/RulesCtrl.tsx'
import { CONNECTION_WORKSPACE_TAB, ROUTE_NAME } from '@/constant'
import { useProxySwipe } from '@/composables/swipe'
import { useTooltip } from '@/helper/tooltip'
import { isMiddleScreen } from '@/helper/utils'
import { useBandwidth } from '@/store/bandwidth'
import { pollLatencyHistoryVersion } from '@/store/latencyHistory'
import { loadNodeScores, useNodeScores } from '@/store/nodeScore'
import { fetchProxies } from '@/store/proxies'
import { ArrowsRightLeftIcon, DocumentTextIcon, MapIcon } from '@heroicons/vue/24/outline'
import { useDocumentVisibility, useIntervalFn, useStorage } from '@vueuse/core'
import type { Component } from 'vue'
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'

const route = useRoute()
const router = useRouter()
const { locale } = useI18n()
const { hideTip } = useTooltip()

const tabItems: { key: CONNECTION_WORKSPACE_TAB; label: string; icon: Component }[] = [
  { key: CONNECTION_WORKSPACE_TAB.routing, label: 'connectionRoutingTab', icon: MapIcon },
  { key: CONNECTION_WORKSPACE_TAB.connections, label: 'connections', icon: ArrowsRightLeftIcon },
  { key: CONNECTION_WORKSPACE_TAB.logs, label: 'logs', icon: DocumentTextIcon },
]
// 每个页签的控制栏(搜索、按钮)和内容。控制栏放进顶栏右侧,内容占下面剩余的高度
const CONTROLS: Record<CONNECTION_WORKSPACE_TAB, Component> = {
  [CONNECTION_WORKSPACE_TAB.routing]: RulesCtrl,
  [CONNECTION_WORKSPACE_TAB.connections]: ConnectionCtrl,
  [CONNECTION_WORKSPACE_TAB.logs]: LogsCtrl,
}
const CONTENTS: Record<CONNECTION_WORKSPACE_TAB, Component> = {
  [CONNECTION_WORKSPACE_TAB.routing]: RulesContent,
  [CONNECTION_WORKSPACE_TAB.connections]: ConnectionsContent,
  [CONNECTION_WORKSPACE_TAB.logs]: LogsContent,
}
// 控制栏放不下时的最小宽度:低于它就换到页签下面一行
const CONTROLS_MIN_WIDTH: Record<CONNECTION_WORKSPACE_TAB, string> = {
  [CONNECTION_WORKSPACE_TAB.routing]: '30rem',
  [CONNECTION_WORKSPACE_TAB.connections]: '56rem',
  [CONNECTION_WORKSPACE_TAB.logs]: '0px',
}

const isTab = (v: unknown): v is CONNECTION_WORKSPACE_TAB => tabItems.some((item) => item.key === v)

// 上次停留的页签记在本机;地址里带 ?tab= 时(老的 #/logs、#/rules 链接会被路由改写成这样)以地址为准
const storedTab = useStorage<CONNECTION_WORKSPACE_TAB>(
  'cache/connection-workspace-tab',
  CONNECTION_WORKSPACE_TAB.routing,
)
if (!isTab(storedTab.value)) {
  storedTab.value = CONNECTION_WORKSPACE_TAB.routing
}

const activeTab = computed(() => (isTab(route.query.tab) ? route.query.tab : storedTab.value))

watch(
  () => route.query.tab,
  (tab) => {
    if (route.name === ROUTE_NAME.connections && isTab(tab)) {
      storedTab.value = tab
    }
  },
  { immediate: true },
)

const handleTabClick = (key: string) => {
  if (!isTab(key) || key === activeTab.value) return

  router.push({ name: ROUTE_NAME.connections, query: { ...route.query, tab: key } })
}

// 511:页签内容支持左右滑动切换(设置里关掉滑动时不生效)
const tabContentRef = ref<HTMLElement | null>(null)
useProxySwipe(
  tabContentRef,
  tabItems.map((item) => item.key),
  activeTab,
  (key) => handleTabClick(key),
)

const documentVisible = useDocumentVisibility()
// 516:卸载后不再接续刷新;轮询回来时发现隐藏、卸载或已被新的一轮顶掉就丢弃这次结果
let disposed = false
let pollSeq = 0
// 切页签时收起旧提示;非路由页(连接/日志)要拿到最新代理信息(策略组/图标/延迟)
watch(
  activeTab,
  (tab, oldTab) => {
    if (oldTab !== undefined && tab !== oldTab) hideTip()
    if (tab !== CONNECTION_WORKSPACE_TAB.routing) void fetchProxies().catch(() => {})
  },
  { immediate: true },
)
// 511:页面可见时每 15 秒问一次延迟历史版本,变了才重拉代理数据与节点评分
useIntervalFn(async () => {
  if (disposed || documentVisible.value !== 'visible') return
  const seq = pollSeq
  if (await pollLatencyHistoryVersion()) {
    if (disposed || seq !== pollSeq || documentVisible.value !== 'visible') return
    void fetchProxies({ force: true }).catch(() => {})
    void loadNodeScores(true)
  }
}, 15_000)
onBeforeUnmount(() => {
  disposed = true
  pollSeq += 1
})
// 511:工作区挂载时启动带宽与节点评分轮询(与概览 / 订阅卡共用 store 里的轮询)
useBandwidth()
useNodeScores()
</script>

<style scoped>
/* 页签靠左不拉伸,右边那块(#settings-header-actions)让给控制栏,放不下时控制栏自己横向滚动 */
.connection-workspace :deep(.settings-menu-list) {
  flex: 0 0 auto;
}
.connection-workspace :deep(#settings-header-actions) {
  flex: 1 1 0%;
  min-width: 0;
  overflow-x: auto;
  scrollbar-width: none;
}
.connection-workspace-controls {
  width: 100%;
  min-width: var(--connection-controls-min-width);
}
/* 控制栏原本是贴顶的整条栏(有自己的背景和内边距);嵌进页签栏以后跟着页签栏走 */
.connection-workspace :deep(.connection-workspace-controls > .ctrls-bar) {
  position: static;
  background: none;
  backdrop-filter: none;
  -webkit-backdrop-filter: none;
}
#app-content .connection-workspace :deep(.connection-workspace-controls > .ctrls-bar > .app-card-padding) {
  padding: 0 !important;
}

@media screen and (max-width: 768px) {
  .connection-workspace :deep(.settings-menu > div) {
    flex-wrap: wrap;
    gap: 0.5rem !important;
  }
  .connection-workspace :deep(.settings-menu-list) {
    flex: 0 0 auto;
    max-width: 100%;
    gap: 0.25rem !important;
  }
  .connection-workspace :deep(.settings-menu-list .settings-menu-btn) {
    width: max-content;
    padding-inline: 0.625rem;
  }
  .connection-workspace :deep(.settings-menu-list .settings-menu-btn > svg) {
    display: none;
  }
  .connection-workspace :deep(.settings-menu-list .settings-menu-btn > span) {
    display: block;
    overflow: visible;
    white-space: nowrap;
    text-overflow: clip;
  }
  .connection-workspace :deep(.settings-menu-mobile-actions) {
    display: flex;
    flex: 0 0 auto;
    min-width: 0;
    max-width: 100%;
    margin-inline-start: auto;
    overflow-x: auto;
    scrollbar-width: none;
  }
  .connection-workspace :deep(.settings-menu-mobile-actions:empty) {
    display: none;
  }
  .connection-workspace :deep(.settings-menu-mobile-actions .connection-tabs) {
    flex: none;
  }
  .connection-workspace :deep(#settings-header-actions) {
    flex: 0 0 100%;
    margin-left: 0;
    overflow: visible;
  }
  .connection-workspace-controls {
    min-width: 0;
  }
}
@media screen and (max-width: 420px) {
  .connection-workspace-logs :deep(.log-toolbar-search input) {
    padding-inline: 0.5rem 1.25rem;
  }
}
</style>
