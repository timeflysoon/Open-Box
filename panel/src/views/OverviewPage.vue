<template>
  <div class="flex h-full min-h-0 flex-col overflow-hidden">
    <OverviewCtrl />
    <div
      class="min-h-0 flex-1 overflow-x-hidden overflow-y-auto"
      :style="padding"
    >
      <!-- 概览几张卡片:硬件负载、网络状态(站点延迟 + 汇总 + 四张实时图)、流量洞察和节点质量。网络信息、连接拓扑、连接统计已去掉。 -->
      <div class="app-page-content app-card-gap flex flex-col">
        <HardwareLoadCard />
        <PanelOverviewCard />
        <DnsFilterOverview />
        <!-- 手机屏太窄放不下 31 根柱子和明细表,每日流量只在桌面显示 -->
        <DailyTrafficCard v-if="!isMiddleScreen" />
        <!-- 节点评分同理:上游在窄屏(<769px)整卡不渲染——实测 1440 有、缩到 420 消失、放回 1440 又出现,
             是按视口宽度条件渲染,不是懒加载。main 原先无条件渲染,窄屏会多出这一整块。 -->
        <NodeQualityCard v-if="!isMiddleScreen" />
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { fetchProfile } from '@/api/openbox'
import HardwareLoadCard from '@/components/overview/HardwareLoadCard.vue'
import DnsFilterOverview from '@/components/overview/DnsFilterOverview.vue'
import DailyTrafficCard from '@/components/overview/DailyTrafficCard.vue'
import NodeQualityCard from '@/components/overview/NodeQualityCard.vue'
import PanelOverviewCard from '@/components/overview/PanelOverviewCard.vue'
import OverviewCtrl from '@/components/sidebar/OverviewCtrl.vue'
import { usePaddingForViews } from '@/composables/paddingViews'
import { isMiddleScreen } from '@/helper/utils'
import { onMounted } from 'vue'

const { padding } = usePaddingForViews({
  offsetTop: 0,
  offsetBottom: 0,
})

// 511:概览进入时先取一次档案,前端 DNS 重写显示(域名 → 目标)才有规则可用
onMounted(() => {
  void fetchProfile().catch(() => {})
})
</script>
