<template>
  <div class="ctrls-bar">
    <!-- 概览页顶栏:左边是面板版本号(加粗),右边是内核版本号(淡色、靠右)。
         左边由后端给出(activation 接口的 defaults),不依赖是否「激活」。
         右边是当前选中内核的版本,取法和写法同后端设置的内核卡片,内核切换后重新取;该接口取不到才用 defaults。 -->
    <div
      class="app-card-padding grid min-h-[calc(var(--app-toolbar-control-height)+var(--app-card-space)*2)] grid-cols-2 items-center gap-x-4 text-xs min-[769px]:text-sm"
      data-overview-links
    >
      <span class="truncate font-semibold">{{ left }}</span>
      <span class="text-base-content/70 truncate text-right">{{ right }}</span>
    </div>
  </div>
</template>

<script setup lang="ts">
import { fetchActivation } from '@/api/clientApp'
import { fetchKernelVersion } from '@/api/openbox'
import { serviceStatus } from '@/composables/kernelService'
import { useCtrlsBar } from '@/composables/useCtrlsBar'
import { kernelVersionText } from '@/helper/kernelVersionText'
import { onMounted, ref, watch } from 'vue'

useCtrlsBar()

const left = ref('')
const right = ref('')

// 只采纳最后一次请求的结果,免得切换内核前发出的旧响应后到、把新版本盖回去
let loadSeq = 0
const load = async () => {
  const mine = ++loadSeq
  // 两个请求各自成败:取不到(没连后端 / 未登录)的那一边保持现状,不影响页面其余部分
  const [activation, kernel] = await Promise.allSettled([fetchActivation(), fetchKernelVersion()])
  if (mine !== loadSeq) return
  // 快速刷新时响应体可能被浏览器中断:requestJson 对读不出的 JSON 返回 null,这里必须容忍。
  const defaults = activation.status === 'fulfilled' ? (activation.value?.defaults ?? null) : null
  if (defaults) left.value = defaults.left
  const current =
    kernel.status === 'fulfilled'
      ? kernelVersionText(kernel.value) || kernel.value?.kernel || ''
      : ''
  right.value = current || defaults?.right || right.value
}

onMounted(load)

// 停在概览页时内核在别处被切换(另一个标签页 / 设备):服务状态轮询到内核名变了就重新取。
// 第一次拿到服务状态(之前还没有内核名)不算切换。
watch(
  () => serviceStatus.value?.core.kernel,
  (next, prev) => {
    if (prev && next && next !== prev) void load()
  },
)
</script>
