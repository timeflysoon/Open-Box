<template>
  <span
    class="text-base-content/35 shrink-0 select-none"
    aria-hidden="true"
  >|</span>
  <div class="flex flex-wrap items-center app-inline-gap gap-y-2">
    <span class="font-medium">{{ $t('obAutoRestart') }}</span>
    <input
      type="checkbox"
      class="toggle toggle-sm"
      :checked="plan.enabled"
      :disabled="saving"
      :aria-label="$t('obAutoRestart')"
      @change="onToggle"
    >
    <div
      class="flex flex-wrap items-center app-inline-gap gap-y-2"
      :class="!plan.enabled && 'opacity-50'"
    >
      <span class="text-base-content/70">{{ $t('geoUpdateEvery') }}</span>
      <select
        class="select select-sm w-24"
        :value="plan.days"
        :disabled="!plan.enabled || saving"
        :aria-label="`${$t('obAutoRestart')} ${$t('geoUpdateEvery')}`"
        @change="onDays"
      >
        <option
          v-for="d in [1, 3, 7, 14, 30]"
          :key="d"
          :value="d"
        >{{ $t('geoUpdateDays', { days: d }) }}</option>
      </select>
      <span class="text-base-content/70">{{ $t('obUpdateAutoAt') }}</span>
      <select
        class="select select-sm w-24"
        :value="plan.hour"
        :disabled="!plan.enabled || saving"
        :aria-label="`${$t('obAutoRestart')} ${$t('obUpdateAutoAt')}`"
        @change="onHour"
      >
        <option
          v-for="h in 24"
          :key="h - 1"
          :value="h - 1"
        >{{ String(h - 1).padStart(2, '0') }}:00</option>
      </select>
    </div>
  </div>
</template>

<script setup lang="ts">
import type { OpenboxAutoRestartPlan, OpenboxProfile } from '@/api/openbox'
import { showNotification } from '@/helper/notification'
import { computed, ref } from 'vue'

const props = defineProps<{
  profile: OpenboxProfile
  patchProfile: (patch: Record<string, unknown>) => Promise<OpenboxProfile>
}>()

const saving = ref(false)
const plan = computed<OpenboxAutoRestartPlan>(() => ({
  enabled: props.profile.autoRestart?.enabled === true,
  hour: props.profile.autoRestart?.hour ?? 4,
  days: props.profile.autoRestart?.days ?? 1,
}))

const save = async (patch: Partial<OpenboxAutoRestartPlan>, onError?: () => void) => {
  if (saving.value) {
    onError?.()
    return
  }
  saving.value = true
  try {
    await props.patchProfile({
      autoRestart: {
        ...plan.value,
        ...patch,
      },
    })
    showNotification({ content: 'obAutoRestartPlanSaved', key: 'ob-auto-restart-plan', type: 'alert-success' })
  } catch (err) {
    onError?.()
    showNotification({
      content: 'routingSaveFailed',
      params: { message: err instanceof Error ? err.message : String(err) },
      key: 'ob-auto-restart-plan',
      type: 'alert-error',
    })
  } finally {
    saving.value = false
  }
}

const onToggle = (e: Event) => {
  const el = e.target as HTMLInputElement
  const checked = el.checked
  void save({ enabled: checked }, () => {
    el.checked = plan.value.enabled
  })
}
const onDays = (e: Event) => {
  const el = e.target as HTMLSelectElement
  const days = Number(el.value)
  void save({ days }, () => {
    el.value = String(plan.value.days)
  })
}
const onHour = (e: Event) => {
  const el = e.target as HTMLSelectElement
  const hour = Number(el.value)
  void save({ hour }, () => {
    el.value = String(plan.value.hour)
  })
}
</script>
