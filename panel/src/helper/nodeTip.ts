import { isSingBox } from '@/api'
import { NOT_CONNECTED } from '@/constant'
import { getColorForLatency } from '@/helper'
import { latencyReasonText } from '@/helper/latencyReason'
import { useTooltip } from '@/helper/tooltip'
import NodeLatencyTip from '@/components/proxies/NodeLatencyTip.vue'
import { MAX_LATENCY_HISTORY, getRecentLatencyHistory, latencyHistoryVersion, type LatencySample } from '@/store/latencyHistory'
import { getHistoryByName, getManagedHistoryByName, getNowProxyNodeName, hasManagedTestGroup, proxyMap } from '@/store/proxies'
import { independentLatencyTest, speedtestTimeout } from '@/store/settings'
import dayjs from 'dayjs'
import type { Props } from 'tippy.js'
import { createVNode, render, watch, type AppContext, type WatchStopHandle } from 'vue'

// 节点浮层(时间线 / 页签)的构建逻辑。延迟胶囊(LatencyTag)悬停弹它,折叠圆点(ProxyPreview)点击弹它。
export type NodeTipTarget = {
  name: string
  groupName?: string
  // 看谁的时间线:组卡片标题的标签 name 是当前所选节点,时间线却要看组自己的
  timelineName?: string
}

const { showTip, hideTip } = useTooltip()

// 最近 10 次结果,新的在上:mihomo 的独立测试模式内核自己留了多条,照用;sing-box 每个节点只留
// 最新一次,用服务端攒的时间线(store/latencyHistory.ts),一条都没攒到就退回内核那一条。
// 组看组自己的时间线(每笔带当时选中的节点),节点看节点的;标签本身显示的是当前所选节点的延迟
const timelineTarget = (name: string, timelineName?: string) => {
  if (timelineName) return timelineName
  return proxyMap.value[name]?.all?.length ? name : getNowProxyNodeName(name)
}
// 不是真节点的出站:没有入口服务器可查,不出「节点信息」页签
export const NON_NODE_TYPES = new Set(['direct', 'reject', 'block', 'dns', 'pass', 'compatible', 'rejectdrop', 'selector', 'urltest', 'fallback', 'loadbalance', 'smart'])
// 标签属于一个真节点(不是组、不是内置出站、也不是看组时间线的那个)才有节点信息可看
export const infoNodeOf = (name: string, timelineName?: string) => {
  if (timelineName) return null
  const node = proxyMap.value[name]
  if (!node || node.all?.length || NON_NODE_TYPES.has(String(node.type || '').toLowerCase())) return null
  return node
}
// 511 It():托管组(自动择优/故障转移/负载均衡)看按组测速地址过滤后的时间线,故障转移并上当前页签的实时结果;
// 独立延迟测试(非 sing-box)按节点自己的测速地址历史;普通节点先看本地攒的服务端时间线,没有再看兜底历史
const historySamples = (list: { time: string; delay: number; node?: string; reason?: string; url?: string; expected?: string }[]) =>
  [...list].reverse().slice(0, MAX_LATENCY_HISTORY).map((h) => ({
    time: h.time,
    delay: h.delay,
    node: h.node,
    reason: h.reason,
    url: h.url,
    expected: h.expected,
  }))
const recentHistory = (t: NodeTipTarget): LatencySample[] => {
  const name = t.name
  const target = timelineTarget(name, t.timelineName)
  const fromHistory = (): LatencySample[] => historySamples(getHistoryByName(name, t.groupName) ?? [])
  // 521:叶子节点直接走 getHistoryByName(按有效测速地址/期望状态过滤),不再读原始服务端历史;
  // 只有组(含策略卡片 timelineName 指向的组)才看组自己的时间线。
  if (!proxyMap.value[target]?.all?.length) return fromHistory()
  if (hasManagedTestGroup(name, t.groupName)) {
    const managed = getManagedHistoryByName(target, t.groupName)
    return managed.length ? historySamples(managed) : fromHistory()
  }
  if (independentLatencyTest.value && !isSingBox.value) return fromHistory()
  const own = getRecentLatencyHistory(target)
  if (own.length) return own
  return fromHistory()
}
// 类名要写全,Tailwind 只编它在源码里见过的类;从 text-* 动态拼 bg-* 会被裁掉
const dotColor = (delay: number) => {
  if (delay === NOT_CONNECTED) return 'bg-high-latency'
  switch (getColorForLatency(delay)) {
    case 'text-low-latency': return 'bg-low-latency'
    case 'text-medium-latency': return 'bg-medium-latency'
    case 'text-high-latency': return 'bg-high-latency'
    default: return 'bg-gray-400'
  }
}
// 竖着的时间线:浮层里刷新测速以后也靠它重建。固定 10 行:不足的空行放在上面(— / — ms),
// 实测的新的在上、紧接在空行下面;右边除了数值还有一根按本组最大延迟折算长度的进度条
const buildHistoryList = (history: LatencySample[]) => {
  // 组的样本在时间上面用小字标出那一笔是当时选中的哪个节点测出来的
  const withNode = history.some((item) => Boolean(item.node))
  const slots: (LatencySample | null)[] = [
    ...Array(Math.max(0, MAX_LATENCY_HISTORY - history.length)).fill(null),
    ...history.slice(0, MAX_LATENCY_HISTORY),
  ]
  const timeout = Number(speedtestTimeout.value) || 5000
  // 失败的按超时时间算满格;其余按这批里最大的那条折算
  const maxDelay = Math.max(1, ...history.map((item) => (item.delay === NOT_CONNECTED ? timeout : item.delay)).filter(Number.isFinite))
  const historyList = document.createElement('div')
  // 顶部留出箭头的位置:箭头探出第一行 0.45rem + 自身 7px,pt-3 的 12px 刚好包住它
  historyList.className = 'mx-auto grid h-full w-fit max-w-full grid-cols-[auto_1rem_auto] grid-rows-[repeat(10,minmax(0,1fr))] items-stretch gap-x-2 pt-3 pb-1'
  historyList.dataset.nodeDetectionHistory = 'latency'
  slots.forEach((item, i) => {
    const time = document.createElement('div')
    time.className = `flex flex-col items-end justify-center ${withNode ? 'py-0.5' : ''}`
    if (withNode && item) {
      const node = document.createElement('div')
      node.className = 'text-[10px] leading-tight opacity-70'
      node.textContent = item.node || ''
      time.append(node)
    }
    const stamp = document.createElement('div')
    stamp.className = 'text-xs leading-tight tabular-nums'
    stamp.textContent = item ? dayjs(item.time).format('YYYY-MM-DD HH:mm:ss') : '—'
    if (!item) stamp.classList.add('text-base-content/30')
    time.append(stamp)

    // 行高跟着左边那格走(组的样本是两行),线从上到下连着
    const cell = document.createElement('div')
    cell.className = 'relative flex min-h-6 items-center justify-center'
    const line = document.createElement('div')
    line.className = 'absolute bottom-0 left-1/2 w-px -translate-x-1/2'
    line.style.background = 'color-mix(in srgb, currentColor 45%, transparent)'
    line.style.top = i === 0 ? '-0.3rem' : '0'
    cell.append(line)
    if (i === 0) {
      const arrow = document.createElement('div')
      arrow.className = 'border-x-transparent absolute left-1/2 -translate-x-1/2 border-x-[4px] border-b-[7px]'
      arrow.style.top = '-0.45rem'
      arrow.style.borderBottomColor = 'color-mix(in srgb, currentColor 55%, transparent)'
      cell.append(arrow)
    }
    const dotWrap = document.createElement('div')
    dotWrap.className = 'relative z-10 h-2.5 w-2.5 rounded-full'
    dotWrap.style.backgroundColor = 'var(--color-base-100)'
    const dot = document.createElement('span')
    dot.className = `block h-full w-full rounded-full ${item ? dotColor(item.delay) : 'bg-base-content/10'}`
    dotWrap.append(dot)
    cell.append(dotWrap)

    const latency = document.createElement('div')
    const failed = item?.delay === NOT_CONNECTED
    latency.className = `flex min-w-0 items-center gap-2 text-xs tabular-nums ${
      item ? (failed ? 'text-high-latency' : getColorForLatency(item.delay)) : 'text-base-content/30'
    }`
    const barWrap = document.createElement('span')
    barWrap.className = 'flex h-[6px] w-12 shrink-0 items-center'
    barWrap.dataset.detectionValueBar = 'latency'
    barWrap.dataset.detectionSlot = item ? 'filled' : 'empty'
    barWrap.setAttribute('aria-hidden', 'true')
    const bar = document.createElement('span')
    bar.className = `detection-bar h-full ${item ? dotColor(item.delay) : 'bg-base-content/10'}`
    const barValue = item ? (failed ? timeout : item.delay) : 0
    bar.style.width = `${item ? Math.min(100, Math.max(0, (barValue / maxDelay) * 100)) : 100}%`
    barWrap.append(bar)
    const text = document.createElement('span')
    text.className = 'min-w-0 wrap-break-word'
    text.textContent = item ? (failed ? latencyReasonText(item.reason) : `${item.delay}ms`) : '— ms'
    latency.append(barWrap, text)

    historyList.append(time, cell, latency)
  })
  return historyList
}
// 悬停 / 点击一个节点(或组)时的浮层:有真节点就是「测速延时 / 带宽 / 节点信息」几个页签,不是真节点就是一条时间线。
// 返回有没有弹出来(没有历史也没有节点信息可看就不弹,调用方可以退回简单提示)。
// extra 盖掉默认的 tippy 配置(圆点用点击触发);showName 在浮层标题下面多写一行节点名。
export type NodeTipTab = 'latency' | 'bandwidth' | 'score' | 'unlock' | 'info' | 'risk'

export const showNodeTip = (
  e: Event,
  target: NodeTipTarget,
  appContext: AppContext | null,
  extra: Partial<Props> & {
    showName?: boolean
    rich?: boolean
    initialTab?: NodeTipTab
    testable?: boolean
  } = {},
): boolean => {
  const { showName, rich: richExtra, initialTab, testable, ...tippyConfig } = extra
  const history = recentHistory(target)
  const node = infoNodeOf(target.name, target.timelineName)
  const rich = richExtra ?? !!node

  // 非富浮层(组时间线):没有历史就不弹
  if (!rich && !history.length) return false
  // 富浮层:没有历史也没有节点信息可查时不弹(与上游 rich 判定一致)
  if (rich && !history.length && !node && !richExtra) return false

  const historyList = buildHistoryList(history)

  // 不是真节点 / 非富模式:浮层就是时间线本身
  if (!rich) {
    const host = document.createElement('div')
    host.append(historyList)
    let stopVersionWatch: WatchStopHandle | null = null
    const refreshTimeline = () => {
      host.replaceChildren(buildHistoryList(recentHistory(target)))
    }
    showTip(e, host, {
      delay: [1000, 150],
      trigger: 'mouseenter',
      touch: e.type === 'click',
      interactive: true,
      interactiveBorder: 8,
      theme: 'base node-latency',
      ...tippyConfig,
      onShow: () => {
        refreshTimeline()
        stopVersionWatch?.()
        stopVersionWatch = watch(latencyHistoryVersion, refreshTimeline)
      },
      onDestroy: () => {
        stopVersionWatch?.()
        stopVersionWatch = null
      },
    })
    return true
  }

  // 真节点:浮层是「测速延时 / 带宽 / 评分 / 解锁 / 节点 / 风险」页签,打开时才挂上去,关了就卸掉
  const host = document.createElement('div')
  let mounted = false
  showTip(e, host, {
    delay: [1000, 150],
    trigger: 'mouseenter',
    touch: e.type === 'click',
    interactive: true,
    interactiveBorder: 8,
    theme: 'base node-latency',
    maxWidth: 'none',
    ...tippyConfig,
    onShow: () => {
      if (mounted) return
      const vnode = createVNode(NodeLatencyTip, {
        name: target.name,
        udp: !!node?.udp,
        history: historyList,
        groupName: target.groupName,
        showName,
        initialTab,
        testable: !!testable,
        makeHistory: () => buildHistoryList(recentHistory(target)),
        onClose: hideTip,
      })
      vnode.appContext = appContext
      render(vnode, host)
      mounted = true
    },
    onDestroy: () => {
      if (mounted) render(null, host)
      mounted = false
    },
  })
  return true
}
