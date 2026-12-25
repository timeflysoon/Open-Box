<template>
  <!-- 设置 · 客户端:Open-Box App(手机 / 电脑)的配对码、地区分流、路由器标识 -->
  <div class="flex h-full min-h-0 flex-col overflow-hidden">
    <div
      class="min-h-0 flex-1 overflow-x-hidden overflow-y-auto"
      :style="padding"
    >
      <div class="app-page-content app-card-gap flex flex-col">
        <div
          v-if="loading"
          class="flex justify-center py-14"
        >
          <span class="loading loading-spinner loading-md" />
        </div>
        <template v-else-if="info">
          <div class="card bg-base-100 border-base-300/60 overflow-hidden border">
            <ShareRegionsList
              :info="info"
              @saved="loadInfo"
            />
            <div class="border-base-300/60 mx-[var(--app-card-space)] border-t" />
            <ShareNodeCodesCard
              :info="info"
              :servers="servers"
              @server-updated="onServerUpdated"
            />
          </div>
          <LocalRoutingCard :info="info" />
          <ContentFilterCard />
        </template>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { fetchClientAppInfo, type OpenboxClientAppInfo } from '@/api/clientApp'
import { fetchProfile, type OpenboxServer } from '@/api/openbox'
import ContentFilterCard from '@/components/clientapp/ContentFilterCard.vue'
import LocalRoutingCard from '@/components/clientapp/LocalRoutingCard.vue'
import ShareNodeCodesCard from '@/components/clientapp/ShareNodeCodesCard.vue'
import ShareRegionsList from '@/components/clientapp/ShareRegionsList.vue'
import { usePaddingForViews } from '@/composables/paddingViews'
import { showNotification } from '@/helper/notification'
import { onMounted, ref } from 'vue'

const { padding } = usePaddingForViews({ offsetTop: 0, offsetBottom: 0 })

const info = ref<OpenboxClientAppInfo | null>(null)
// 共享服务器列表来自档案(profile.servers),和上游 ClientAppsPage 一样在页面这一层取一次,
// 再往下传给「节点分流」卡;卡片自己不再单独读档案。
const servers = ref<OpenboxServer[]>([])
const loading = ref(true)

const errorMessage = (error: unknown) => (error instanceof Error ? error.message : String(error))

// 只重读路由器信息(改地区分流后刷新用,和上游 ShareRegionsCard 的 saved 一致)
const loadInfo = async () => {
  try {
    info.value = await fetchClientAppInfo()
  } catch (error) {
    showNotification({
      content: 'shareCodeInfoFailed',
      params: { message: errorMessage(error) },
      type: 'alert-error',
    })
  }
}

const load = async () => {
  loading.value = true
  try {
    const [profile, appInfo] = await Promise.all([fetchProfile(), fetchClientAppInfo()])
    servers.value = profile.servers ?? []
    info.value = appInfo
  } catch (error) {
    showNotification({
      content: 'routingLoadFailed',
      params: { message: errorMessage(error) },
      type: 'alert-error',
    })
  } finally {
    loading.value = false
  }
}

// 换过配对码的那台服务器整条替换(和上游 server-updated 一致)
const onServerUpdated = (server: OpenboxServer) => {
  servers.value = servers.value.map((s) => (s.id === server.id ? server : s))
}

onMounted(load)
</script>
