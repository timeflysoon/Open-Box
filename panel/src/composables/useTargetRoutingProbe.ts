// 「改分流」目标连通性探测:逐组/一键测试的状态机(对齐上游 v0.1.526)。
// 测试结果按出口缓存;添加 pending 项时保留结果(同一个出口 key),目标/端口变化或弹窗关闭时重置。
import { probeTargetURL, type OpenboxTargetRoutingLookup } from '@/api/openbox'
import { dismissNotification, showNotification } from '@/helper/notification'
import { computed, onBeforeUnmount, reactive, ref, watch, type Ref } from 'vue'
import { useI18n } from 'vue-i18n'

export interface RoutingTestState {
  kind: 'running' | 'ok' | 'failed' | 'certificate' | 'response' | 'unknown'
  ms?: number
  detail?: string
}

export interface RoutingTestItem {
  name: string
  outbound?: string
  probeOutbound?: string
}

const TEST_KEY = 'target-routing-test'

const timeoutSignal = (ms: number, parent?: AbortSignal) => {
  const ctrl = new AbortController()
  const onAbort = () => ctrl.abort(parent?.reason)
  if (parent) {
    if (parent.aborted) onAbort()
    else parent.addEventListener('abort', onAbort, { once: true })
  }
  const timer = globalThis.setTimeout(() => {
    ctrl.abort(new DOMException('The operation timed out.', 'TimeoutError'))
  }, ms)
  return {
    signal: ctrl.signal,
    cleanup: () => {
      globalThis.clearTimeout(timer)
      parent?.removeEventListener('abort', onAbort)
    },
  }
}

export function useTargetRoutingProbe(
  lookup: Ref<OpenboxTargetRoutingLookup | undefined>,
  port: () => number | string | null | undefined,
) {
  const { t } = useI18n()
  const states = reactive(new Map<string, RoutingTestState>())
  const testingAll = ref(false)
  let controller = new AbortController()
  let chain: Promise<void> | undefined

  const endpoint = computed(() => {
    const host = lookup.value?.probeTarget
    if (!host) return
    const raw = port()
    const p = raw === null || raw === undefined || raw === '' ? NaN : Number(raw)
    const portNum = Number.isInteger(p) && p > 0 && p <= 65535 ? p : 443
    const httpPort = [80, 8000, 8080, 8888].includes(portNum)
    const hostPort = `${host.includes(':') ? `[${host}]` : host}:${portNum}`
    return { url: `${httpPort ? 'http' : 'https'}://${hostPort}/`, label: `${httpPort ? 'HTTP' : 'TLS'} · ${hostPort}` }
  })
  const testLabel = computed(() => endpoint.value?.label ?? '')

  // 出口 key:策略项优先 probeOutbound,命中项优先 outbound 再回查策略
  const outboundOf = (item: RoutingTestItem & { id?: string }) => {
    if ('id' in item) return item.probeOutbound || item.name
    const name = item.outbound || item.name
    return lookup.value?.policies.find((policy) => policy.name === name)?.probeOutbound || name
  }
  const stateFor = (item: RoutingTestItem & { id?: string }) => states.get(outboundOf(item))

  const reset = () => {
    controller.abort()
    controller = new AbortController()
    chain = undefined
    testingAll.value = false
    states.clear()
    dismissNotification(TEST_KEY)
  }
  watch([lookup, port], reset, { flush: 'sync' })
  onBeforeUnmount(() => {
    reset()
    dismissNotification('target-routing-incomplete')
    dismissNotification('target-routing-error')
  })

  const test = (item: RoutingTestItem & { id?: string }) => {
    const outbound = outboundOf(item)
    const url = endpoint.value?.url
    if (!url || !outbound || states.get(outbound)?.kind === 'running') return
    dismissNotification(TEST_KEY)
    if ('outbound' in item && item.outbound === 'block') {
      states.set(outbound, { kind: 'failed' })
      return
    }
    const signal = controller.signal
    states.set(outbound, { kind: 'running' })
    const run = () => execute(item, outbound, url, signal)
    const next = chain ? chain.then(run) : run()
    chain = next
    void next.finally(() => {
      if (chain === next) chain = undefined
    })
    return next
  }

  const execute = async (item: RoutingTestItem, outbound: string, url: string, signal: AbortSignal) => {
    if (signal.aborted) return
    const { signal: requestSignal, cleanup } = timeoutSignal(15_000, signal)
    try {
      const result = await probeTargetURL(url, outbound, requestSignal)
      if (signal.aborted) return
      if (!result) throw new Error()
      if (result.blocked) states.set(outbound, { kind: 'failed' })
      else if (result.status && (result.status === 407 || result.status >= 500))
        states.set(outbound, { kind: 'unknown', detail: `HTTP ${result.status}` })
      else if (result.ok || result.status)
        states.set(outbound, {
          kind: 'ok',
          ms: result.delayMs,
          detail: result.status ? `HTTP ${result.status}` : undefined,
        })
      else if (result.certificateError) states.set(outbound, { kind: 'certificate' })
      else if (result.nonTLSResponse) states.set(outbound, { kind: 'response' })
      else if (result.delayMs) states.set(outbound, { kind: 'failed', detail: result.error })
      else throw new Error(result.error)
    } catch (err) {
      if (signal.aborted) return
      states.set(outbound, { kind: 'unknown' })
      const message = t('connectionRoutingTestError', { name: item.name, endpoint: testLabel.value })
      showNotification({
        key: TEST_KEY,
        raw: true,
        type: 'alert-error',
        content: err instanceof Error && err.message ? `${message} · ${err.message}` : message,
      })
    } finally {
      cleanup()
    }
  }

  const testAll = async (items: Array<RoutingTestItem & { id?: string }>) => {
    if (testingAll.value || !endpoint.value || !items.length) return
    const signal = controller.signal
    testingAll.value = true
    try {
      for (const item of items) void test(item)
      await chain
    } finally {
      if (!signal.aborted) testingAll.value = false
    }
  }

  return { testLabel, stateFor, test, testAll, testingAll }
}
