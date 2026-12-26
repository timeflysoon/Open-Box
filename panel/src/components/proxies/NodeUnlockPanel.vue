<!-- 解锁检测:经这个节点逐一探 6 个流媒体 + 6 个 AI 服务,按 HTTP 状态给出可访问 / 仅自制剧 / 受限 / 封禁 / 不可访问。
     服务端自带 30 分钟缓存,refresh 走 ?refresh:真时跳过缓存(15 秒内的重复刷新仍给缓存)。
     对齐上游 v0.1.511 的 NodeUnlockPanel:两张表(流媒体 / AI)、每行「服务名 + 状态徽章」,
     全部失败时保留上一次结果并提示「全部失败或超时」。 -->
<template>
  <div class="flex h-full flex-col gap-2 overflow-y-auto">
    <!-- 第一次打开、还没有任何结果时只留一个转圈 -->
    <div
      v-if="loading && !result"
      class="flex flex-1 items-center justify-center gap-2 opacity-60"
    >
      <span class="loading loading-spinner loading-xs" />
      <span class="text-xs">{{ $t('nodeTipUnlock') }}</span>
    </div>
    <p
      v-else-if="error && !result"
      class="border-error/30 bg-error/10 text-error rounded-lg border px-3 py-2 text-xs"
    >
      {{ error }}
    </p>
    <template v-else-if="result">
      <div
        v-for="section in sections"
        :key="section.key"
        class="flex flex-col gap-1"
      >
        <div class="text-base-content/55 text-xs font-medium">
          {{ $t(section.titleKey) }}
        </div>
        <div
          v-for="row in section.rows"
          :key="row.id"
          class="flex items-center justify-between gap-2 text-xs"
        >
          <span class="min-w-0 truncate">{{ row.name }}</span>
          <span class="inline-flex shrink-0 items-center justify-end gap-1.5 whitespace-nowrap">
            <span
              class="h-1.5 w-1.5 rounded-full"
              :class="row.dotClass"
            />
            <span :class="['w-20 text-right', row.textClass]">{{ $t(row.labelKey) }}</span>
          </span>
        </div>
      </div>
    </template>
  </div>
</template>

<script setup lang="ts">
import type { OpenboxNodeUnlock, OpenboxNodeUnlockItem } from '@/api/openbox'
import { fetchNodeUnlock } from '@/api/openbox'
import { showNotification } from '@/helper/notification'
import { computed, onMounted, ref } from 'vue'

const props = defineProps<{ name: string }>()

// 服务名与上游一致:固定英文品牌名,不进语言包
const NAMES: Record<string, string> = {
  tiktok: 'TikTok',
  primevideo: 'Amazon Prime',
  disneyplus: 'Disney+',
  netflix: 'Netflix',
  max: 'HBO MAX',
  '4gtv': '4GTV',
  chatgpt: 'ChatGPT',
  claude: 'Claude',
  gemini: 'Gemini',
  copilot: 'Copilot',
  grok: 'Grok',
  dola: 'Dola',
}

const LAYOUT = [
  { key: 'streaming' as const, titleKey: 'nodeUnlockStreaming' },
  { key: 'ai' as const, titleKey: 'nodeUnlockAI' },
]

const loading = ref(false)
const error = ref('')
const result = ref<OpenboxNodeUnlock | null>(null)
let seq = 0
let controller: AbortController | null = null

// 有没有结论:全是 failed 时算「没结论」
const decisive = (r: OpenboxNodeUnlock | null) =>
  !!r && [...r.streaming, ...r.ai].some((it) => it.status !== 'failed')

// 状态 → 文案键与配色(与上游 v0.1.511 的映射逐条一致)
const styleOf = (item: OpenboxNodeUnlockItem) => {
  const detail = (item.detail || '').trim().toLowerCase()
  switch (item.status) {
    case 'yes':
      return item.id === 'netflix' || detail === 'full'
        ? { labelKey: 'nodeUnlockFull', dotClass: 'bg-success', textClass: 'text-success' }
        : { labelKey: 'nodeUnlockAvailable', dotClass: 'bg-success', textClass: 'text-success' }
    case 'originals':
      return { labelKey: 'nodeUnlockOriginals', dotClass: 'bg-warning', textClass: 'text-warning' }
    case 'restricted':
      return detail === 'rate_limit'
        ? { labelKey: 'nodeUnlockRateLimit', dotClass: 'bg-warning', textClass: 'text-warning' }
        : { labelKey: 'nodeUnlockRestricted', dotClass: 'bg-warning', textClass: 'text-warning' }
    case 'banned':
      return detail === 'vpn'
        ? { labelKey: 'nodeUnlockVpnBanned', dotClass: 'bg-error', textClass: 'text-error' }
        : { labelKey: 'nodeUnlockBanned', dotClass: 'bg-error', textClass: 'text-error' }
    case 'no':
      return {
        labelKey: 'nodeUnlockUnavailable',
        dotClass: 'bg-base-content/25',
        textClass: 'text-base-content/50',
      }
    default:
      return item.id === 'chatgpt' && detail === 'challenge'
        ? {
            labelKey: 'nodeUnlockChallenge',
            dotClass: 'bg-base-content/25',
            textClass: 'text-base-content/50',
          }
        : detail === 'timeout'
          ? {
              labelKey: 'nodeUnlockTimeout',
              dotClass: 'bg-base-content/25',
              textClass: 'text-base-content/50',
            }
          : {
              labelKey: 'nodeUnlockFailed',
              dotClass: 'bg-base-content/25',
              textClass: 'text-base-content/50',
            }
  }
}

const rowsOf = (list: OpenboxNodeUnlockItem[] | undefined) =>
  (list || []).map((item) => ({ id: item.id, name: NAMES[item.id] ?? item.id, ...styleOf(item) }))

const sections = computed(() => {
  const r = result.value
  if (!r) return []
  return LAYOUT.map((s) => ({ ...s, rows: rowsOf(s.key === 'streaming' ? r.streaming : r.ai) }))
})

const load = async (refresh = false) => {
  if (loading.value) return
  const at = props.name
  const id = ++seq
  controller?.abort()
  const current = new AbortController()
  controller = current
  const had = decisive(result.value)
  loading.value = true
  error.value = ''
  try {
    const res = await fetchNodeUnlock(at, refresh, current.signal)
    if (id !== seq || props.name !== at) return
    // 这一轮全失败、上一次有结论 → 保留上一次,提示「全部失败或超时」
    if (!decisive(res) && had) {
      showNotification({ content: 'nodeUnlockAllFailed', type: 'alert-warning' })
    } else {
      result.value = res
      if (decisive(res)) {
        if (refresh)
          showNotification({ content: 'nodeUnlockRefreshComplete', type: 'alert-success' })
      } else {
        showNotification({ content: 'nodeUnlockAllFailed', type: 'alert-warning' })
      }
    }
  } catch (err) {
    if (id !== seq || props.name !== at || current.signal.aborted) return
    const message = err instanceof Error ? err.message : String(err)
    showNotification({
      content: result.value ? 'nodeUnlockRefreshFailed' : 'nodeUnlockLoadFailed',
      params: { message },
      type: 'alert-error',
    })
    error.value = `${message}`
  } finally {
    if (id === seq) loading.value = false
  }
}

const refresh = () => load(true)

defineExpose({ loading: computed(() => loading.value), refresh })

onMounted(() => {
  void load(false)
})
</script>
