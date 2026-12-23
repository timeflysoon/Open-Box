<template>
  <DialogWrapper
    v-model="open"
    :title="$t(titleKey)"
  >
    <div class="flex flex-col gap-3 text-sm">
      <p class="font-medium">{{ $t('apiKeysGeneratedSecretLabel') }}</p>
      <div class="flex items-center gap-2">
        <input
          :type="visible ? 'text' : 'password'"
          class="input input-sm min-w-0 flex-1 font-mono"
          :value="secret"
          readonly
          :aria-label="$t('apiKeysGeneratedSecretLabel')"
        />
        <button
          type="button"
          class="btn btn-ghost btn-sm btn-square"
          :aria-label="visible ? $t('apiKeysHideSecret') : $t('apiKeysShowSecret')"
          @click="visible = !visible"
        >
          <EyeSlashIcon
            v-if="visible"
            class="h-4 w-4"
          />
          <EyeIcon
            v-else
            class="h-4 w-4"
          />
        </button>
        <button
          type="button"
          class="btn btn-ghost btn-sm btn-square"
          :aria-label="$t('copy')"
          @click="copySecret"
        >
          <ClipboardDocumentIcon class="h-4 w-4" />
        </button>
      </div>
      <p class="text-xs text-base-content/60">
        {{ $t('apiKeysGeneratedSecretHint') }}
      </p>
    </div>
  </DialogWrapper>
</template>

<script setup lang="ts">
import { showNotification } from '@/helper/notification'
import { ClipboardDocumentIcon, EyeIcon, EyeSlashIcon } from '@heroicons/vue/24/outline'
import { ref, watch } from 'vue'
import DialogWrapper from '@/components/common/DialogWrapper.vue'

const props = defineProps<{ secret: string; titleKey: string }>()
const open = defineModel<boolean>({ required: true })
const visible = ref(false)
watch(open, (v) => {
  if (v) visible.value = false
})
const copySecret = async () => {
  try {
    await navigator.clipboard.writeText(props.secret)
    showNotification({ content: 'copySuccess', type: 'alert-success', key: 'api-key-secret-copy' })
  } catch {
    showNotification({ content: 'copyFailed', type: 'alert-error', key: 'api-key-secret-copy' })
  }
}
</script>
