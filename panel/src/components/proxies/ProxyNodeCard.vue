<template>
  <div
    ref="cardRef"
    :class="
      twMerge(
        'proxy-node-card bg-base-200 flex flex-col items-start rounded-md border border-(--app-card-border) transition-[color,background-color,scale] duration-150 ease-out',
        isActive && 'proxy-node-card-active',
        selectable ? 'cursor-pointer active:scale-[0.98]' : 'cursor-default',
        hoverClass,
        isSmallCard ? 'gap-1 px-2.5 py-1.5' : 'app-card-inset gap-2',
        (unlockState === 'untested' || unlockState === 'unmatched') && 'opacity-50',
        latencyTipAnimationClass,
      )
    "
    @contextmenu.stop.prevent="handlerLatencyTest"
    @click="onClick"
  >
    <div
      :class="[
        'flex w-full min-w-0 gap-1 text-sm leading-5',
        truncateProxyName ? 'items-center' : 'items-start',
      ]"
    >
      <span
        v-if="shownIcon"
        class="flex h-5 shrink-0 items-center"
      >
        <ProxyIcon
          :icon="shownIcon"
          :size="16"
          :margin="0"
          :scale="icon !== undefined ? iconScale : node?.iconScale"
          :fill="isActive ? 'fill-primary-content' : 'fill-base-content'"
        />
      </span>
      <span
        :class="[
          'min-w-0 flex-1',
          truncateProxyName ? 'truncate' : 'wrap-anywhere',
          isActive ? 'text-primary-content' : 'text-base-content',
        ]"
        @mouseenter="truncateProxyName && checkTruncation($event)"
        >{{ displayName }}</span
      >
    </div>

    <div class="mt-auto flex h-4 w-full min-w-0 items-center justify-between gap-1">
      <div
        class="flex min-w-0 flex-1 items-center"
        :class="isSmallCard ? 'gap-1' : 'gap-1.5'"
      >
        <span
          :class="`min-w-0 truncate text-xs tracking-tight ${isActive ? 'text-primary-content' : 'text-base-content/60'}`"
          @mouseenter="checkTruncation"
        >
          {{ typeDescription }}
        </span>
        <span
          v-if="udpBadge"
          v-tip="udpBadge.tip"
          :class="[
            'inline-flex h-4 shrink-0 items-center rounded-full px-1.5 text-[10px] leading-none font-medium tracking-tight',
            udpBadge.className,
          ]"
          data-node-udp-pill
          :data-node-udp-transport="udpBadge.transport"
          >{{ udpBadge.label }}</span
        >
      </div>
      <LatencyTag
        :class="[
          isSmallCard && 'h-4! min-w-8 rounded-md!',
          'shrink-0',
          isActive && 'hover:bg-base-300',
        ]"
        :name="node?.name ?? name"
        :loading="isLatencyTesting"
        :group-name="groupName"
        @click.stop="handlerLatencyTest"
      />
    </div>
  </div>
</template>

<script setup lang="ts">
import { PROXY_CARD_SIZE, PROXY_SORT_TYPE } from '@/constant'
import { checkTruncation } from '@/helper/tooltip'
import { scrollIntoCenter } from '@/helper/utils'
import { isFailoverGroup } from '@/store/openboxFailover'
import {
  getEffectiveTestUrl,
  getIPv6ByName,
  isLoadBalanceNodeInUse,
  isManualSelectable,
  outboundDisplayName,
  proxyGroupLatencyTest,
  proxyLatencyTest,
  proxyMap,
} from '@/store/proxies'
import { IPv6test, proxyCardSize, proxySortType, truncateProxyName } from '@/store/settings'
import { smartWeightsMap } from '@/store/smart'
import { twMerge } from 'tailwind-merge'
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import LatencyTag from './LatencyTag.vue'
import ProxyIcon from './ProxyIcon.vue'

const { t } = useI18n()
const props = withDefaults(
  defineProps<{
    name: string
    active?: boolean
    groupName?: string
    balanceGroupName?: string
    unlockState?: 'matched' | 'untested' | 'unmatched' | null
    // 挂载时把选中的卡片滚到容器中间:ProxyNodeList 的作用域插槽给出(大组虚拟渲染时为 false)。
    // 默认 true 是 main 现有的各个调用点一直这样滚的;上游默认 false、由列表统一传
    autoScroll?: boolean
    // 卡片标题用别的文字(故障转移的页签卡片:标题是页签名 / 角色,name 仍是它在内核里的出站)
    label?: string
    // 卡片图标用别的(URL;故障转移的页签卡片用页签图标,没挑就是父组的);给了空串 = 不显示图标
    icon?: string
    iconScale?: number
    // 显式允许点击(与上游同名 prop):故障转移的上栏页签卡片,groupName 是故障转移父组本身,按组类型判下来
    // 不可点,要由调用方打开。不传 = 沿用老规矩(看所在的组能不能手选),其余调用点行为不变
    clickable?: boolean
  }>(),
  { autoScroll: false },
)
const emit = defineEmits<{ click: [event: MouseEvent] }>()

const cardRef = ref()
// 负载均衡组里「在用」的成员可能不止一个,按实际连接判断;其它组仍按父组件传来的选中状态
const isActive = computed(
  () =>
    isLoadBalanceNodeInUse(props.balanceGroupName ?? props.groupName, props.name) ??
    props.active ??
    false,
)
// 能不能点了切换:调用方显式给了 clickable 就听它的,否则按所在的组判(store/proxies.ts 的 isManualSelectable):
// 站点集 / 手动组的成员可点;自动择优 / 故障转移(含页签子组)的成员不可点——它们走哪个节点不由用户定。
// 故障转移的主备栏例外:那一栏的卡片只换下栏看哪个页签,不改内核的选择,由 FailoverLaneCards 传 clickable
const selectable = computed(() => Boolean(props.clickable) || isManualSelectable(props.groupName))
// 点击只在可选的组里往外发(父组件据此切换);不可选的把事件吞掉,不让它冒泡到外层的折叠开关
const onClick = (event: MouseEvent) => {
  event.stopPropagation()
  if (selectable.value) emit('click', event)
}
const node = computed(() => proxyMap.value[props.name])
// 故障转移的内部子组显示成页签名 / 角色,不露 __fo: 技术 tag
const displayName = computed(
  () => props.label ?? outboundDisplayName(node.value?.name ?? props.name),
)
const shownIcon = computed(() => (props.icon !== undefined ? props.icon : node.value?.icon))
const isLatencyTesting = ref(false)
const typeFormatter = (type: string) => {
  type = type.toLowerCase()
  type = type.replace('shadowsocks', 'ss')
  type = type.replace('hysteria', 'hy')
  type = type.replace('wireguard', 'wg')

  return type
}
const isSmallCard = computed(() => proxyCardSize.value === PROXY_CARD_SIZE.SMALL)
const hoverClass = computed(() => {
  if (isActive.value) {
    return 'bg-primary sm:hover:bg-primary/95'
  }

  return 'sm:hover:bg-(--app-interactive-hover)!'
})
// 组类型(手动选择 / 自动优选 / 负载均衡 / 故障转移)走本地化短名,节点类型仍是缩写(同上游 v0.1.494)
const GROUP_TYPE_SHORT: Record<string, string> = {
  selector: 'groupType_selector_short',
  select: 'groupType_selector_short',
  urltest: 'groupType_urltest_short',
  loadbalance: 'groupType_loadbalance_short',
  fallback: 'groupType_failover_short',
  failover: 'groupType_failover_short',
}
const typeLabel = (type: string) => {
  const key = isFailoverGroup(props.name)
    ? 'groupType_failover_short'
    : GROUP_TYPE_SHORT[
        String(type || '')
          .trim()
          .toLowerCase()
          .replace(/[\s_-]+/g, '')
      ]
  return key ? t(key) : typeFormatter(type)
}
const NATIVE_UDP_TYPES = new Set([
  'hysteria',
  'hy',
  'hysteria2',
  'hy2',
  'tuic',
  'wireguard',
  'wg',
  'amneziawg',
  'awg',
  'shadowquic',
  'juicity',
  'masque',
])
const NON_NODE_TYPES = new Set([
  'direct',
  'reject',
  'block',
  'dns',
  'pass',
  'compatible',
  'rejectdrop',
  'selector',
  'select',
  'urltest',
  'fallback',
  'failover',
  'loadbalance',
  'smart',
])
const udpTransport = (type: string, isGroup = false) => {
  const normalized = String(type || '')
    .trim()
    .toLowerCase()
    .replace(/[\s_-]+/g, '')
  if (isGroup || !normalized || NON_NODE_TYPES.has(normalized)) return 'group'
  return NATIVE_UDP_TYPES.has(normalized) ? 'native' : 'tcp'
}
const udpBadge = computed(() => {
  const current = node.value
  if (!current?.udp) return null
  const label = current.xudp ? 'xudp' : 'udp'
  const transport = udpTransport(current.type ?? '', Boolean(current.all?.length))
  const active = isActive.value
  const native = transport === 'native'
  const className = native
    ? active
      ? 'bg-primary-content/25 text-primary-content ring-1 ring-inset ring-primary-content/35'
      : 'bg-success/15 text-success'
    : active
      ? 'bg-primary-content/15 text-primary-content/80'
      : 'bg-base-content/10 text-base-content/65'
  const tip = native
    ? t('nodeUdpTransportNativeTip')
    : transport === 'tcp'
      ? t('nodeUdpTransportTcpTip')
      : undefined
  return { label, transport, className, tip }
})
const typeDescription = computed(() => {
  if (!node.value) return ''
  const type = typeLabel(node.value.type ?? '')
  const smartUsage = smartWeightsMap.value[props.groupName ?? '']?.[props.name]
  const smartDesc = smartUsage ? t(smartUsage) : ''
  const isV6 = IPv6test.value && getIPv6ByName(node.value.name) ? 'IPv6' : ''
  const unlockDesc =
    props.unlockState === 'untested'
      ? t('unlockPenetrationNodeUntested')
      : props.unlockState === 'unmatched'
        ? t('unlockPenetrationNodeUnmatched')
        : ''

  return [type, smartDesc, isV6, unlockDesc].filter(Boolean).join(isSmallCard.value ? '/' : ' / ')
})

const resolveLatencyTestTarget = (
  name: string,
): { kind: 'group' | 'leaf'; name: string } | null => {
  let current = name
  const visited = new Set<string>()
  for (;;) {
    if (visited.has(current)) return null
    visited.add(current)
    const proxy = proxyMap.value[current]
    if (!proxy) return { kind: 'leaf', name: current }
    if (isFailoverGroup(current)) return { kind: 'group', name: current }
    const type = String(proxy.type || '').toLowerCase()
    if (['urltest', 'loadbalance', 'fallback', 'smart'].includes(type))
      return { kind: 'group', name: current }
    if (type === 'selector' && proxy.all?.length) {
      const next = proxy.now
      if (!next || next === current) return null
      current = next
      continue
    }
    return { kind: 'leaf', name: current }
  }
}

const latencyTipAnimationClass = ref<string[]>([])
const handlerLatencyTest = async () => {
  if (isLatencyTesting.value) return

  isLatencyTesting.value = true
  try {
    // 511:先沿 selector 当前选中项找到实际目标;目标是自动择优 / 负载均衡 / 故障转移 /
    // 智能组时测整个组(/group/<name>/delay 强制重测所有成员),否则测这个节点。
    const target = resolveLatencyTestTarget(props.name)
    if (target?.kind === 'group') {
      await proxyGroupLatencyTest(target.name, { displayName: props.name, keyName: props.name })
    } else if (target) {
      await proxyLatencyTest(
        props.name,
        getEffectiveTestUrl(props.name, props.groupName),
        props.groupName,
      )
    }
    isLatencyTesting.value = false
  } catch {
    isLatencyTesting.value = false
  }

  if (
    [
      PROXY_SORT_TYPE.LATENCY_ASC,
      PROXY_SORT_TYPE.LATENCY_DESC,
      PROXY_SORT_TYPE.SCORE_ASC,
      PROXY_SORT_TYPE.SCORE_DESC,
    ].includes(proxySortType.value) &&
    cardRef.value
  ) {
    const classList = ['bg-info/20!', 'transition-colors', 'duration-1500']

    scrollIntoCenter(cardRef.value)
    latencyTipAnimationClass.value = classList
    setTimeout(() => {
      latencyTipAnimationClass.value = []
    }, 1500)
  }
}

onMounted(() => {
  if (props.autoScroll && isActive.value) {
    setTimeout(() => {
      scrollIntoCenter(cardRef.value)
    }, 300)
  }
})
</script>

<style scoped>
.tooltip:before {
  z-index: 20;
}
</style>
