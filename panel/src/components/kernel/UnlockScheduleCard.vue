<template>
  <div
    class="app-card-inset app-card-gap flex flex-col"
    data-unlock-schedule
  >
    <div class="flex items-center gap-2">
      <h2 class="text-base font-semibold">{{ t('unlockScheduleTitle') }}</h2>
      <HelpTrigger
        ref="helpTrigger"
        aria-haspopup="dialog"
        :aria-label="t('unlockMatchHelpTitle')"
        @click="showHelp = true"
      />
    </div>

    <div
      class="app-card-gap flex flex-wrap items-end text-sm"
      :class="!active && 'opacity-50'"
    >
      <div class="flex flex-col gap-1">
        <label class="text-xs font-medium">{{ t('unlockScheduleInterval') }}</label>
        <div
          v-segmented="{ content: false }"
          role="tablist"
          :aria-label="t('unlockScheduleInterval')"
          class="tabs-box tabs tabs-sm w-fit shrink-0"
          :class="!active && 'pointer-events-none'"
        >
          <button
            v-for="d in INTERVAL_DAYS"
            :key="d"
            type="button"
            role="tab"
            :disabled="!active || saving"
            :aria-selected="intervalDays === d"
            class="tab"
            :class="intervalDays === d && 'tab-active'"
            @click="selectInterval(d)"
          >
            {{ t('unlockScheduleEveryNDays', { days: d }) }}
          </button>
        </div>
      </div>
      <div class="flex flex-col gap-1">
        <label
          for="unlock-schedule-start-hour"
          class="text-xs font-medium"
        >
          {{ t('unlockScheduleStartHour') }}
        </label>
        <select
          id="unlock-schedule-start-hour"
          v-model.number="startHour"
          class="select select-sm w-24 truncate pe-8 tabular-nums"
          :aria-label="t('unlockScheduleStartHour')"
          :disabled="!active || saving"
          @change="saveSchedule"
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
      <button
        type="button"
        class="btn btn-sm"
        :disabled="!active || triggering || status?.running"
        data-unlock-schedule-run
        @click="runNow"
      >
        <span
          v-if="triggering || status?.running"
          class="loading loading-spinner loading-xs"
        />
        {{ runLabel }}
      </button>
    </div>

    <div
      class="border-base-content/10 grid grid-cols-2 gap-3 rounded-lg border px-3 py-2 text-xs tabular-nums sm:grid-cols-4"
      :class="!active && 'opacity-50'"
    >
      <div class="flex flex-col gap-0.5">
        <span class="text-base-content/60">{{ t('unlockScheduleScopeLabel') }}</span>
        <span class="font-medium">
          {{
            t('unlockScheduleScopeValue', {
              nodes: status?.dedupedNodes ?? 0,
              checks: status?.dedupedChecks ?? 0,
            })
          }}
        </span>
      </div>
      <div class="flex flex-col gap-0.5">
        <span class="text-base-content/60">{{ t('unlockScheduleStatusLabel') }}</span>
        <span class="font-medium">{{ statusText }}</span>
      </div>
      <div class="flex flex-col gap-0.5">
        <span class="text-base-content/60">{{ t('unlockScheduleLastRunLabel') }}</span>
        <span class="font-medium">{{ formatTime(status?.lastRunAt ?? 0) }}</span>
      </div>
      <div class="flex flex-col gap-0.5">
        <span class="text-base-content/60">{{ t('unlockScheduleNextRunLabel') }}</span>
        <span class="font-medium">{{ active ? formatTime(status?.nextRunAt ?? 0) : '—' }}</span>
      </div>
    </div>

    <p class="text-base-content/60 text-xs leading-relaxed">
      {{ t(active ? 'unlockScheduleActiveHint' : 'unlockScheduleInactiveHint') }}
    </p>

    <DialogWrapper
      v-model="showHelp"
      :title="t('unlockMatchHelpTitle')"
      box-class="w-full max-w-lg"
    >
      <p class="text-base-content/80 text-sm leading-relaxed whitespace-pre-line">
        {{ t('unlockMatchHelpBody') }}
      </p>
      <template #footer>
        <div class="flex justify-end">
          <button
            type="button"
            class="btn btn-sm"
            @click="showHelp = false"
          >
            {{ t('close') }}
          </button>
        </div>
      </template>
    </DialogWrapper>
  </div>
</template>

<script setup lang="ts">
import type { OpenboxProfile } from '@/api/openbox'
import DialogWrapper from '@/components/common/DialogWrapper.vue'
import HelpTrigger from '@/components/common/HelpTrigger.vue'
import { showNotification } from '@/helper/notification'
import {
  refreshUnlockScheduleStatus,
  runUnlockScheduleNow,
  unlockScheduleStatus as status,
  subscribeUnlockSchedule,
} from '@/store/unlockSchedule'
import dayjs from 'dayjs'
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'

const props = defineProps<{
  profile: OpenboxProfile
  patchProfile: (patch: Record<string, unknown>) => Promise<OpenboxProfile>
}>()

const { t } = useI18n()
const INTERVAL_DAYS = [1, 3, 7]
const normalizeInterval = (value: unknown) => {
  const n = Number(value)
  return n === 1 || n === 3 || n === 7 ? n : 3
}
const normalizeStartHour = (value: unknown) => {
  const n = Number(value)
  return Number.isInteger(n) && n >= 0 && n <= 23 ? n : 4
}

const intervalDays = ref(normalizeInterval(props.profile.unlockSchedule?.intervalDays))
const startHour = ref(normalizeStartHour(props.profile.unlockSchedule?.startHour))
const saving = ref(false)
const triggering = ref(false)
const showHelp = ref(false)
const helpTrigger = ref<InstanceType<typeof HelpTrigger> | null>(null)
let unsubscribeSchedule: (() => void) | null = null

const profileHasUnlockPolicy = computed(() =>
  (props.profile.routing?.policies ?? []).some(
    (p) => p.enabled !== false && Array.isArray(p.unlockFilter) && p.unlockFilter.length > 0,
  ),
)
const active = computed(() => (status.value ? status.value.active : profileHasUnlockPolicy.value))
const running = computed(() => !!status.value?.running)
const total = computed(() => status.value?.progress?.total ?? 0)
const done = computed(() => status.value?.progress?.done ?? 0)
const statusText = computed(() =>
  running.value
    ? total.value > 0
      ? t('unlockScheduleRunning', { done: done.value, total: total.value })
      : t('unlockScheduleRunNow')
    : t('unlockScheduleIdle'),
)
const runLabel = computed(() =>
  running.value && total.value > 0
    ? t('unlockScheduleRunning', { done: done.value, total: total.value })
    : t('unlockScheduleRunNow'),
)

watch(
  () => props.profile.unlockSchedule,
  (next) => {
    intervalDays.value = normalizeInterval(next?.intervalDays)
    startHour.value = normalizeStartHour(next?.startHour)
  },
  { deep: true },
)
watch(showHelp, (open) => {
  if (!open) nextTick(() => helpTrigger.value?.$el?.focus?.({ preventScroll: true }))
})

const formatTime = (ms: number) => {
  if (!ms || !Number.isFinite(ms)) return t('unlockScheduleNever')
  return dayjs(ms).format('MM-DD HH:mm')
}

const saveSchedule = async () => {
  if (!active.value || saving.value) return
  saving.value = true
  try {
    const res = await props.patchProfile({
      unlockSchedule: {
        intervalDays: intervalDays.value,
        startHour: startHour.value,
      },
    })
    showNotification({
      content: 'unlockScheduleSaved',
      type: 'alert-success',
      key: 'unlock-schedule-save',
    })
    intervalDays.value = normalizeInterval(res.unlockSchedule?.intervalDays)
    startHour.value = normalizeStartHour(res.unlockSchedule?.startHour)
    await refreshUnlockScheduleStatus({ force: true })
  } catch (error) {
    showNotification({
      content: 'unlockScheduleSaveFailed',
      params: { message: error instanceof Error ? error.message : String(error) },
      type: 'alert-error',
      key: 'unlock-schedule-save',
    })
  } finally {
    saving.value = false
  }
}

const selectInterval = (d: number) => {
  if (!active.value || saving.value || intervalDays.value === d) return
  intervalDays.value = d
  void saveSchedule()
}

const runNow = async () => {
  if (!active.value || running.value || triggering.value) return
  triggering.value = true
  try {
    const res = await runUnlockScheduleNow()
    if (res.started) {
      showNotification({
        content: 'unlockScheduleRunStarted',
        type: 'alert-success',
        key: 'unlock-schedule-run',
      })
    } else if (res.reason === 'already_running') {
      showNotification({
        content: 'unlockScheduleRunAlreadyRunning',
        type: 'alert-info',
        key: 'unlock-schedule-run',
      })
    } else if (res.reason === 'inactive') {
      showNotification({
        content: 'unlockScheduleRunInactive',
        type: 'alert-warning',
        key: 'unlock-schedule-run',
      })
    } else {
      showNotification({
        content: 'unlockScheduleRunFailed',
        params: { message: res.reason || 'unknown' },
        type: 'alert-warning',
        key: 'unlock-schedule-run',
      })
    }
  } catch (error) {
    showNotification({
      content: 'unlockScheduleRunFailed',
      params: { message: error instanceof Error ? error.message : String(error) },
      type: 'alert-error',
      key: 'unlock-schedule-run',
    })
  } finally {
    triggering.value = false
  }
}

onMounted(() => {
  unsubscribeSchedule = subscribeUnlockSchedule()
})
onBeforeUnmount(() => {
  unsubscribeSchedule?.()
  unsubscribeSchedule = null
})
</script>
