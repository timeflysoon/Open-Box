<template>
  <div class="border-base-300/60 border-t"></div>
  <div class="flex flex-col gap-1.5">
    <div class="flex flex-wrap items-center gap-2">
      <button
        v-if="updateRunning"
        type="button"
        class="btn btn-sm"
        @click="updateDialogOpen = true"
      >
        <span class="loading loading-spinner loading-xs loading-inline" />
        {{ $t('obUpdateViewProgress') }}
      </button>
      <button
        v-else
        type="button"
        class="btn btn-sm"
        :disabled="checking"
        @click="check"
      >
        <span
          v-if="checking"
          class="loading loading-spinner loading-xs"
        />
        {{ $t('obUpdateCheck') }}
      </button>
      <template v-if="latest">
        <span class="text-base-content/70">{{ $t('obUpdateLatest') }}:</span>
        <span class="font-mono">{{ latest.latest }}</span>
        <StatusBadge
          :on="!latest.hasUpdate"
          :on-text="$t('obUpdateUpToDate')"
          :off-text="$t('obUpdateAvailable')"
        />
      </template>

      <span
        class="text-base-content/35 shrink-0 select-none"
        aria-hidden="true"
      >|</span>
      <div class="flex flex-wrap items-center app-inline-gap gap-y-2">
        <span class="font-medium">{{ $t('obUpdateAuto') }}</span>
        <input
          type="checkbox"
          class="toggle toggle-sm"
          :checked="plan.auto"
          :aria-label="$t('obUpdateAuto')"
          @change="savePlan({ auto: ($event.target as HTMLInputElement).checked })"
        >
        <div
          class="flex flex-wrap items-center app-inline-gap gap-y-2"
          :class="!plan.auto && 'opacity-50'"
        >
          <span class="text-base-content/70">{{ $t('geoUpdateEvery') }}</span>
          <select
            class="select select-sm w-24"
            :value="plan.days"
            :disabled="!plan.auto"
            :aria-label="`${$t('obUpdateAuto')} ${$t('geoUpdateEvery')}`"
            @change="savePlan({ days: Number(($event.target as HTMLSelectElement).value) })"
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
            :disabled="!plan.auto"
            :aria-label="`${$t('obUpdateAuto')} ${$t('obUpdateAutoAt')}`"
            @change="savePlan({ hour: Number(($event.target as HTMLSelectElement).value) })"
          >
            <option
              v-for="h in 24"
              :key="h - 1"
              :value="h - 1"
            >{{ String(h - 1).padStart(2, '0') }}:00</option>
          </select>
        </div>
      </div>
    </div>
    <p class="text-base-content/50 text-xs">{{ $t('obUpdateAutoHint') }}</p>
  </div>

  <OpenboxUpdateConfirmDialog
    v-model="confirmOpen"
    :current="latest?.current || updateInfo?.version || ''"
    :latest="latest?.latest || ''"
    :loading="notesLoading"
    :note="note"
    :url="notesUrl"
    :starting="updateStarting"
    @confirm="confirmUpdate"
  />
</template>

<script setup lang="ts">
import type { OpenboxProfile, OpenboxUpdateChannel, OpenboxUpdateNote } from '@/api/openbox'
import { checkUpdate, fetchUpdateNotes } from '@/api/openbox'
import StatusBadge from '@/components/common/StatusBadge.vue'
import OpenboxUpdateConfirmDialog from '@/components/kernel/OpenboxUpdateConfirmDialog.vue'
import {
  refreshUpdateInfo,
  startUpdate,
  updateDialogOpen,
  updateInfo,
  updateRunning,
  updateStarting,
} from '@/composables/openboxUpdate'
import { showNotification } from '@/helper/notification'
import { computed, onMounted, ref } from 'vue'

const props = defineProps<{
  profile: OpenboxProfile
  patchProfile: (patch: Record<string, unknown>) => Promise<OpenboxProfile>
}>()

const latest = ref<{ current: string; latest: string; hasUpdate: boolean } | null>(null)
const checking = ref(false)
const plan = computed(() => ({
  auto: props.profile.updates?.openbox?.auto === true,
  hour: props.profile.updates?.openbox?.hour ?? 4,
  days: props.profile.updates?.openbox?.days ?? 1,
}))
const UPDATE_CHANNEL: OpenboxUpdateChannel = 'auto'

const confirmOpen = ref(false)
const note = ref<OpenboxUpdateNote | null>(null)
const notesLoading = ref(false)
const notesUrl = ref('https://github.com/timeflysoon/Open-Box/releases')
let notesFor = ''

const openConfirm = async () => {
  const version = latest.value?.latest || ''
  if (!version) return
  confirmOpen.value = true
  if (notesFor === version) return
  notesFor = version
  notesLoading.value = true
  note.value = null
  try {
    const r = await fetchUpdateNotes(version)
    note.value = r.note
    if (r.url) notesUrl.value = r.url
  } catch {
    notesFor = ''
  } finally {
    notesLoading.value = false
  }
}

const confirmUpdate = async () => {
  if (await startUpdate(UPDATE_CHANNEL)) confirmOpen.value = false
}

const check = async () => {
  checking.value = true
  try {
    const r = await checkUpdate()
    latest.value = r
    if (r.hasUpdate) void openConfirm()
    else showNotification({ content: 'obUpdateUpToDateToast', params: { latest: r.latest }, type: 'alert-success' })
  } catch (err) {
    showNotification({
      content: 'obUpdateCheckFailed',
      params: { message: err instanceof Error ? err.message : String(err) },
      type: 'alert-error',
    })
  } finally {
    checking.value = false
  }
}

const savePlan = async (patch: Partial<{ auto: boolean; hour: number; days: number }>) => {
  try {
    await props.patchProfile({ updates: { openbox: { ...plan.value, ...patch } } })
    showNotification({ content: 'obUpdatePlanSaved', key: 'ob-update-plan', type: 'alert-success' })
  } catch (err) {
    showNotification({
      content: 'routingSaveFailed',
      params: { message: err instanceof Error ? err.message : String(err) },
      key: 'ob-update-plan',
      type: 'alert-error',
    })
  }
}

onMounted(() => {
  void refreshUpdateInfo()
})
</script>
