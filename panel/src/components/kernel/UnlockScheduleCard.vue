<template>
  <div class="app-card-inset app-card-gap flex flex-col" data-unlock-schedule>
    <div class="flex items-center gap-2">
      <h2 class="text-base font-semibold">{{ $t('unlockScheduleTitle') }}</h2>
    </div>

    <div class="app-card-gap flex flex-wrap items-end text-sm">
      <div class="flex flex-col gap-1">
        <label
          for="unlock-schedule-interval"
          class="text-xs font-medium"
        >
          {{ $t('unlockScheduleIntervalLabel') }}
        </label>
        <select
          id="unlock-schedule-interval"
          v-model.number="intervalDays"
          class="select select-sm w-32"
          :aria-label="$t('unlockScheduleIntervalLabel')"
          @change="saveSchedule"
        >
          <option
            v-for="d in INTERVAL_DAYS"
            :key="d"
            :value="d"
          >
            {{ $t('unlockScheduleEveryDays', { days: d }) }}
          </option>
        </select>
      </div>
      <div class="flex flex-col gap-1">
        <label
          for="unlock-schedule-start-hour"
          class="text-xs font-medium"
        >
          {{ $t('unlockScheduleStartHourLabel') }}
        </label>
        <select
          id="unlock-schedule-start-hour"
          v-model.number="startHour"
          class="select select-sm w-24 truncate pe-8 tabular-nums"
          :aria-label="$t('unlockScheduleStartHourLabel')"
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
        class="btn btn-sm shrink-0"
        :disabled="triggering || status?.running"
        data-unlock-schedule-run
        @click="runNow"
      >
        <span
          v-if="triggering || status?.running"
          class="loading loading-spinner loading-xs"
        />
        {{ $t('unlockScheduleRunNow') }}
      </button>
    </div>

    <div
      v-if="status"
      class="text-base-content/80 flex flex-col gap-1 text-xs"
    >
      <div class="flex flex-wrap items-center gap-2">
        <span
          class="badge badge-xs"
          :class="status.active ? 'badge-success' : 'badge-ghost'"
        >
          {{ status.active ? $t('unlockScheduleActive') : $t('unlockScheduleInactive') }}
        </span>
        <span
          v-if="status.running"
          class="badge badge-xs badge-info"
        >
          {{ $t('unlockScheduleRunning') }}
          <template v-if="status.progress.total > 0">
            {{ status.progress.done }}/{{ status.progress.total }}
          </template>
        </span>
        <span v-if="status.lastError">{{ $t('unlockScheduleLastError') }}: {{ status.lastError }}</span>
      </div>
      <div class="flex flex-wrap gap-x-4 gap-y-1">
        <span>{{ $t('unlockScheduleLastRun') }}: {{ formatTime(status.lastRunAt) }}</span>
        <span>{{ $t('unlockScheduleNextRun') }}: {{ formatTime(status.nextRunAt) }}</span>
        <span v-if="status.dedupedNodes > 0">
          {{ $t('unlockScheduleDeduped', { nodes: status.dedupedNodes, checks: status.dedupedChecks }) }}
        </span>
      </div>
      <div v-if="status.correlatedHoldPlatforms?.length">
        {{ $t('unlockScheduleHoldPlatforms') }}: {{ status.correlatedHoldPlatforms.join(', ') }}
      </div>
      <div
        v-for="(ps, key) in status.policies"
        :key="key"
        class="flex flex-wrap items-center gap-2"
      >
        <span class="font-medium">{{ key }}</span>
        <span>{{ $t('unlockSchedulePolicyMatched', { count: ps.matchedCount || 0 }) }} / {{ ps.totalCount || 0 }}</span>
        <span
          v-if="ps.status === 'blocked' || ps.status === 'blocked_untested'"
          class="text-warning"
        >{{ $t('unlockSchedulePolicyBlocked') }}</span>
        <span
          v-else-if="ps.status === 'inactive_builtin' || ps.status === 'inactive_manual'"
          class="text-base-content/50"
        >{{ ps.status === 'inactive_manual' ? $t('unlockScheduleInactiveManual') : $t('unlockScheduleInactiveBuiltin') }}</span>
      </div>
    </div>
    <p
      v-else-if="loadError"
      class="text-error text-xs"
    >
      {{ $t('unlockScheduleLoadFailed', { message: loadError }) }}
    </p>
    <p class="text-base-content/60 text-xs leading-relaxed">
      {{ $t('unlockScheduleHint') }}
    </p>
  </div>
</template>

<script setup lang="ts">
import type { OpenboxProfile, OpenboxUnlockScheduleStatus } from '@/api/openbox'
import { fetchUnlockScheduleStatus, runUnlockSchedule } from '@/api/openbox'
import { showNotification } from '@/helper/notification'
import { onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'

const props = defineProps<{
  profile: OpenboxProfile
  patchProfile: (patch: Record<string, unknown>) => Promise<OpenboxProfile>
}>()

const { t } = useI18n()
const INTERVAL_DAYS = [1, 3, 7]
const intervalDays = ref(Number(props.profile.unlockSchedule?.intervalDays) || 3)
const startHour = ref(Number.isFinite(Number(props.profile.unlockSchedule?.startHour)) ? Number(props.profile.unlockSchedule?.startHour) : 4)
const status = ref<OpenboxUnlockScheduleStatus | null>(null)
const loadError = ref('')
const triggering = ref(false)
const saving = ref(false)
let pollTimer: ReturnType<typeof setInterval> | undefined

watch(
  () => props.profile.unlockSchedule,
  (next) => {
    const d = Number(next?.intervalDays)
    if ([1, 3, 7].includes(d)) intervalDays.value = d
    const h = Number(next?.startHour)
    if (Number.isInteger(h) && h >= 0 && h <= 23) startHour.value = h
  },
  { deep: true },
)

const refresh = async (quiet = true) => {
  try {
    status.value = await fetchUnlockScheduleStatus(AbortSignal.timeout(8000))
    loadError.value = ''
  } catch (error) {
    if (!quiet || !status.value) {
      loadError.value = error instanceof Error ? error.message : String(error)
    }
  }
}

const saveSchedule = async () => {
  if (saving.value) return
  saving.value = true
  try {
    await props.patchProfile({
      unlockSchedule: {
        intervalDays: Number(intervalDays.value),
        startHour: Number(startHour.value),
      },
    })
    showNotification({ content: 'unlockScheduleSaved', type: 'alert-success' })
    await refresh(false)
  } catch (error) {
    showNotification({
      content: 'unlockScheduleSaveFailed',
      params: { message: error instanceof Error ? error.message : String(error) },
      type: 'alert-error',
    })
  } finally {
    saving.value = false
  }
}

const runNow = async () => {
  if (triggering.value || status.value?.running) return
  triggering.value = true
  try {
    const res = await runUnlockSchedule(true, AbortSignal.timeout(10_000))
    status.value = res.status
    showNotification({ content: 'unlockScheduleTriggered', type: 'alert-success' })
    void refresh()
  } catch (error) {
    showNotification({
      content: 'unlockScheduleRunFailed',
      params: { message: error instanceof Error ? error.message : String(error) },
      type: 'alert-error',
    })
  } finally {
    triggering.value = false
  }
}

const formatTime = (ms: number) => {
  if (!ms) return t('unlockScheduleNever')
  try {
    return new Date(ms).toLocaleString()
  } catch {
    return String(ms)
  }
}

onMounted(() => {
  void refresh(false)
  pollTimer = setInterval(() => { void refresh() }, 5000)
})
onBeforeUnmount(() => {
  if (pollTimer) clearInterval(pollTimer)
})
</script>
