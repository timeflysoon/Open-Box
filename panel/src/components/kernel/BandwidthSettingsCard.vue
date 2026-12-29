<template>
  <div class="app-card-inset app-card-gap flex flex-col">
      <div class="flex items-center gap-2">
        <h2 class="text-base font-semibold">{{ $t('bandwidthSettingsTitle') }}</h2>
        <HelpTrigger
          aria-haspopup="dialog"
          :aria-label="$t('bandwidthSettingsHelpLabel', { title: $t('bandwidthSettingsTitle') })"
          @click="openHelp($event, 'bandwidthSettingsTitle')"
        />
      </div>

      <div class="app-card-gap flex flex-wrap items-end text-sm">
        <div class="flex flex-col gap-1">
          <label
            for="bandwidth-test-period"
            class="text-xs font-medium"
          >
            {{ $t('bandwidthPeriod') }}
          </label>
          <NumberStepper
            id="bandwidth-test-period"
            v-model="period"
            :label="$t('bandwidthPeriod')"
            :min="1"
            :input-step="1"
            integer
            @change="saveBandwidth"
          >
            <template #unit>
              <select
                :value="unit"
                :aria-label="$t('bandwidthPeriodUnit')"
                class="select select-sm join-item w-auto pe-8"
                @change="changeUnit"
              >
                <option value="hours">{{ $t('bandwidthHours') }}</option>
                <option value="days">{{ $t('bandwidthDays') }}</option>
              </select>
            </template>
          </NumberStepper>
        </div>
        <div
          v-if="unit === 'days'"
          class="flex flex-col gap-1"
        >
          <label
            for="bandwidth-start-hour"
            class="text-xs font-medium"
          >
            {{ $t('bandwidthStartHour') }}
          </label>
          <select
            id="bandwidth-start-hour"
            v-model.number="startHour"
            :aria-label="$t('bandwidthStartHour')"
            class="select select-sm w-24 truncate pe-8 tabular-nums"
            @change="saveBandwidth"
          >
            <option
              v-for="h in 24"
              :key="h - 1"
              :value="h - 1"
            >
              {{ String(h - 1).padStart(2, '0') }}:00
            </option>
          </select>
        </div>
        <div class="flex flex-col gap-1">
          <label
            for="bandwidth-download-cap"
            class="text-xs font-medium"
          >
            {{ $t('bandwidthDownloadCap') }}
          </label>
          <NumberStepper
            id="bandwidth-download-cap"
            v-model="maxDownloadMB"
            :label="$t('bandwidthDownloadCap')"
            unit="MB"
            :min="MIN_MB"
            :max="MAX_MB"
            integer
            @change="saveBandwidth"
          />
        </div>
      </div>

      <!-- 测速站点和自定义地址同一行;自定义地址一直显示,只有选了「自定义」才能编辑 -->
      <div class="app-card-gap flex flex-col text-sm sm:flex-row sm:items-end">
        <div class="flex shrink-0 flex-col gap-1 sm:w-56">
          <label
            for="bandwidth-endpoint"
            class="text-xs font-medium"
          >
            {{ $t('bandwidthEndpoint') }}
          </label>
          <select
            id="bandwidth-endpoint"
            :value="endpoint"
            :aria-label="$t('bandwidthEndpoint')"
            class="select select-sm w-full pe-9 truncate"
            @change="changeEndpoint"
          >
            <option value="cloudflare">{{ $t('bandwidthEndpointCloudflare') }}</option>
            <option value="apple">{{ $t('bandwidthEndpointApple') }}</option>
            <option value="cachefly">{{ $t('bandwidthEndpointCachefly') }}</option>
            <option value="custom">{{ $t('bandwidthEndpointCustom') }}</option>
          </select>
        </div>
        <div
          class="flex min-w-0 flex-1 flex-col gap-1"
          :class="endpoint !== 'custom' && 'opacity-50'"
        >
          <label
            for="bandwidth-custom-url"
            class="text-xs font-medium"
          >
            {{ $t('bandwidthCustomUrl') }}
          </label>
          <div class="flex items-center gap-2">
            <input
              id="bandwidth-custom-url"
              ref="customUrlInput"
              v-model="customUrl"
              type="url"
              class="input input-sm min-w-0 flex-1 font-mono text-xs"
              :placeholder="$t('bandwidthCustomUrlPlaceholder')"
              :disabled="endpoint !== 'custom'"
              @keyup.enter="saveCustomUrl"
            />
            <button
              type="button"
              class="btn btn-sm shrink-0"
              :disabled="endpoint !== 'custom' || savingUrl"
              @click="saveCustomUrl"
            >
              {{ $t('save') }}
            </button>
          </div>
        </div>
      </div>
      <p class="text-base-content/60 text-xs leading-relaxed">{{ $t('bandwidthEndpointHint') }}</p>

      <p class="text-base-content/70 text-xs leading-relaxed">
        {{ dailySummary }}
      </p>

      <form
        class="border-base-300 app-card-gap flex flex-col border-t pt-[var(--app-card-space)]"
        @submit.prevent="saveWeights"
      >
        <div class="flex items-center gap-2">
          <h2 class="text-base font-semibold">{{ $t('nodeScoreWeights') }}</h2>
          <HelpTrigger
            aria-haspopup="dialog"
            :aria-label="$t('bandwidthSettingsHelpLabel', { title: $t('nodeScoreWeights') })"
            @click="openHelp($event, 'nodeScoreWeights')"
          />
        </div>
        <div class="flex w-full max-w-2xl items-center gap-2 sm:gap-4">
          <NodeScoreWeightSlider
            v-model="weights"
            :disabled="savingWeights"
          />
          <button
            type="submit"
            class="btn btn-sm shrink-0"
            :disabled="savingWeights"
          >
            {{ $t('save') }}
          </button>
        </div>
      </form>
  </div>

  <BandwidthSettingsHelpDialog
    v-model="helpOpen"
    :section="helpSection"
    :profile="profile"
  />
</template>

<script setup lang="ts">
import {
  fetchBandwidthStatus,
  type OpenboxBandwidthEndpoint,
  type OpenboxBandwidthSettings,
  type OpenboxBandwidthStatus,
  type OpenboxNodeScoreWeights,
  type OpenboxProfile,
} from '@/api/openbox'
import HelpTrigger from '@/components/common/HelpTrigger.vue'
import NumberStepper from '@/components/common/NumberStepper.vue'
import { publicHttpsUrl } from '@/helper/bandwidthUrl'
import { prettyBytesHelper } from '@/helper/utils'
import { dismissNotification, showNotification } from '@/helper/notification'
import { computed, nextTick, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import BandwidthSettingsHelpDialog from './BandwidthSettingsHelpDialog.vue'
import NodeScoreWeightSlider from './NodeScoreWeightSlider.vue'

// 范围:周期至少 1 小时(按天时至少 1 天),上限由后端校验(720 小时);单次下载上限 1~1024 MB
const DEFAULT_HOURS = 12
const MIN_MB = 1
const MAX_MB = 1024
const DEFAULT_MB = 64
// 按天测试时的默认开始时刻(与后端 DefaultStartHour 一致)
const DEFAULT_START_HOUR = 4
// 自定义测速地址的提示共用一个 key:新结果顶掉旧提示
const URL_NOTICE = 'bandwidth-custom-url'
const DEFAULT_WEIGHTS: OpenboxNodeScoreWeights = { latency: 40, download: 30, jitter: 30 }
const ENDPOINTS: OpenboxBandwidthEndpoint[] = ['cloudflare', 'apple', 'cachefly', 'custom']
const endpointOf = (value: unknown): OpenboxBandwidthEndpoint =>
  ENDPOINTS.includes(value as OpenboxBandwidthEndpoint) ? (value as OpenboxBandwidthEndpoint) : 'cloudflare'
const startHourOf = (value: unknown) =>
  Number.isInteger(value) && Number(value) >= 0 && Number(value) <= 23 ? Number(value) : DEFAULT_START_HOUR

const props = defineProps<{
  profile: OpenboxProfile
  patchProfile: (patch: Record<string, unknown>) => Promise<OpenboxProfile>
}>()

const { t } = useI18n()
type HelpSection = 'bandwidthSettingsTitle' | 'nodeScoreWeights'

type Unit = 'hours' | 'days'
// 按天显示时取整数天,至少 1 天
const toDisplay = (hours: number, unit: Unit) =>
  unit === 'days' ? Math.max(1, Math.round(hours / 24)) : hours

// 当前档案里生效的值:档案没写过 bandwidth 时,以后端状态接口报的默认值为准,免得界面和后端各说各的
const status = ref<OpenboxBandwidthStatus | null>(null)
const effective = computed<OpenboxBandwidthSettings>(
  () =>
    props.profile.bandwidth ??
    status.value?.settings ?? {
      intervalHours: DEFAULT_HOURS,
      intervalUnit: 'hours',
      maxDownloadMB: DEFAULT_MB,
      startHour: DEFAULT_START_HOUR,
    },
)

const unit = ref<Unit>(effective.value.intervalUnit === 'days' ? 'days' : 'hours')
const period = ref<number>(toDisplay(effective.value.intervalHours ?? DEFAULT_HOURS, unit.value))
const maxDownloadMB = ref<number>(effective.value.maxDownloadMB ?? DEFAULT_MB)
const startHour = ref<number>(startHourOf(effective.value.startHour))
const savedEndpoint = computed<OpenboxBandwidthEndpoint>(() => endpointOf(effective.value.endpoint))
const savedCustomUrl = computed(() => effective.value.customUrl ?? '')
const endpoint = ref<OpenboxBandwidthEndpoint>(savedEndpoint.value)
const customUrl = ref(savedCustomUrl.value)
const customUrlInput = ref<HTMLInputElement | null>(null)
const saving = ref(false)
const savingUrl = ref(false)
const nodeCount = computed(() => status.value?.nodes ?? 0)

const resetPeriodFields = () => {
  unit.value = effective.value.intervalUnit === 'days' ? 'days' : 'hours'
  period.value = toDisplay(effective.value.intervalHours ?? DEFAULT_HOURS, unit.value)
  maxDownloadMB.value = effective.value.maxDownloadMB ?? DEFAULT_MB
  startHour.value = startHourOf(effective.value.startHour)
}
const resetEndpointFields = () => {
  endpoint.value = savedEndpoint.value
  customUrl.value = savedCustomUrl.value
}
watch(effective, resetPeriodFields)
// 只在档案里的站点 / 地址真的变了时覆盖输入框,保存别的参数不冲掉还没提交的自定义地址
watch([savedEndpoint, savedCustomUrl], resetEndpointFields)

const hoursNow = () => Math.round(Number(period.value) * (unit.value === 'days' ? 24 : 1))

// 单个节点一天最多测几次:周期不到一天就是 24 / 周期 向上取整,一天以上最多 1 次;每日下载量上限 = 节点数 × 单次上限 × 次数
const timesPerDay = computed(() => Math.ceil(24 / Math.max(1, hoursNow() || DEFAULT_HOURS)))
const maxMB = computed(() => Math.max(MIN_MB, Number(maxDownloadMB.value) || DEFAULT_MB))
const dailyText = computed(
  () => `${((nodeCount.value * maxMB.value * timesPerDay.value) / 1e3).toFixed(2)} GB`,
)
// v0.1.526:按天测试时每天一个周期,单节点一天里最多试 3 次(失败重试 2 次);
// 文案给出「常规排程」与「含重试的最坏情况」两个上限。今日已测下载量 > 0 时追加在句尾。
const daysCount = computed(() => Math.max(1, Math.round(Number(period.value) || 1)))
const scheduledSize = computed(() => `${((nodeCount.value * maxMB.value) / 1e3).toFixed(2)} GB`)
const maxRetrySize = computed(() => `${((nodeCount.value * maxMB.value * 3) / 1e3).toFixed(2)} GB`)
const todayUsedText = computed(() => {
  const bytes = status.value?.todayDownloadedBytes ?? 0
  return bytes > 0 ? prettyBytesHelper(bytes) : ''
})
const dailySummary = computed(() => {
  const base =
    unit.value === 'days'
      ? t('bandwidthDailyWithRetry', {
          count: nodeCount.value,
          days: daysCount.value,
          scheduledSize: scheduledSize.value,
          retries: 2,
          maxTimes: 3,
          maxSize: maxRetrySize.value,
        })
      : t('bandwidthDaily', { count: nodeCount.value, times: timesPerDay.value, size: dailyText.value })
  return todayUsedText.value ? `${base} ${t('bandwidthTodayUsed', { used: todayUsedText.value })}` : base
})

const refreshStatus = () =>
  fetchBandwidthStatus()
    .then((s) => {
      status.value = s
    })
    .catch(() => {})

onMounted(refreshStatus)

// 周期 / 开始时刻 / 下载上限的当前值;周期填得不对时返回 null
const periodSettings = () => {
  const hours = hoursNow()
  if (!Number.isFinite(hours) || hours < 1 || !Number.isSafeInteger(hours * 3600000)) {
    resetPeriodFields()
    showNotification({ content: 'bandwidthPeriodInvalid', key: 'bandwidth-settings', type: 'alert-error' })
    return null
  }
  const cap = Math.round(Number(maxDownloadMB.value) || DEFAULT_MB)
  maxDownloadMB.value = Math.max(MIN_MB, Math.min(MAX_MB, cap))
  period.value = toDisplay(hours, unit.value)
  startHour.value = startHourOf(startHour.value)
  return {
    intervalHours: hours,
    intervalUnit: unit.value,
    startHour: startHour.value,
    maxDownloadMB: maxDownloadMB.value,
  }
}

// 保存请求排队依次发,避免连续改动时旧请求后到、盖掉新值
let queue: Promise<unknown> = Promise.resolve()
const submit = (bandwidth: OpenboxBandwidthSettings) => {
  saving.value = true
  const task = queue.then(async () => {
    try {
      await props.patchProfile({ bandwidth })
      return true
    } catch (e) {
      resetPeriodFields()
      resetEndpointFields()
      showNotification({ content: (e as Error).message, key: 'bandwidth-settings', raw: true, type: 'alert-error' })
      return false
    }
  })
  queue = task.finally(() => {
    saving.value = false
  })
  return task
}

const saveBandwidth = async () => {
  const next = periodSettings()
  if (!next) return
  // 自定义地址还没点保存时,这里沿用档案里原来的站点和地址
  const draft =
    endpoint.value === 'custom' &&
    (savedEndpoint.value !== 'custom' || customUrl.value.trim() !== savedCustomUrl.value)
  await submit({
    ...next,
    endpoint: draft ? savedEndpoint.value : endpoint.value,
    customUrl: draft ? savedCustomUrl.value : endpoint.value === 'custom' ? customUrl.value.trim() : savedCustomUrl.value,
  })
}

const saveEndpoint = async (next: OpenboxBandwidthEndpoint, url: string) => {
  dismissNotification(URL_NOTICE)
  const base = periodSettings() ?? {
    intervalHours: effective.value.intervalHours,
    intervalUnit: unit.value,
    startHour: startHour.value,
    maxDownloadMB: effective.value.maxDownloadMB,
  }
  const ok = await submit({ ...base, endpoint: next, customUrl: url })
  if (ok) {
    resetEndpointFields()
    await refreshStatus()
  }
  return ok
}

// 内置站点选中即保存;选「自定义」时要有合法地址才保存,否则把光标放到地址框
const changeEndpoint = async (e: Event) => {
  endpoint.value = (e.target as HTMLSelectElement).value as OpenboxBandwidthEndpoint
  if (endpoint.value !== 'custom') {
    await saveEndpoint(endpoint.value, savedCustomUrl.value)
    return
  }
  const url = publicHttpsUrl(customUrl.value)
  if (url) {
    await saveEndpoint('custom', url)
    return
  }
  await nextTick()
  customUrlInput.value?.focus({ preventScroll: true })
}

const saveCustomUrl = async () => {
  if (endpoint.value !== 'custom' || savingUrl.value) return
  const url = publicHttpsUrl(customUrl.value)
  if (!url) {
    showNotification({ content: 'bandwidthCustomUrlInvalid', key: URL_NOTICE, type: 'alert-error' })
    return
  }
  savingUrl.value = true
  try {
    customUrl.value = url
    if (await saveEndpoint('custom', url)) {
      showNotification({ content: 'bandwidthEndpointSaved', key: URL_NOTICE, type: 'alert-success' })
    }
  } finally {
    savingUrl.value = false
  }
}

// 换单位:显示值按当前周期折算成整数(天)或小时,随即保存
const changeUnit = async (e: Event) => {
  const next: Unit = (e.target as HTMLSelectElement).value === 'days' ? 'days' : 'hours'
  if (next === unit.value) return
  const hours = hoursNow()
  unit.value = next
  period.value = toDisplay(hours, next)
  await saveBandwidth()
}

// ---- 评分权重 ----
const savedWeights = computed<OpenboxNodeScoreWeights>(
  () => props.profile.nodeScoreWeights ?? DEFAULT_WEIGHTS,
)
const weights = ref<OpenboxNodeScoreWeights>({ ...savedWeights.value })
const savingWeights = ref(false)

watch(
  () => [savedWeights.value.latency, savedWeights.value.download, savedWeights.value.jitter],
  () => {
    weights.value = { ...savedWeights.value }
  },
)

const saveWeights = async () => {
  if (savingWeights.value) return
  savingWeights.value = true
  try {
    await props.patchProfile({ nodeScoreWeights: { ...weights.value } })
  } catch (e) {
    showNotification({ content: (e as Error).message, raw: true, type: 'alert-error' })
  } finally {
    savingWeights.value = false
  }
}

// ---- 说明弹窗 ----
const helpOpen = ref(false)
const helpSection = ref<HelpSection>('bandwidthSettingsTitle')
let helpTrigger: HTMLElement | null = null

const openHelp = (e: Event, section: HelpSection) => {
  helpTrigger = e.currentTarget as HTMLElement
  helpSection.value = section
  helpOpen.value = true
}
// 关弹窗后把焦点还给点开它的问号按钮
watch(helpOpen, (open) => {
  if (!open) nextTick(() => helpTrigger?.focus({ preventScroll: true }))
})
</script>
