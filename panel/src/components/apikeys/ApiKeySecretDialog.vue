<template>
  <DialogWrapper
    v-model="open"
    :title="$t(titleKey)"
    box-class="w-full max-w-lg"
    footer-class="flex-wrap items-center justify-between gap-2"
  >
    <div class="app-card-gap flex min-h-0 flex-col text-sm">
      <div class="flex flex-col gap-1.5">
        <span class="text-xs font-medium">{{ $t('apiKeysGeneratedSecretLabel') }}</span>
        <div class="input input-sm bg-base-200/50 flex w-full items-center gap-1.5">
          <input
            ref="secretInputRef"
            :value="secret"
            :type="visible ? 'text' : 'password'"
            readonly
            :aria-label="$t('apiKeysGeneratedSecretLabel')"
            class="min-w-0 grow font-mono text-xs select-all"
            @focus="selectAll"
          />
          <button
            type="button"
            class="text-base-content/60 hover:text-base-content flex shrink-0 cursor-pointer items-center"
            :aria-label="visible ? $t('apiKeysHideSecret') : $t('apiKeysShowSecret')"
            :aria-pressed="visible"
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
            class="text-base-content/60 hover:text-base-content flex shrink-0 cursor-pointer items-center"
            :aria-label="$t('copy')"
            @click="copySecret"
          >
            <ClipboardDocumentIcon class="h-4 w-4" />
          </button>
        </div>
        <p class="text-base-content/60 text-xs leading-relaxed">
          {{ $t('apiKeysGeneratedSecretHint') }}
        </p>
      </div>
    </div>
    <template #footer>
      <div class="ml-auto flex items-center gap-2">
        <button
          type="button"
          class="btn btn-sm"
          @click="copySecret"
        >
          <ClipboardDocumentIcon class="h-4 w-4" />
          {{ $t('copy') }}
        </button>
        <button
          type="button"
          class="btn btn-primary btn-sm"
          @click="open = false"
        >
          {{ $t('close') }}
        </button>
      </div>
    </template>
  </DialogWrapper>
</template>

<script setup lang="ts">
import { showNotification } from '@/helper/notification'
import { ClipboardDocumentIcon, EyeIcon, EyeSlashIcon } from '@heroicons/vue/24/outline'
import { nextTick, ref, watch } from 'vue'
import DialogWrapper from '@/components/common/DialogWrapper.vue'

const props = defineProps<{ secret: string; titleKey: string }>()
const open = defineModel<boolean>({ required: true })
const visible = ref(true)
const secretInputRef = ref<HTMLInputElement | null>(null)
watch(open, async (v) => {
  if (!v) return
  visible.value = true
  await nextTick()
  secretInputRef.value?.focus()
})
const selectAll = () => {
  secretInputRef.value?.select()
}
const copySecret = async () => {
  try {
    await navigator.clipboard.writeText(props.secret)
    showNotification({ content: 'copySuccess', type: 'alert-success', key: 'api-key-secret-copy' })
  } catch {
    showNotification({ content: 'copyFailed', type: 'alert-error', key: 'api-key-secret-copy' })
  }
}
</script>
