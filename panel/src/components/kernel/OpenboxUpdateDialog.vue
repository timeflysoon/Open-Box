<template>
  <!-- 升级进度弹窗。挂在 App 根上(不在「后端设置」那一页里):升级期间面板会重启一次、
       内核再重启一次,用户待在哪一页都该看得见进度,刷新或重新登录之后也要接着显示。 -->
  <DialogWrapper
    v-model="updateDialogOpen"
    :title="$t('obUpdateDialogTitle')"
    box-class="w-full max-w-2xl"
    content-class="flex flex-col overflow-hidden!"
  >
    <div class="app-card-gap flex min-h-0 flex-col text-sm">
      <div class="flex items-center gap-2">
        <span
          v-if="updateRunning"
          class="loading loading-spinner loading-xs"
        />
        <span>{{ stageText }}</span>
        <span
          v-if="updateProgress?.message"
          class="text-base-content/60 truncate text-xs"
          >{{ updateProgress.message }}</span
        >
      </div>
      <progress
        class="progress progress-primary w-full"
        :value="updatePercent ?? undefined"
        max="100"
      />
      <!-- 与上游 526 一致的三行详情:当前下载源 / 下载进度(含速率) / 切源记录。
           后端没给就不显示该行/该块,旧后端也能正常跑。 -->
      <div
        v-if="updateSourceLabel || updateTransfer || updateSpeed || updateAttempts"
        class="bg-base-200/50 flex flex-col gap-1 rounded-lg px-3 py-2 text-xs"
      >
        <div
          v-if="updateSourceLabel"
          class="flex flex-wrap items-center justify-between gap-2"
        >
          <span class="text-base-content/60">{{ $t('obUpdateSourceLabel') }}</span>
          <span class="font-mono font-medium">{{ updateSourceLabel }}</span>
        </div>
        <div
          v-if="updateTransfer || updateSpeed"
          class="flex flex-wrap items-center justify-between gap-2"
        >
          <span class="text-base-content/60">{{ $t('obUpdateTransferLabel') }}</span>
          <span class="font-mono tabular-nums">
            <template v-if="updateTransfer">{{ updateTransfer }}</template>
            <template v-if="updateTransfer && updatePercent !== null">
              ({{ updatePercent }}%)</template
            >
            <template v-if="updateTransfer && updateSpeed"> · </template>
            <template v-if="updateSpeed">{{ updateSpeed }}</template>
          </span>
        </div>
        <div
          v-if="updateAttempts"
          class="flex flex-col gap-0.5"
        >
          <span class="text-base-content/60">{{ $t('obUpdateAttemptsLabel') }}</span>
          <span class="text-base-content/70 font-mono break-all">{{ updateAttempts }}</span>
        </div>
      </div>
      <p class="text-base-content/60 text-xs">{{ $t('obUpdateDialogHint') }}</p>
      <pre
        v-if="updateInfo?.logTail"
        class="bg-base-200/60 max-h-64 min-h-0 overflow-auto rounded-lg p-2 font-mono text-xs whitespace-pre-wrap"
        >{{ updateInfo.logTail }}</pre
      >
    </div>
    <template #footer>
      <div class="flex justify-end gap-2">
        <button
          v-if="updateRunning"
          type="button"
          class="btn btn-sm"
          :disabled="!updateCancellable"
          @click="cancelRunningUpdate"
        >
          {{ $t('cancel') }}
        </button>
        <button
          type="button"
          class="btn btn-sm"
          @click="updateDialogOpen = false"
        >
          {{ $t(updateRunning ? 'obUpdateDialogHide' : 'close') }}
        </button>
      </div>
    </template>
  </DialogWrapper>
</template>

<script setup lang="ts">
import DialogWrapper from '@/components/common/DialogWrapper.vue'
import {
  cancelRunningUpdate,
  updateAttempts,
  updateCancellable,
  updateDialogOpen,
  updateInfo,
  updatePercent,
  updateProgress,
  updateRunning,
  updateSourceLabel,
  updateSpeed,
  updateTransfer,
} from '@/composables/openboxUpdate'
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'

const { t } = useI18n()

const stageText = computed(() => {
  const stage = updateProgress.value?.stage || ''
  const key = `obUpdateStage_${stage}`
  const text = t(key)
  return text === key ? stage : text
})
</script>
