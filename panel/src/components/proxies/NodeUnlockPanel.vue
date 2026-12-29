<!-- 解锁检测:经这个节点逐一探 6 个流媒体 + 6 个 AI 服务,按 HTTP 状态给出可访问 / 仅自制剧 / 受限 / 封禁 / 不可访问。
     服务端自带 30 分钟缓存;526 起没有缓存且非手动刷新时先返回 12 个「未检测」占位,
     refresh 走 ?refresh:真时跳过缓存(15 秒内的重复刷新仍给缓存)才真的探测。
     对齐上游 v0.1.526 的 NodeUnlockPanel:三列网格(平台 / 地区 / 状态)、按流媒体与 AI 分组、
     每项带检测时间提示;首次加载显示同结构的骨架,没有任何结果时给刷新按钮。 -->
<template>
  <div
    class="node-unlock-pane flex h-full w-full min-w-0 flex-col overflow-x-hidden overflow-y-auto pr-1 text-xs leading-4"
    data-node-unlock=""
    :aria-busy="loading || undefined"
  >
    <!-- 第一次打开、还没有任何结果时:按平台固定顺序显示骨架 -->
    <div
      v-if="loading && !hasData"
      class="grid grid-cols-[minmax(5.25rem,1fr)_minmax(0,auto)_minmax(5.25rem,1fr)] content-start gap-x-2 gap-y-[5px]"
      data-node-unlock-skeleton=""
    >
      <div
        class="col-span-3 grid grid-cols-subgrid gap-y-[5px]"
        role="group"
        :aria-label="$t('nodeUnlockStreaming')"
      >
        <div
          v-for="(item, index) in STREAMING_PLATFORMS"
          :key="item.id"
          class="col-span-3 grid grid-cols-subgrid items-center rounded-xs"
        >
          <span
            class="text-base-content/55 shrink-0 justify-self-start text-left whitespace-nowrap"
            data-node-unlock-col="platform"
            >{{ item.name }}</span
          >
          <span
            v-if="STREAMING_SKELETON_WIDTHS[index]"
            :class="[
              'unlock-skeleton-bar bg-base-content/10 h-3.5 justify-self-start rounded',
              STREAMING_SKELETON_WIDTHS[index],
            ]"
            data-node-unlock-col="region"
            aria-hidden="true"
          ></span>
          <span
            v-else
            data-node-unlock-col="region"
            aria-hidden="true"
          ></span>
          <span
            class="unlock-skeleton-bar bg-base-content/10 h-3.5 w-14 justify-self-end rounded"
            data-node-unlock-col="status"
            aria-hidden="true"
          ></span>
        </div>
      </div>
      <div
        role="separator"
        class="border-base-content/10 col-span-3 my-1 border-t"
      ></div>
      <div
        class="col-span-3 grid grid-cols-subgrid gap-y-[5px]"
        role="group"
        :aria-label="$t('nodeUnlockAI')"
      >
        <div
          v-for="(item, index) in AI_PLATFORMS"
          :key="item.id"
          class="col-span-3 grid grid-cols-subgrid items-center rounded-xs"
        >
          <span
            class="text-base-content/55 shrink-0 justify-self-start text-left whitespace-nowrap"
            data-node-unlock-col="platform"
            >{{ item.name }}</span
          >
          <span
            :class="[
              'unlock-skeleton-bar bg-base-content/10 h-3.5 justify-self-start rounded',
              AI_SKELETON_WIDTHS[index],
            ]"
            data-node-unlock-col="region"
            aria-hidden="true"
          ></span>
          <span
            class="unlock-skeleton-bar bg-base-content/10 h-3.5 w-14 justify-self-end rounded"
            data-node-unlock-col="status"
            aria-hidden="true"
          ></span>
        </div>
      </div>
    </div>

    <!-- 有结果(或未检测占位):三列网格,按分组渲染 -->
    <div
      v-else-if="hasData"
      class="grid grid-cols-[minmax(5.25rem,1fr)_minmax(0,auto)_minmax(5.25rem,1fr)] content-start gap-x-2 gap-y-[5px]"
      data-node-unlock-grid=""
    >
      <template
        v-for="(section, sectionIndex) in sections"
        :key="section.key"
      >
        <div
          v-if="
            sectionIndex > 0 &&
            section.rows.length > 0 &&
            sections[sectionIndex - 1].rows.length > 0
          "
          role="separator"
          class="border-base-content/10 col-span-3 my-1 border-t"
        ></div>
        <div
          class="col-span-3 grid grid-cols-subgrid gap-y-[5px]"
          role="group"
          :aria-label="$t(section.titleKey)"
          :data-node-unlock-section="section.key"
        >
          <div
            v-for="row in section.rows"
            :key="row.item.id"
            :title="row.checkedAtTip"
            class="hover:bg-base-content/5 col-span-3 grid grid-cols-subgrid items-center rounded-xs transition-colors duration-150"
            :data-node-unlock-item="row.item.id"
            :data-node-unlock-status="row.item.status"
          >
            <span
              :class="[
                'shrink-0 justify-self-start text-left whitespace-nowrap',
                row.meta.muted ? 'text-base-content/60' : 'text-base-content',
              ]"
              data-node-unlock-col="platform"
              >{{ row.item.name }}</span
            >
            <span
              v-if="row.region"
              class="text-base-content/70 flex min-w-0 items-center justify-start gap-1"
              data-node-unlock-col="region"
            >
              <CountryFlag
                v-if="row.region.flagCode"
                :code="row.region.flagCode"
                :size="12"
                title=""
              />
              <span
                v-if="row.region.name"
                class="min-w-0 truncate"
                >{{ row.region.name }}</span
              >
              <span
                v-if="row.region.code"
                class="shrink-0 tabular-nums opacity-75"
                >{{ row.region.name ? `(${row.region.code})` : row.region.code }}</span
              >
            </span>
            <span
              v-else
              data-node-unlock-col="region"
              aria-hidden="true"
            ></span>
            <span
              class="inline-flex items-center justify-end gap-1.5 justify-self-end whitespace-nowrap"
              data-node-unlock-col="status"
            >
              <span
                :class="['size-1.5 shrink-0 rounded-full', row.meta.dotClass]"
                aria-hidden="true"
              ></span>
              <span :class="row.meta.textClass">{{ $t(row.meta.labelKey) }}</span>
            </span>
          </div>
        </div>
      </template>
    </div>

    <!-- 没有任何结果:空态 + 刷新 -->
    <div
      v-else
      class="text-base-content/50 flex flex-1 flex-col items-center justify-center gap-2"
      data-node-unlock-empty=""
    >
      <span>{{ $t('noData') }}</span>
      <button
        type="button"
        class="btn btn-ghost btn-xs text-base-content/60"
        :disabled="loading"
        @click="load(true)"
      >
        <ArrowPathIcon
          class="size-3.5"
          aria-hidden="true"
        />
        {{ $t('refresh') }}
      </button>
    </div>
  </div>
</template>

<script setup lang="ts">
import type { OpenboxNodeUnlock, OpenboxNodeUnlockItem } from '@/api/openbox'
import { fetchNodeUnlock } from '@/api/openbox'
import CountryFlag from '@/components/common/CountryFlag.vue'
import { countryName, findCountry } from '@/constant/countries'
import { dismissNotification, showNotification } from '@/helper/notification'
import { ArrowPathIcon } from '@heroicons/vue/24/outline'
import dayjs from 'dayjs'
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'

const props = defineProps<{ name: string }>()
const { locale, t } = useI18n()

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
const STREAMING_PLATFORMS = [
  { id: 'tiktok', name: 'TikTok' },
  { id: 'primevideo', name: 'Amazon Prime' },
  { id: 'disneyplus', name: 'Disney+' },
  { id: 'netflix', name: 'Netflix' },
  { id: 'max', name: 'HBO MAX' },
  { id: '4gtv', name: '4GTV' },
]
const AI_PLATFORMS = [
  { id: 'chatgpt', name: 'ChatGPT' },
  { id: 'claude', name: 'Claude' },
  { id: 'gemini', name: 'Gemini' },
  { id: 'copilot', name: 'Copilot' },
  { id: 'grok', name: 'Grok' },
  { id: 'dola', name: 'Dola' },
]
const STREAMING_SKELETON_WIDTHS = ['w-20', 'w-16', 'w-20', 'w-20', 'w-20', '']
const AI_SKELETON_WIDTHS = ['w-16', 'w-16', 'w-16', 'w-16', 'w-16', 'w-16']

type Meta = {
  labelKey: string
  muted: boolean
  dotClass: string
  textClass: string
}

// 状态 → 文案键与配色(与 526 Pa 的映射逐条一致)
const styleOf = (item: OpenboxNodeUnlockItem): Meta => {
  const detail = String(item.detail || '')
    .trim()
    .toLowerCase()
  switch (item.status) {
    case 'yes':
      return item.id === 'netflix' || detail === 'full'
        ? {
            labelKey: 'nodeUnlockFull',
            muted: false,
            dotClass: 'bg-success',
            textClass: 'text-success',
          }
        : {
            labelKey: 'nodeUnlockAvailable',
            muted: false,
            dotClass: 'bg-success',
            textClass: 'text-success',
          }
    case 'originals':
      return {
        labelKey: 'nodeUnlockOriginals',
        muted: false,
        dotClass: 'bg-warning',
        textClass: 'text-warning',
      }
    case 'restricted':
      return {
        labelKey: detail === 'rate_limit' ? 'nodeUnlockRateLimit' : 'nodeUnlockRestricted',
        muted: false,
        dotClass: 'bg-warning',
        textClass: 'text-warning',
      }
    case 'banned':
      return {
        labelKey: detail === 'vpn' ? 'nodeUnlockVpnBanned' : 'nodeUnlockBanned',
        muted: false,
        dotClass: 'bg-error',
        textClass: 'text-error',
      }
    case 'no':
      return {
        labelKey: 'nodeUnlockUnavailable',
        muted: true,
        dotClass: 'bg-base-content/25',
        textClass: 'text-base-content/50',
      }
    case 'untested':
      return {
        labelKey: 'nodeUnlockUntested',
        muted: true,
        dotClass: 'bg-base-content/20',
        textClass: 'text-base-content/45',
      }
    default:
      return {
        labelKey:
          item.id === 'chatgpt' && detail === 'challenge'
            ? 'nodeUnlockChallenge'
            : detail === 'timeout'
              ? 'nodeUnlockTimeout'
              : 'nodeUnlockFailed',
        muted: true,
        dotClass: 'bg-base-content/25',
        textClass: 'text-base-content/50',
      }
  }
}

type Region = { raw: string; flagCode: string; name: string; code: string }

// 地区列(与 526 Wa 一致):TOR/T1 → Tor;两位字母 → 国旗 + 当前语言地区名 + 代码(如 美国 (US);
// 本地国家表认不出时尝试 Intl.DisplayNames);其它原文照显、不带旗。
const regionName = (code: string, loc: string) => {
  const c = findCountry(code)
  if (c) return countryName(c, loc)
  try {
    const name = new Intl.DisplayNames([loc], { type: 'region' }).of(code) || ''
    return name.toUpperCase() !== code ? name : ''
  } catch {
    return ''
  }
}
const regionOf = (raw: string | undefined, loc: string): Region | null => {
  const s = String(raw || '')
    .trim()
    .toUpperCase()
  if (!s) return null
  if (s === 'TOR' || s === 'T1') return { raw: 'TOR', flagCode: '', name: 'Tor', code: '' }
  if (/^[A-Z]{2}$/.test(s)) return { raw: s, flagCode: s, name: regionName(s, loc), code: s }
  return { raw: s, flagCode: '', name: s, code: '' }
}

type Row = {
  item: OpenboxNodeUnlockItem
  meta: Meta
  region: Region | null
  checkedAtTip: string | undefined
}
const rowsOf = (list: OpenboxNodeUnlockItem[] | undefined): Row[] =>
  (list || []).map((item) => ({
    item: { ...item, name: item.name || NAMES[item.id] || item.id },
    meta: styleOf(item),
    region: regionOf(item.region, locale.value),
    checkedAtTip:
      typeof item.at === 'number' && item.at > 0
        ? t('nodeUnlockCheckedAt', { time: dayjs(item.at).format('MM-DD HH:mm') })
        : undefined,
  }))

// ===== 与 526 一致的客户端缓存 / 结果形状校验 / 保留旧结论 =====
const UNLOCK_CACHE_MAX = 64
const unlockCache = new Map<string, OpenboxNodeUnlock>()
const STREAMING_IDS = STREAMING_PLATFORMS.map((p) => p.id)
const AI_IDS = AI_PLATFORMS.map((p) => p.id)

const normalize = (raw: any): OpenboxNodeUnlock => ({
  ok: !!raw?.ok,
  at: typeof raw?.at === 'number' && Number.isFinite(raw.at) ? raw.at : 0,
  cached: !!raw?.cached,
  source:
    typeof raw?.source === 'string' && raw.source.trim() ? raw.source.trim() : 'MediaUnlockTest',
  streaming: Array.isArray(raw?.streaming) ? raw.streaming : [],
  ai: Array.isArray(raw?.ai) ? raw.ai : [],
})
const samePlatforms = (list: any, expected: string[]) =>
  Array.isArray(list) &&
  list.length === expected.length &&
  expected.every((id, i) => list[i]?.id === id)
const validShape = (r: OpenboxNodeUnlock | null | undefined): r is OpenboxNodeUnlock =>
  !!r && samePlatforms(r.streaming, STREAMING_IDS) && samePlatforms(r.ai, AI_IDS)
const getCached = (name?: string): OpenboxNodeUnlock | null => {
  if (!name) return null
  const r = unlockCache.get(name) || null
  if (r && validShape(r)) {
    unlockCache.delete(name)
    unlockCache.set(name, r)
    return r
  }
  unlockCache.delete(name)
  return null
}
const setCached = (name: string, r: OpenboxNodeUnlock | null) => {
  if (!name || !validShape(r)) return
  unlockCache.delete(name)
  unlockCache.set(name, r)
  while (unlockCache.size > UNLOCK_CACHE_MAX) {
    const first = unlockCache.keys().next().value
    if (first === undefined) break
    unlockCache.delete(first)
  }
}

const loading = ref(false)
const result = ref<OpenboxNodeUnlock | null>(getCached(props.name))
let seq = 0
let controller: AbortController | null = null
let stopped = false

const hasData = computed(
  () => !!(result.value && (result.value.streaming.length > 0 || result.value.ai.length > 0)),
)
const sections = computed(() => {
  const r = result.value
  if (!r) return []
  return [
    { key: 'streaming' as const, titleKey: 'nodeUnlockStreaming', rows: rowsOf(r.streaming) },
    { key: 'ai' as const, titleKey: 'nodeUnlockAI', rows: rowsOf(r.ai) },
  ]
})

// 有没有结论:全是 failed / untested 时算「没结论」
const decisive = (r: OpenboxNodeUnlock | null) =>
  !!r &&
  [...r.streaming, ...r.ai].some(
    (it) => !!it?.status && it.status !== 'failed' && it.status !== 'untested',
  )

// 新结果有结论就用新的;否则上一次有结论就保留上一次;否则用新结果(占位)。
const merge = (previous: OpenboxNodeUnlock | null, incoming: OpenboxNodeUnlock) => {
  if (decisive(incoming)) return { result: incoming, decisive: true, preservedPrevious: false }
  if (previous && decisive(previous))
    return { result: previous, decisive: false, preservedPrevious: true }
  return { result: incoming, decisive: false, preservedPrevious: false }
}

const load = async (refresh = false) => {
  if (loading.value) return
  const at = props.name
  const id = ++seq
  controller?.abort()
  const current = new AbortController()
  controller = current
  const had = hasData.value
  loading.value = true
  try {
    const raw = await fetchNodeUnlock(at, refresh, current.signal)
    if (stopped || id !== seq || props.name !== at) return
    const incoming = normalize(raw)
    setCached(at, incoming)
    const merged = merge(result.value, incoming)
    if (!merged.preservedPrevious) result.value = merged.result
    const key = `node-unlock-${at}`
    const anyFailed = [...incoming.streaming, ...incoming.ai].some((it) => it?.status === 'failed')
    if (!merged.decisive && (refresh || anyFailed)) {
      showNotification({ content: 'nodeUnlockAllFailed', key, type: 'alert-warning' })
    } else if (refresh && merged.decisive) {
      showNotification({ content: 'nodeUnlockRefreshComplete', key, type: 'alert-success' })
    } else {
      dismissNotification(key)
    }
  } catch (err) {
    if (stopped || id !== seq || props.name !== at || current.signal.aborted) return
    const message = err instanceof Error ? err.message : String(err)
    showNotification({
      content: had ? 'nodeUnlockRefreshFailed' : 'nodeUnlockLoadFailed',
      params: { message },
      key: `node-unlock-${at}`,
      type: 'alert-error',
    })
  } finally {
    if (controller === current) controller = null
    if (!stopped && id === seq) loading.value = false
  }
}

const refresh = () => load(true)

defineExpose({ loading: computed(() => loading.value), refresh })

onMounted(() => {
  if (!hasData.value) void load(false)
})

watch(
  () => props.name,
  (next, previous) => {
    if (next === previous) return
    controller?.abort()
    controller = null
    seq += 1
    loading.value = false
    result.value = getCached(next)
    if (!hasData.value) void load(false)
  },
)

onBeforeUnmount(() => {
  stopped = true
  controller?.abort()
  controller = null
})
</script>

<style scoped>
.node-unlock-pane {
  scrollbar-width: none;
}
.node-unlock-pane::-webkit-scrollbar {
  display: none;
}
.unlock-skeleton-bar {
  animation: unlock-skeleton-pulse 1.5s cubic-bezier(0.4, 0, 0.6, 1) infinite;
}
@keyframes unlock-skeleton-pulse {
  0%,
  to {
    opacity: 0.45;
  }
  50% {
    opacity: 0.9;
  }
}
@media (prefers-reduced-motion: reduce) {
  .unlock-skeleton-bar {
    animation: none;
    opacity: 0.65;
  }
}
</style>
