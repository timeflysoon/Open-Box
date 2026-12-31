<template>
  <div
    class="relative box-content cursor-pointer py-[var(--app-card-space)]"
    :class="largeProxyGroupIcon ? 'h-19' : 'h-18'"
    ref="cardWrapperRef"
    @click="handlerGroupClick"
  >
    <div
      v-if="modalMode"
      class="bg-base-300/50 fixed inset-0 z-40 overflow-hidden"
    />
    <div
      class="card absolute transition-[width,transform,max-height] duration-200 ease-out will-change-transform"
      :class="[
        modalMode && blurIntensity < 5 && 'backdrop-blur-sm!',
        popping
          ? ['popup-scroll overflow-y-auto overscroll-contain', SCROLLABLE_PARENT_CLASS]
          : 'overflow-hidden',
      ]"
      :style="cardStyle"
      @contextmenu.prevent.stop="handlerLatencyTest"
      @transitionend="handlerTransitionEnd"
      ref="cardRef"
    >
      <div
        v-if="!popping"
        class="app-card-inset relative flex min-h-full shrink-0 flex-col justify-between gap-y-2"
      >
        <ProxyGroupTitle
          :name="proxyGroup?.name ?? name"
          :type="typeText"
          :node-count="`${nodeStats.valid}/${nodeStats.total}`"
          :site-set="isSiteSet"
          :failover-rejected="isRejected"
          :failover-rejected-tip="rejectedTip"
          :unlock-status="unlockStatus"
          :class="proxyGroup?.icon && 'mr-10'"
        />
        <div class="flex items-center">
          <div class="flex flex-1 items-center gap-1 truncate">
            <button
              v-if="manageHiddenGroup"
              :aria-label="$t(hiddenGroup ? 'showProxyGroup' : 'hideProxyGroup', { name })"
              class="btn btn-ghost btn-circle btn-xs z-10"
              @click.stop="handlerGroupToggle"
            >
              <EyeIcon
                v-if="!hiddenGroup"
                class="h-3 w-3"
              />
              <EyeSlashIcon
                v-else
                class="h-3 w-3"
              />
            </button>
            <ProxyGroupNow
              :name="proxyGroup?.name ?? name"
              plain
            />
          </div>
          <LatencyTag
            v-if="proxyGroup"
            :class="twMerge('bg-base-200/50 hover:bg-base-200 z-10')"
            :loading="isLatencyTesting"
            :name="latencyNames.name"
            :group-name="latencyNames.groupName"
            :timeline-name="latencyNames.timelineName"
            @click.stop="handlerLatencyTest"
          />
        </div>
        <ProxyIcon
          v-if="proxyGroup?.icon"
          :icon="proxyGroup.icon"
          :size="40"
          :scale="proxyGroup.iconScale"
          :margin="0"
          class="absolute top-[var(--app-card-space)] right-[var(--app-card-space)]"
        />
      </div>
      <ProxyGroup
        v-else
        :name="name"
        force-open
        class="shrink-0 transition-opacity duration-200 ease-out"
        :style="{ opacity: contentOpacity }"
        @click.stop
      />
    </div>
  </div>
</template>

<script setup lang="ts">
import { useBounceOnVisible } from '@/composables/bouncein'
import { useGroupNodeStats } from '@/composables/groupNodeStats'
import { disableProxiesPageScroll } from '@/composables/proxies'
import { useRenderProxies } from '@/composables/renderProxies'
import { isHiddenGroup } from '@/helper'
import { groupTypeLabelKey } from '@/helper/proxyGroupType'
import { SCROLLABLE_PARENT_CLASS } from '@/helper/utils'
import { loadNodeScores } from '@/store/nodeScore'
import {
  failoverFailReasons,
  failoverMembersOf,
  isFailoverGroup,
  isFailoverRejected,
  watchFailoverStatus,
} from '@/store/openboxFailover'
import {
  resolveUnlockPolicyState,
  unlockExecTag,
  unlockPolicyStatusByName,
} from '@/store/openboxPolicyState'
import { siteSetNames } from '@/store/openboxSiteSets'
import { hiddenGroupMap, proxyGroupLatencyTest, proxyMap } from '@/store/proxies'
import { blurIntensity, largeProxyGroupIcon, manageHiddenGroup } from '@/store/settings'
import { EyeIcon, EyeSlashIcon } from '@heroicons/vue/24/outline'
import { twMerge } from 'tailwind-merge'
import { computed, nextTick, onBeforeUnmount, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import LatencyTag from './LatencyTag.vue'
import ProxyGroup from './ProxyGroup.vue'
import ProxyGroupNow from './ProxyGroupNow.vue'
import ProxyGroupTitle from './ProxyGroupTitle.vue'
import ProxyIcon from './ProxyIcon.vue'

const props = defineProps<{ name: string }>()
const { t } = useI18n()
const proxyGroup = computed(() => proxyMap.value[props.name])
const unlockStatus = computed(() =>
  siteSetNames.value.has(props.name) ? unlockPolicyStatusByName(props.name) : null,
)
const latencyNames = computed(() => {
  const name = proxyGroup.value?.name
  if (!name) return { name: undefined, groupName: undefined, timelineName: undefined }
  const state = resolveUnlockPolicyState(
    props.name,
    unlockStatus.value,
    proxyMap.value,
    unlockExecTag(props.name),
  )
  if (state.kind === 'blocked')
    return { name: undefined, groupName: undefined, timelineName: undefined }
  if (state.kind === 'derived') return { name, groupName: state.tag, timelineName: state.tag }
  return { name, groupName: name, timelineName: name }
})
const isFailover = computed(() => isFailoverGroup(props.name))
const isRejected = computed(() => isFailover.value && isFailoverRejected(props.name))
const rejectedTip = computed(() => {
  if (!isRejected.value) return ''
  const reasons = failoverFailReasons(props.name)
  return reasons
    ? `${t('failoverRejectedHint')}\n${t('failoverFailReason', { reasons })}`
    : t('failoverRejectedHint')
})
const allProxies = computed(() =>
  isFailover.value
    ? failoverMembersOf(props.name, proxyGroup.value?.all ?? [])
    : (proxyGroup.value?.all ?? []),
)
const { renderProxies } = useRenderProxies(allProxies, props.name)
const nodeStats = useGroupNodeStats(allProxies, props.name)
const typeKey = computed(() => groupTypeLabelKey(proxyGroup.value?.type, isFailover.value))
const typeText = computed(() => (typeKey.value ? t(typeKey.value) : (proxyGroup.value?.type ?? '')))
const isSiteSet = computed(() => siteSetNames.value.has(props.name))

const modalMode = ref(false)
const popping = ref(false)
const contentOpacity = ref(0)
const cardWrapperRef = ref<HTMLElement>()
const cardRef = ref<HTMLElement>()
const INIT_STYLE = {
  width: '100%',
  maxHeight: '100%',
  top: 0,
  left: 0,
  right: 0,
  bottom: 0,
  zIndex: 1,
  transform: 'translate3d(0, 0, 0) scale(1)',
}
const cardStyle = ref<Record<string, string | number>>({ ...INIT_STYLE })
const WAIT_MS = 260
let waitTimer: ReturnType<typeof setTimeout> | null = null
let releaseStatus: (() => void) | null = null

const clearWait = () => {
  if (waitTimer !== null) {
    clearTimeout(waitTimer)
    waitTimer = null
  }
}
const measureCardWidth = () => {
  const grid = cardWrapperRef.value?.closest('.grid')
  if (grid) {
    const style = getComputedStyle(grid)
    const width = grid.clientWidth - parseFloat(style.paddingLeft) - parseFloat(style.paddingRight)
    if (width > 0) return `${width}px`
  }
  return 'calc(100vw - 1rem)'
}
const calcCardStyle = () => {
  requestAnimationFrame(() => {
    if (!cardWrapperRef.value) return
    if (!modalMode.value) {
      cardStyle.value = {
        ...cardStyle.value,
        width: '100%',
        maxHeight: '100%',
        transform: 'translate3d(0, 0, 0) scale(1)',
        zIndex: 50,
      }
      return
    }
    const manyProxies = renderProxies.value.length > 4
    const { left, top, bottom } = cardWrapperRef.value.getBoundingClientRect()
    const { innerHeight, innerWidth } = window
    const minSafeArea = innerHeight * 0.15
    const baseLine = innerHeight * 0.2
    const maxSafeArea = innerHeight * 0.3
    const isLeft = left < innerWidth / 3
    const isTop = (top + bottom) * 0.5 < innerHeight * (manyProxies ? 0.7 : 0.5)
    const origin = isLeft
      ? isTop
        ? 'top left'
        : 'bottom left'
      : isTop
        ? 'top right'
        : 'bottom right'
    const posX = isLeft ? 'left' : 'right'
    const posY = isTop ? 'top' : 'bottom'
    let translateY = 0
    let verticalOffset = 0
    if (isTop) {
      if (top < minSafeArea || (top > maxSafeArea && manyProxies)) translateY = baseLine - top
      verticalOffset = top + translateY
    } else {
      const minSafeBottom = innerHeight - minSafeArea
      const maxSafeBottom = innerHeight - maxSafeArea
      const baseLineBottom = innerHeight - baseLine
      if (bottom > minSafeBottom || (bottom < maxSafeBottom && manyProxies))
        translateY = baseLineBottom - bottom
      verticalOffset = innerHeight - bottom - translateY
    }
    cardStyle.value = {
      width: measureCardWidth(),
      maxHeight: `${innerHeight - verticalOffset - 112}px`,
      transform: `translate3d(0, ${translateY}px, 0) scale(1)`,
      transformOrigin: origin,
      zIndex: 50,
      [posY]: 0,
      [posX]: 0,
    }
  })
}
const settleTransition = () => {
  clearWait()
  if (modalMode.value) {
    if (popping.value) return
    popping.value = true
    requestAnimationFrame(() => {
      if (modalMode.value) contentOpacity.value = 1
    })
  } else {
    nextTick(() => {
      if (!modalMode.value) cardStyle.value = { ...INIT_STYLE }
    })
  }
}
const handlerTransitionEnd = (event: TransitionEvent) => {
  if (event.propertyName !== 'width' || event.target !== cardRef.value) return
  settleTransition()
}
const handlerGroupClick = () => {
  clearWait()
  modalMode.value = !modalMode.value
  disableProxiesPageScroll.value = modalMode.value
  popping.value = false
  contentOpacity.value = 0
  calcCardStyle()
  waitTimer = setTimeout(() => {
    waitTimer = null
    settleTransition()
  }, WAIT_MS)
}

const isLatencyTesting = ref(false)
const handlerLatencyTest = async () => {
  if (isLatencyTesting.value || !proxyGroup.value) return
  isLatencyTesting.value = true
  try {
    await proxyGroupLatencyTest(props.name)
    void loadNodeScores(true)
  } finally {
    isLatencyTesting.value = false
  }
}
const hiddenGroup = computed({
  get: () => isHiddenGroup(props.name),
  set: (value: boolean) => {
    hiddenGroupMap.value[props.name] = value
  },
})
const handlerGroupToggle = () => {
  hiddenGroup.value = !hiddenGroup.value
}

onMounted(() => {
  if (isFailover.value) releaseStatus = watchFailoverStatus()
})
onBeforeUnmount(() => {
  clearWait()
  if (modalMode.value) {
    modalMode.value = false
    disableProxiesPageScroll.value = false
  }
  releaseStatus?.()
})
useBounceOnVisible(cardRef as never)
</script>
