<template>
  <DialogWrapper
    v-model="open"
    :title="title"
    :box-class="mode || subscription ? 'max-w-2xl' : 'max-w-xl'"
    :modal-class="subscription ? 'z-[1000]' : undefined"
    content-class="text-sm leading-relaxed"
    header-class="pr-10!"
  >
    <template #footer>
      <button
        :id="closeButtonId"
        type="button"
        class="btn btn-sm"
        @click="open = false"
      >
        {{ $t('close') }}
      </button>
    </template>
    <div class="space-y-[var(--app-card-space)]">
      <div class="app-card-inset bg-base-200 space-y-1 rounded-lg">
        <p
          class="font-semibold tabular-nums"
          aria-live="polite"
        >
          {{ $t('bandwidthHelpCurrent') }} · {{ $t(currentTextKey, currentTextParams) }}
        </p>
        <p
          v-if="section === 'nodeScoreWeights' && mode && profile"
          class="font-medium tabular-nums"
        >
          {{ $t(currentTestKey, testParams) }}
        </p>
        <p
          v-if="profile && (section === 'bandwidthSettingsTitle' || subscription || (section === 'nodeScoreWeights' && mode))"
          class="text-xs font-medium break-all"
        >
          {{ $t('bandwidthHelpCurrentEndpoint', { endpoint: endpointLabel }) }}
        </p>
        <p class="text-base-content/75 text-xs">
          {{ $t('bandwidthHelpEditLocation', { section: editLocation }) }}
          <template v-if="switchEnabled !== null">
            · {{ $t(switchEnabled ? 'bandwidthHelpSwitchOn' : 'bandwidthHelpSwitchOff') }}
          </template>
        </p>
      </div>

      <template v-if="subscription">
        <p>{{ $t('subscriptionBandwidthHelp') }}</p>
        <p>{{ $t('subscriptionBandwidthDedupe') }}</p>
        <p>{{ $t('subscriptionBandwidthBudget') }}</p>
        <div class="app-card-inset bg-base-200 rounded-lg">
          <h3 class="mb-1 font-semibold">{{ $t('bandwidthSettingsHelpExampleHeading') }}</h3>
          <p>{{ $t('bandwidthSettingsHelpExample') }}</p>
        </div>
        <p class="text-base-content/75">{{ $t('bandwidthClientDisabled') }}</p>
      </template>

      <template v-else-if="section === 'bandwidthSettingsTitle'">
        <p>{{ $t('bandwidthSettingsHelpIntro') }}</p>
        <dl class="space-y-2">
          <div>
            <dt class="font-medium">{{ $t('bandwidthPeriod') }}</dt>
            <dd class="text-base-content/75">{{ $t('bandwidthSettingsHelpInterval') }}</dd>
          </div>
          <div>
            <dt class="font-medium">{{ $t('bandwidthDownloadCap') }}</dt>
            <dd class="text-base-content/75">{{ $t('bandwidthSettingsHelpCap') }}</dd>
          </div>
          <div>
            <dt class="font-medium">{{ $t('bandwidthEndpoint') }}</dt>
            <dd class="text-base-content/75">{{ $t('bandwidthSettingsHelpEndpoint') }}</dd>
          </div>
        </dl>
        <div class="app-card-inset bg-base-200 rounded-lg">
          <h3 class="mb-1 font-semibold">{{ $t('bandwidthSettingsHelpExampleHeading') }}</h3>
          <p>{{ $t('bandwidthSettingsHelpExample') }}</p>
        </div>
      </template>

      <template v-else-if="section === 'nodeScoreWeights' && mode">
        <p class="font-medium">{{ $t('bandwidthHealthFirst') }}</p>
        <div>
          <h3 class="font-semibold">{{ $t('bandwidthOff') }}</h3>
          <p>{{ $t(`bandwidthOff_${mode}`) }}</p>
        </div>
        <div>
          <h3 class="font-semibold">{{ $t('bandwidthOn') }}</h3>
          <p>{{ $t(`bandwidthOn_${mode}`) }}</p>
        </div>
        <div class="app-card-inset bg-base-200 rounded-lg">
          <h3 class="mb-1 font-semibold">{{ $t('bandwidthExample') }}</h3>
          <p>{{ $t(`bandwidthExample_${mode}`) }}</p>
        </div>
        <p class="text-base-content/75">{{ $t('bandwidthSharedHelp') }}</p>
        <p class="text-base-content/75">{{ $t('bandwidthClientDisabled') }}</p>
      </template>

      <template v-else>
        <p>{{ $t('nodeScoreWeightsHelpIntro') }}</p>
        <p>{{ $t('nodeScoreWeightsHelpDrag') }}</p>
        <div class="app-card-inset bg-base-200 rounded-lg">
          <h3 class="mb-1 font-semibold">{{ $t('bandwidthSettingsHelpExampleHeading') }}</h3>
          <p>{{ $t('nodeScoreWeightsHelpExample') }}</p>
          <table class="mt-2 w-full text-xs tabular-nums">
            <thead>
              <tr class="border-base-content/15 border-b">
                <th
                  scope="col"
                  class="py-1 text-start"
                >
                  {{ $t('nodeScoreWeightMetric') }}
                </th>
                <th
                  scope="col"
                  class="px-1 py-1 text-end"
                >
                  A
                </th>
                <th
                  scope="col"
                  class="px-1 py-1 text-end"
                >
                  B
                </th>
              </tr>
            </thead>
            <tbody>
              <tr
                v-for="row in exampleRows"
                :key="row.label"
                class="border-base-content/10 border-b last:border-0"
              >
                <th
                  scope="row"
                  class="py-1 text-start font-normal"
                >
                  {{ $t(row.label) }}
                </th>
                <td
                  class="px-1 py-1 text-end whitespace-nowrap"
                  :class="row.best === 'A' && 'font-bold'"
                >
                  {{ row.a }}
                </td>
                <td
                  class="px-1 py-1 text-end whitespace-nowrap"
                  :class="row.best === 'B' && 'font-bold'"
                >
                  {{ row.b }}
                </td>
              </tr>
            </tbody>
          </table>
        </div>
      </template>
    </div>
  </DialogWrapper>
</template>

<script setup lang="ts">
import type { OpenboxProfile } from '@/api/openbox'
import DialogWrapper from '@/components/common/DialogWrapper.vue'
import { computed, nextTick, useId, watch } from 'vue'
import { useI18n } from 'vue-i18n'

const props = withDefaults(
  defineProps<{
    section: 'bandwidthSettingsTitle' | 'nodeScoreWeights'
    profile?: OpenboxProfile | null
    loading?: boolean
    mode?: string
    switchEnabled?: boolean | null
    subscription?: boolean
  }>(),
  { switchEnabled: null },
)
const open = defineModel<boolean>({ required: true })
const { t } = useI18n()
const closeButtonId = useId()

watch(open, async (isOpen) => {
  if (!isOpen) return
  await nextTick()
  requestAnimationFrame(() => {
    if (open.value) document.getElementById(closeButtonId)?.focus({ preventScroll: true })
  })
})

const title = computed(() => {
  if (props.subscription) return t('subscriptionBandwidthHelpTitle')
  if (props.mode) {
    const base = props.section === 'nodeScoreWeights' ? t('bandwidthHelpTitle') : t(props.section)
    return `${base} · ${t(`groupType_${props.mode}`)}`
  }
  return t(props.section)
})

const editLocation = computed(() =>
  props.mode && props.section === 'nodeScoreWeights'
    ? `${t('nodeScoreWeights')} / ${t('bandwidthSettingsTitle')}`
    : t(props.section),
)

const isDaily = computed(() => props.profile?.bandwidth?.intervalUnit === 'days')
const currentTestKey = computed(() =>
  isDaily.value ? 'bandwidthHelpCurrentTestDaily' : 'bandwidthHelpCurrentTest',
)
const testParams = computed(() => {
  const b = props.profile?.bandwidth
  const hours = b?.intervalHours ?? 12
  const maxMB = b?.maxDownloadMB ?? 64
  if (isDaily.value) {
    const h = b?.startHour
    const hour = Number.isInteger(h) && Number(h) >= 0 && Number(h) <= 23 ? Number(h) : 4
    return {
      days: Math.max(1, Math.round(hours / 24)),
      hour: `${String(hour).padStart(2, '0')}:00`,
      maxMB,
    }
  }
  return { hours, maxMB }
})

const ENDPOINT_KEYS: Record<string, string> = {
  cloudflare: 'bandwidthEndpointCloudflare',
  apple: 'bandwidthEndpointApple',
  cachefly: 'bandwidthEndpointCachefly',
  custom: 'bandwidthEndpointCustom',
}
const endpointLabel = computed(() => {
  const b = props.profile?.bandwidth
  const e = b?.endpoint
  const custom = b?.customUrl?.trim()
  if (e === 'custom' && custom) return `${t('bandwidthEndpointCustom')} (${custom})`
  return t(ENDPOINT_KEYS[e ?? 'cloudflare'] ?? ENDPOINT_KEYS.cloudflare)
})

const currentTextKey = computed(() => {
  if (props.loading) return 'bandwidthHelpLoading'
  if (!props.profile) return 'bandwidthHelpUnavailable'
  if (props.section === 'bandwidthSettingsTitle') return currentTestKey.value
  return 'nodeScoreWeightValues'
})
const currentTextParams = computed(() => {
  if (props.section === 'bandwidthSettingsTitle') return testParams.value as Record<string, unknown>
  return (props.profile?.nodeScoreWeights ?? { latency: 40, download: 30, jitter: 30 }) as unknown as Record<string, unknown>
})

const exampleRows: { label: string; a: string; b: string; best?: 'A' | 'B' }[] = [
  { label: 'nodeScoreWeightLatency', a: '80 ms', b: '200 ms' },
  { label: 'nodeScoreWeightDownload', a: '10 Mbps', b: '250 Mbps' },
  { label: 'nodeScoreWeightJitter', a: '15 ms', b: '30 ms' },
  { label: 'nodeScoreWeightsDefaultExample', a: '84', b: '92', best: 'B' },
  { label: 'nodeScoreWeightsAdjustedExample', a: '92', b: '89', best: 'A' },
]
</script>
