<template>
  <!-- 全站确认框:由 composables/confirm 的 confirm() 唤起,挂在 App 上。
      按遮罩 / 右上角关闭也当作「取消」——否则 Promise 永远不 resolve,调用处卡住。 -->
  <DialogWrapper
    v-model="confirmState.open"
    :title="confirmState.title || $t('confirm')"
    modal-class="z-[1000]"
    :box-class="confirmState.boxClass || 'w-full max-w-lg'"
  >
    <p class="text-sm whitespace-pre-wrap">{{ confirmState.message }}</p>
    <template #footer>
      <button
        type="button"
        class="btn btn-sm"
        :disabled="confirmState.busy"
        @click="resolveConfirm(false)"
      >
        {{ $t('cancel') }}
      </button>
      <button
        type="button"
        class="btn btn-sm"
        :class="confirmState.confirmClass || (confirmState.danger ? 'btn-error' : 'btn-primary')"
        :disabled="confirmState.busy"
        @click="onConfirm"
      >
        <span v-if="confirmState.busy" class="loading loading-spinner loading-xs" />
        {{ confirmState.confirmText || $t('confirm') }}
      </button>
    </template>
  </DialogWrapper>
</template>

<script setup lang="ts">
import DialogWrapper from '@/components/common/DialogWrapper.vue'
import { confirmState, resolveConfirm } from '@/composables/confirm'
import { showNotification } from '@/helper/notification'
import { watch } from 'vue'

const onConfirm = () => {
  const action = confirmState.action
  if (!action) {
    resolveConfirm(true)
    return
  }
  confirmState.busy = true
  Promise.resolve()
    .then(() => action())
    .catch((error) => {
      showNotification({
        content: 'confirmActionFailed',
        params: { message: error instanceof Error ? error.message : String(error) },
        key: 'confirmation-action',
        type: 'alert-error',
      })
    })
    .finally(() => {
      confirmState.busy = false
      resolveConfirm(true)
    })
}

// 弹窗被关掉(遮罩、Esc、右上角 ×)时 open 变 false:同样按「取消」收口
watch(
  () => confirmState.open,
  (open, wasOpen) => {
    if (!open && wasOpen) resolveConfirm(false)
  },
)
</script>
