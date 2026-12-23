<template>
  <DialogWrapper
    v-model="isOpen"
    :title="$t('changePassword')"
  >
    <div
      class="flex flex-col gap-3 text-sm"
      @keydown.enter="handleSubmit"
    >
      <p class="text-base-content/70">
        {{ $t('changePasswordDescription') }}
      </p>

      <div class="flex flex-col gap-1">
        <label class="text-sm">{{ $t('currentPassword') }}</label>
        <PasswordInput
          v-model="currentPassword"
          class="w-full"
          autocomplete="current-password"
          autofocus
        />
      </div>

      <div class="flex flex-col gap-1">
        <label class="text-sm">{{ $t('newPassword') }}</label>
        <PasswordInput
          v-model="newPassword"
          class="w-full"
          autocomplete="new-password"
        />
        <p class="text-base-content/60 text-xs">{{ $t('passwordMinLengthHint') }}</p>
      </div>

      <div class="flex flex-col gap-1">
        <label class="text-sm">{{ $t('confirmNewPassword') }}</label>
        <PasswordInput
          v-model="confirmPassword"
          class="w-full"
          autocomplete="new-password"
        />
      </div>

      <div
        v-if="showDisableOption"
        class="rounded-box border border-base-content/10 p-3"
      >
        <label class="flex cursor-pointer items-start gap-2">
          <input
            v-model="disableApiKeys"
            type="checkbox"
            class="checkbox checkbox-sm mt-0.5"
            :disabled="loadingCount"
          />
          <span class="text-sm">{{ activeKeysLabel }}</span>
        </label>
        <p class="mt-1 text-xs text-base-content/60">
          {{ loadingCount || countUnknown || activeApiKeys > 0 ? $t('changePasswordDisableApiKeysHint') : $t('changePasswordDisableApiKeysEmptyHint') }}
        </p>
      </div>

      <button
        class="btn btn-primary btn-sm w-full"
        :disabled="loading"
        @click="handleSubmit"
      >
        {{ $t('changePassword') }}
      </button>
    </div>
  </DialogWrapper>
</template>

<script setup lang="ts">
import { fetchApiKeys } from '@/api/apiKeys'
import { showNotification } from '@/helper/notification'
import DialogWrapper from '@/components/common/DialogWrapper.vue'
import PasswordInput from '@/components/common/PasswordInput.vue'
import {
  ACCESS_PASSWORD_INVALID_CODE,
  changePassword,
  PASSWORD_TOO_SHORT_CODE,
} from '@/store/auth'
import { useI18n } from 'vue-i18n'
import { computed, onBeforeUnmount, ref, watch } from 'vue'

const isOpen = defineModel<boolean>({ required: true })

const MIN_PASSWORD_LENGTH = 4


const currentPassword = ref('')
const newPassword = ref('')
const confirmPassword = ref('')
const loading = ref(false)
const { t } = useI18n()
const activeApiKeys = ref(0)
const loadingCount = ref(false)
const countUnknown = ref(false)
const disableApiKeys = ref(false)
let countController: AbortController | null = null
let countSeq = 0

const showDisableOption = computed(() => loadingCount.value || countUnknown.value || activeApiKeys.value > 0)
const activeKeysLabel = computed(() => {
  if (loadingCount.value) return t('changePasswordDisableApiKeysLoading')
  if (countUnknown.value) return t('changePasswordDisableApiKeysUnknown')
  return t('changePasswordDisableApiKeys', { count: activeApiKeys.value })
})

const abortCount = () => {
  countSeq++
  countController?.abort()
  countController = null
  loadingCount.value = false
}
const loadActiveKeys = async () => {
  abortCount()
  const seq = countSeq
  const ctrl = new AbortController()
  countController = ctrl
  loadingCount.value = true
  countUnknown.value = false
  try {
    const res = await fetchApiKeys(ctrl.signal)
    if (seq !== countSeq) return
    activeApiKeys.value = (res.list ?? []).filter((k) => k.enabled).length
    if (activeApiKeys.value === 0) disableApiKeys.value = false
  } catch (err) {
    if ((err as { name?: string })?.name === 'AbortError' || seq !== countSeq) return
    countUnknown.value = true
    activeApiKeys.value = 0
    showNotification({ content: 'changePasswordApiKeyCountLoadFailed', type: 'alert-warning', key: 'change-password-apikey-count' })
  } finally {
    if (seq === countSeq) loadingCount.value = false
  }
}

const resetForm = () => {
  currentPassword.value = ''
  newPassword.value = ''
  confirmPassword.value = ''
}

// Fresh form every time the dialog opens, so a previous run's error/success
// message or half-typed passwords never linger into the next attempt.
watch(isOpen, (open) => {
  if (open) {
    resetForm()
    disableApiKeys.value = false
    activeApiKeys.value = 0
    countUnknown.value = false
    void loadActiveKeys()
  } else {
    abortCount()
  }
})
onBeforeUnmount(abortCount)

const handleSubmit = async () => {
  if (loading.value) return


  if (newPassword.value.length < MIN_PASSWORD_LENGTH) {
    showNotification({ content: 'passwordMinLengthHint', type: 'alert-error' })
    return
  }

  if (newPassword.value !== confirmPassword.value) {
    showNotification({ content: 'passwordsDoNotMatch', type: 'alert-error' })
    return
  }

  loading.value = true

  try {
    const result = await changePassword(currentPassword.value, newPassword.value, {
      disableAllApiKeys: showDisableOption.value && disableApiKeys.value,
    })

    if (!result.ok) {
      if (result.code === ACCESS_PASSWORD_INVALID_CODE) {
        showNotification({ content: 'currentPasswordIncorrect', type: 'alert-error' })
      } else if (result.code === PASSWORD_TOO_SHORT_CODE) {
        showNotification({ content: 'passwordMinLengthHint', type: 'alert-error' })
      } else {
        showNotification({ content: 'changePasswordFailed', type: 'alert-error' })
      }
      return
    }

    // 改完就关:提示已经在右上角弹了,留着空表单只会让人以为没成功
    if (result.disabledApiKeys > 0) {
      showNotification({
        content: t('passwordChangedWithApiKeysDisabled', { count: result.disabledApiKeys }),
        raw: true,
        type: 'alert-success',
      })
    } else {
      showNotification({ content: 'passwordChanged', type: 'alert-success' })
    }
    resetForm()
    isOpen.value = false
  } catch {
    showNotification({ content: 'changePasswordFailed', type: 'alert-error' })
  } finally {
    loading.value = false
  }
}
</script>
