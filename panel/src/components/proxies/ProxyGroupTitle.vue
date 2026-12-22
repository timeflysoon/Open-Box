<template>
  <div
    ref="row"
    class="flex min-w-0 items-center gap-1"
    :class="{ 'flex-wrap': wrap && !isMiddleScreen }"
  >
    <span
      ref="nameText"
      class="min-w-0 text-base"
      :class="isMiddleScreen ? 'max-w-full shrink-0 truncate' : wrap ? 'wrap-anywhere' : 'truncate'"
    >{{ name }}</span>
    <button
      v-if="siteSet"
      ref="penetrationButton"
      type="button"
      class="btn btn-sm bg-base-200 border-base-200 text-base-content/80 hover:bg-(--app-interactive-hover)! hover:border-base-content/[0.16]! hover:text-base-content h-6 min-h-6 shrink-0 cursor-pointer px-2 text-xs font-medium whitespace-nowrap shadow-none"
      :class="{ 'title-item-hidden': isItemHidden(0) }"
      @click.stop="openPenetrationDialog(name)"
    >
      {{ $t('domainPenetration') }}
    </button>
    <span
      ref="typeText"
      class="text-base-content/60 text-xs"
      :class="isMiddleScreen ? ['shrink-0 whitespace-nowrap', isItemHidden(1) && 'title-item-hidden'] : 'min-w-0 truncate'"
    >{{ type }}</span>
    <span
      v-if="failoverRejected"
      ref="statusText"
      v-tip="failoverRejectedTip"
      class="badge badge-sm badge-error badge-soft shrink-0"
      :class="{ 'order-last whitespace-nowrap': isMiddleScreen, 'title-item-hidden': isItemHidden(3) }"
    >{{ $t('failoverRejected') }}</span>
    <span
      ref="countText"
      v-tip="$t('groupNodeCountHint')"
      class="text-base-content/60 shrink-0 text-xs whitespace-nowrap tabular-nums"
      :class="{ 'title-item-hidden': isItemHidden(2) }"
    >({{ nodeCount }})</span>
  </div>
</template>

<script setup lang="ts">
import { isMiddleScreen } from '@/helper/utils'
import { openPenetrationDialog } from '@/store/proxyGroupRulePenetration'
import { nextTick, onMounted, ref, watch } from 'vue'

const props = defineProps<{
  name: string
  type: string
  nodeCount: string
  siteSet?: boolean
  wrap?: boolean
  failoverRejected?: boolean
  failoverRejectedTip?: string
}>()

const row = ref<HTMLElement>()
const nameText = ref<HTMLElement>()
const penetrationButton = ref<HTMLElement>()
const typeText = ref<HTMLElement>()
const countText = ref<HTMLElement>()
const statusText = ref<HTMLElement>()
const titleItems = [penetrationButton, typeText, countText, statusText]
const hiddenFrom = ref(0)
const isItemHidden = (index: number) => Boolean(isMiddleScreen.value) && index >= hiddenFrom.value

const measure = () => {
  const rowEl = row.value
  const nameEl = nameText.value
  if (!isMiddleScreen.value || !rowEl || !nameEl || !rowEl.clientWidth) return
  const rowWidth = rowEl.getBoundingClientRect().width
  const gap = Number.parseFloat(getComputedStyle(rowEl).columnGap) || 0
  let used = nameEl.getBoundingClientRect().width
  const overflowAt = titleItems.findIndex((item) => {
    if (!item.value) return false
    used += gap + item.value.getBoundingClientRect().width
    return used > rowWidth
  })
  hiddenFrom.value = overflowAt === -1 ? titleItems.length : overflowAt
}

watch([row, nameText, ...titleItems], measure, { flush: 'post' })
watch(isMiddleScreen, measure, { flush: 'post' })
onMounted(() => {
  nextTick(measure)
})
</script>

<style scoped>
.title-item-hidden {
  position: absolute;
  width: max-content;
  visibility: hidden;
}
</style>
