<template>
  <div>
    <button
      ref="triggerRef"
      type="button"
      class="badge badge-sm shrink-0 cursor-pointer whitespace-nowrap tabular-nums"
      :class="badgeClass"
      :aria-expanded="open"
      aria-haspopup="dialog"
      @click.stop="toggle"
    >
      {{ badgeText }}
    </button>
    <Teleport to="#app-content">
      <div
        v-if="open"
        ref="panelRef"
        class="app-popover border-base-content/10 z-[1000] flex flex-col gap-2 rounded-lg border p-3 text-xs shadow-lg"
        :style="style"
        @click.stop
      >
        <div class="flex items-center justify-between gap-2">
          <span class="text-sm font-medium">{{ $t('unlockPopoverTitle') }}</span>
          <span class="badge badge-xs badge-ghost uppercase">{{
            (status.filterMode || 'and').toUpperCase()
          }}</span>
        </div>
        <div class="flex flex-col gap-1">
          <span class="text-base-content/60">{{ $t('unlockPopoverRequired') }}</span>
          <div class="flex flex-wrap gap-1">
            <span
              v-for="item in status.filter || []"
              :key="item"
              class="badge badge-sm badge-ghost"
              >{{ capabilityLabel(item) }}</span
            >
          </div>
        </div>
        <div
          class="border-base-content/10 grid grid-cols-[auto_1fr] gap-x-3 gap-y-1 border-t pt-2 tabular-nums"
        >
          <span class="text-base-content/60">{{ $t('unlockPopoverTarget') }}</span>
          <span class="truncate text-right font-medium">{{ status.logicalTarget || '—' }}</span>
          <template v-if="!inactive">
            <span class="text-base-content/60">{{ $t('unlockPopoverMatched') }}</span>
            <span class="text-right font-medium"
              >{{ status.matchedCount }}/{{ status.totalCount }}</span
            >
            <span class="text-base-content/60">{{ $t('unlockPopoverLastChecked') }}</span>
            <span class="text-right">{{ lastChecked }}</span>
          </template>
        </div>
        <p
          v-if="status.excludedManualLanes"
          class="text-base-content/60 leading-relaxed"
        >
          {{ $t('unlockPopoverManualLanesExcluded') }}
        </p>
        <p
          v-if="status.status === 'inactive_manual'"
          class="text-base-content/60 leading-relaxed"
        >
          {{ $t('unlockPopoverManualInactiveHint') }}
        </p>
        <p
          v-else-if="status.status === 'inactive_builtin'"
          class="text-base-content/60 leading-relaxed"
        >
          {{ $t('unlockPopoverBuiltinInactiveHint') }}
        </p>
        <button
          v-if="!inactive"
          type="button"
          class="btn btn-sm mt-0.5 w-full"
          :disabled="running || rechecking"
          @click.stop="recheck"
        >
          <span
            v-if="running || rechecking"
            class="loading loading-spinner loading-xs"
          />
          {{ $t('unlockPopoverRecheck') }}
        </button>
      </div>
    </Teleport>
  </div>
</template>

<script setup lang="ts">
import type { OpenboxUnlockSchedulePolicyStatus } from '@/api/openbox'
import { runUnlockSchedule } from '@/api/openbox'
import { useAnchoredDropdown } from '@/composables/anchoredDropdown'
import { showNotification } from '@/helper/notification'
import { refreshUnlockScheduleStatus, unlockScheduleStatus } from '@/store/unlockSchedule'
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'

const props = defineProps<{
  policyName: string
  status: OpenboxUnlockSchedulePolicyStatus
}>()
const { t } = useI18n()
const { open, triggerRef, panelRef, style, toggle, close } = useAnchoredDropdown({
  minWidth: 264,
  maxHeight: 360,
})
const rechecking = ref(false)
const inactive = computed(
  () => props.status.status === 'inactive_manual' || props.status.status === 'inactive_builtin',
)
const running = computed(() => Boolean(unlockScheduleStatus.value?.running))
const badgeClass = computed(() => {
  switch (props.status.status) {
    case 'active':
      return 'badge-success badge-soft'
    case 'blocked_untested':
      return 'badge-warning badge-soft'
    case 'blocked_no_match':
      return 'badge-error badge-soft'
    default:
      return 'badge-ghost text-base-content/70'
  }
})
const badgeText = computed(() => {
  const status = props.status
  switch (status.status) {
    case 'active':
      return t('unlockBadgeFiltered', {
        matched: status.matchedCount ?? 0,
        total: status.totalCount ?? 0,
      })
    case 'blocked_untested': {
      const done = Math.max(0, (status.totalCount ?? 0) - (status.untestedCount ?? 0))
      return t('unlockBadgeChecking', { done, total: status.totalCount ?? 0 })
    }
    case 'blocked_no_match':
      return t('unlockBadgeRejected')
    case 'inactive_manual':
      return t('unlockBadgeManualInactive')
    default:
      return t('unlockBadgeBuiltinInactive')
  }
})
const lastChecked = computed(() => {
  if (!props.status.updatedAt) return t('unlockScheduleNever')
  const date = new Date(props.status.updatedAt)
  const pad = (v: number) => String(v).padStart(2, '0')
  return `${pad(date.getMonth() + 1)}-${pad(date.getDate())} ${pad(date.getHours())}:${pad(date.getMinutes())}`
})

const PLATFORM_NAMES: Record<string, string> = {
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
const capabilityLabel = (token: string) => {
  if (token === 'netflix:full') return `Netflix - ${t('nodeUnlockFull')}`
  if (token === 'netflix:originals') return `Netflix - ${t('nodeUnlockOriginals')}`
  return PLATFORM_NAMES[token] ?? token
}

const recheck = async () => {
  if (running.value || rechecking.value || inactive.value) return
  rechecking.value = true
  try {
    const result = await runUnlockSchedule(true)
    const key = `unlock-recheck:${props.policyName}`
    if (result.started) {
      showNotification({ content: 'unlockScheduleRunStarted', type: 'alert-success', key })
      close()
    } else if (result.reason === 'already_running' || result.reason === 'running') {
      showNotification({ content: 'unlockScheduleRunAlreadyRunning', type: 'alert-info', key })
    } else if (result.reason === 'inactive') {
      showNotification({ content: 'unlockScheduleRunInactive', type: 'alert-warning', key })
    } else {
      showNotification({
        content: 'unlockScheduleRunFailed',
        params: { message: result.reason || 'unknown' },
        type: 'alert-warning',
        key,
      })
    }
    await refreshUnlockScheduleStatus({ force: true })
  } catch (error) {
    showNotification({
      content: 'unlockScheduleRunFailed',
      params: { message: error instanceof Error ? error.message : String(error) },
      type: 'alert-error',
      key: `unlock-recheck:${props.policyName}`,
    })
  } finally {
    rechecking.value = false
  }
}
</script>
