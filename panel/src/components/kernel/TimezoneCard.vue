<template>
  <div :class="embedded ? 'bg-transparent' : 'card bg-base-100 border-base-300/60 border'">
    <div class="card-body gap-3 p-4">
      <div class="flex flex-col gap-1">
        <h2 class="text-base font-semibold">{{ $t('timezoneTitle') }}</h2>
        <p class="text-base-content/60 text-xs">{{ $t('timezoneDescription') }}</p>
      </div>

      <div class="flex flex-wrap items-center gap-2">
        <div class="w-full max-w-sm">
          <TimezoneSelect
            :model-value="zone"
            :zones="zones"
            :countries="countries"
            :placeholder="$t('timezoneLoading')"
            @update:model-value="saveZone"
          />
        </div>
        <span
          v-if="saving"
          class="loading loading-spinner loading-xs"
        />
      </div>
      <p
        v-if="zone"
        class="text-base-content/60 text-xs"
      >
        {{ $t('timezoneNow', { time: localTime, offset }) }}
      </p>
    </div>
  </div>
</template>

<script setup lang="ts">
import { fetchTimezone, saveTimezone, type OpenboxTimezoneState } from '@/api/openbox'
import { showNotification } from '@/helper/notification'
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import TimezoneSelect from './TimezoneSelect.vue'

defineProps<{ embedded?: boolean }>()

const zone = ref('')
const offset = ref('')
const zones = ref<string[]>([])
const countries = ref<Record<string, string>>({})
const saving = ref(false)
const now = ref(Date.now())
let clock: ReturnType<typeof setInterval> | undefined

const applyState = (state: OpenboxTimezoneState) => {
  zone.value = state.zone
  offset.value = state.offset
  zones.value = state.zones
  countries.value = state.countries || {}
}

// 路由器时间:按所选时区现算(到分钟),每 30 秒走一次
const localTime = computed(() => {
  now.value
  try {
    return new Intl.DateTimeFormat('sv-SE', {
      timeZone: zone.value,
      year: 'numeric',
      month: '2-digit',
      day: '2-digit',
      hour: '2-digit',
      minute: '2-digit',
      hour12: false,
    }).format(new Date())
  } catch {
    return ''
  }
})

const errorMessage = (error: unknown) => (error instanceof Error ? error.message : String(error))

const saveZone = async (next: string) => {
  if (!next || next === zone.value || saving.value) return
  saving.value = true
  try {
    const state = await saveTimezone(next)
    applyState(state)
    showNotification({
      content: 'timezoneSaved',
      params: { zone: state.zone, offset: state.offset },
      type: 'alert-success',
    })
  } catch (error) {
    showNotification({
      content: 'timezoneSaveFailed',
      params: { message: errorMessage(error) },
      type: 'alert-error',
    })
  } finally {
    saving.value = false
  }
}

onMounted(async () => {
  clock = setInterval(() => (now.value = Date.now()), 30000)
  try {
    applyState(await fetchTimezone())
  } catch (error) {
    showNotification({
      content: 'timezoneLoadFailed',
      params: { message: errorMessage(error) },
      type: 'alert-error',
    })
  }
})

onBeforeUnmount(() => clearInterval(clock))
</script>
