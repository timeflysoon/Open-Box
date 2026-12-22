<template>
  <div
    class="card"
    :class="{ 'opacity-50': isDisabled }"
  >
    <div
      class="app-card-inset flex flex-col gap-1 overflow-hidden text-sm"
      :class="{
        'cursor-pointer': isSelectable,
      }"
      @click="clickHandler"
    >
      <div class="flex min-h-6 flex-wrap items-center gap-x-2 gap-y-1 leading-6">
        <span>{{ index }}.</span>
        <span>{{ rule.type }}</span>
        <span
          v-if="rule.payload"
          class="text-main break-all"
        >
          {{ rule.payload }}
        </span>
        <span
          v-if="typeof size === 'number' && size !== -1"
          class="text-base-content/80 inline-flex items-center gap-1 text-xs"
        >
          ({{ size }})
          <HelpTrigger
            v-if="size === 0"
            as="span"
            @mouseenter="showMMDBSizeTip"
          />
        </span>
        <button
          v-if="isUpdateableRuleSet"
          type="button"
          class="btn btn-circle btn-ghost btn-xs"
          @click.stop="updateRuleProviderClickHandler"
        >
          <ArrowPathIcon :class="twMerge('h-4 w-4', isUpdating ? 'animate-spin' : '')" />
        </button>
        <HelpTrigger
          v-if="rule.extra"
          as="span"
          @mouseenter="showRuleHitInfoTip"
          @click.stop
        />
      </div>
      <div class="flex min-h-6 flex-wrap items-center gap-1 md:gap-2">
        <input
          v-if="rule.uuid || rule.extra"
          type="checkbox"
          class="toggle toggle-sm"
          :checked="!isDisabled"
          @change="toggleRuleDisabledHandler"
          @click.stop
        />
        <div class="min-w-0 flex-1 overflow-hidden text-sm">
          <div
            v-if="showProxyRoute"
            class="flex min-w-0 items-center gap-1 overflow-hidden whitespace-nowrap"
          >
            <LockClosedIcon
              v-if="isFixedRoute"
              class="h-4 w-4 shrink-0 outline-none"
            />
            <template
              v-for="(routeName, routeIndex) in routeNames"
              :key="`${rule.proxy}-${routeName}-${routeIndex}`"
            >
              <ArrowRightCircleIcon
                v-if="routeIndex > 0"
                class="h-4 w-4 shrink-0"
              />
              <ProxyName
                :name="routeName"
                class="text-base-content/80 text-xs md:text-sm"
              />
            </template>
          </div>
          <ProxyName
            v-else
            :name="rule.proxy"
            class="text-base-content/80 text-xs md:text-sm"
            :hide-bandwidth="latency !== NOT_CONNECTED"
          />
        </div>
        <LatencyTag
          v-if="latency !== NOT_CONNECTED"
          class="bg-base-200/50 hover:bg-base-200 z-10 shrink-0"
          :name="rule.proxy"
          :group-name="rule.proxy"
        />
      </div>
    </div>

    <template v-if="isSelectable && !isCollapsed">
      <div class="border-base-300/60 mx-[var(--app-card-space)] border-t"></div>
      <ProxyGroup
        :name="selected"
        class="transparent-collapse"
      />
    </template>
  </div>
</template>

<script setup lang="ts">
import {
  disconnectByIdAPI,
  toggleRuleDisabledAPI,
  toggleRuleDisabledSingBoxAPI,
  updateRuleProviderAPI,
} from '@/api'
import HelpTrigger from '@/components/common/HelpTrigger.vue'
import { useBounceOnVisible } from '@/composables/bouncein'
import { useTooltip } from '@/helper/tooltip'
import { NOT_CONNECTED } from '@/constant'
import { activeConnections } from '@/store/connections'
import {
  getLatencyByName,
  getProxyRouteChain,
  proxyGroupList,
  proxyMap,
} from '@/store/proxies'
import { fetchRules, ruleProviderList } from '@/store/rules'
import type { Rule } from '@/types'
import {
  ArrowPathIcon,
  ArrowRightCircleIcon,
  LockClosedIcon,
} from '@heroicons/vue/24/outline'
import dayjs from 'dayjs'
import { twMerge } from 'tailwind-merge'
import { computed, createApp, defineComponent, h, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import ProxyGroup from '../proxies/ProxyGroup.vue'
import LatencyTag from '../proxies/LatencyTag.vue'
import ProxyName from '../proxies/ProxyName.vue'

const props = defineProps<{
  rule: Rule
  index: number
}>()

const isCollapsed = ref(true)
const isSelectable = computed(() => proxyGroupList.value.includes(props.rule.proxy))
const selected = ref('')

const { t } = useI18n()
const { showTip } = useTooltip()
const showProxyRoute = computed(() => {
  return Boolean(proxyMap.value[props.rule.proxy]?.now)
})
const routeNames = computed(() => {
  if (!showProxyRoute.value) {
    return []
  }

  const chain = getProxyRouteChain(props.rule.proxy)
  const fullChain = [props.rule.proxy, ...chain]

  return fullChain.filter((name, index) => {
    return Boolean(name) && fullChain.indexOf(name) === index
  })
})
const isFixedRoute = computed(() => {
  const proxyNode = proxyMap.value[props.rule.proxy]

  return Boolean(proxyNode?.fixed && proxyNode.fixed === proxyNode.now)
})
// 511:规则代理的延迟只用于决定兜底 ProxyName 显不显示带宽段
const latency = computed(() => getLatencyByName(props.rule.proxy, props.rule.proxy))

const size = computed(() => {
  if (props.rule.type === 'RuleSet') {
    return ruleProviderList.value.find((provider) => provider.name === props.rule.payload)
      ?.ruleCount
  }

  return props.rule.size
})

const isUpdating = ref(false)
const isTogglingDisabled = ref(false)
const isDisabled = computed(() => {
  const rule = props.rule

  if (rule.extra) {
    return rule.extra.disabled
  }

  return rule.disabled
})

const isUpdateableRuleSet = computed(() => {
  if (props.rule.type !== 'RuleSet') {
    return false
  }

  const provider = ruleProviderList.value.find((provider) => provider.name === props.rule.payload)

  if (!provider) {
    return false
  }
  return provider.vehicleType !== 'Inline'
})

const updateRuleProviderClickHandler = async () => {
  if (isUpdating.value) return

  isUpdating.value = true
  await updateRuleProviderAPI(props.rule.payload)
  await fetchRules()
  isUpdating.value = false
}

const toggleRuleDisabledHandler = async () => {
  if (isTogglingDisabled.value) return

  try {
    isTogglingDisabled.value = true
    const willBeDisabled = !isDisabled.value

    if (props.rule.uuid) {
      await toggleRuleDisabledSingBoxAPI(props.rule.uuid)
    } else {
      await toggleRuleDisabledAPI({ [props.rule.index]: willBeDisabled })
    }

    if (willBeDisabled) {
      const matchingConnections = activeConnections.value.filter((conn) => {
        const ruleTypeMatches = conn.rule === props.rule.type
        const rulePayloadMatches = (conn.rulePayload || '') === (props.rule.payload || '')
        return ruleTypeMatches && rulePayloadMatches
      })

      if (matchingConnections.length > 0) {
        matchingConnections.forEach((conn) => disconnectByIdAPI(conn.id))
      }
    }

    await fetchRules()
  } finally {
    isTogglingDisabled.value = false
  }
}

const showMMDBSizeTip = (e: Event) => {
  showTip(e, t('mmdbSizeTip'))
}

const ruleHitCount = computed(() => t('ruleHitCount', { count: props.rule.extra?.hitCount }))
const ruleLastHit = computed(() =>
  t('ruleLastHit', { time: dayjs(props.rule.extra?.hitAt).format('YYYY-MM-DD HH:mm:ss') }),
)
const ruleMissCount = computed(() => t('ruleMissCount', { count: props.rule.extra?.missCount }))
const ruleLastMiss = computed(() =>
  t('ruleLastMiss', { time: dayjs(props.rule.extra?.missAt).format('YYYY-MM-DD HH:mm:ss') }),
)

const showRuleHitInfoTip = (e: Event) => {
  if (!props.rule.extra) return

  const PopContent = defineComponent({
    setup() {
      return () =>
        h('div', { class: 'flex flex-col gap-2 text-sm' }, [
          h('div', { class: 'flex flex-col gap-1' }, [
            h('div', ruleHitCount.value),
            h('div', ruleLastHit.value),
          ]),
          h('div', { class: 'flex flex-col gap-1' }, [
            h('div', ruleMissCount.value),
            h('div', ruleLastMiss.value),
          ]),
        ])
    },
  })
  const mountEl = document.createElement('div')
  const app = createApp(PopContent)

  app.mount(mountEl)

  showTip(e, mountEl, {
    delay: [500, 0],
    trigger: 'mouseenter',
  })
}

const clickHandler = () => {
  if (isSelectable.value && !props.rule.disabled) {
    isCollapsed.value = !isCollapsed.value
    selected.value = props.rule.proxy
  }
}

useBounceOnVisible()
</script>
