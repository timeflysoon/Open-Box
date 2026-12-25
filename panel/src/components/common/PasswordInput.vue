<template>
  <!-- 密码输入框:右侧小眼睛明文/密文切换;脱敏凭据可提供 onReveal 按需取回明文,有值时还可在眼睛旁一键复制 -->
  <span :class="['input input-sm inline-flex min-w-0 items-center gap-1.5', $attrs.class]">
    <input
      v-bind="inputAttrs"
      v-model="value"
      :type="revealed ? 'text' : 'password'"
      :disabled="disabled"
      class="min-w-0 grow"
      @input="onInput"
    />
    <span
      v-if="showActions"
      class="inline-flex shrink-0 items-center gap-1.5"
    >
      <button
        v-if="showCopy"
        type="button"
        class="text-base-content/60 hover:text-base-content flex shrink-0 cursor-pointer items-center disabled:cursor-default"
        :aria-label="$t('copy')"
        :disabled="disabled"
        @click.prevent.stop="copy"
        @keydown.enter.stop
      >
        <CheckIcon
          v-if="copied"
          class="text-success h-4 w-4"
        />
        <ClipboardDocumentIcon
          v-else
          class="h-4 w-4"
        />
      </button>
      <button
        type="button"
        class="text-base-content/60 hover:text-base-content flex shrink-0 cursor-pointer items-center disabled:cursor-default"
        :aria-label="$t(revealed ? 'hidePassword' : 'showPassword')"
        :aria-pressed="revealed"
        :disabled="disabled || loading"
        @click.prevent.stop="onToggle"
        @keydown.enter.stop
      >
        <span
          v-if="loading"
          class="loading loading-spinner loading-xs"
        />
        <EyeSlashIcon
          v-else-if="revealed"
          class="h-4 w-4"
        />
        <EyeIcon
          v-else
          class="h-4 w-4"
        />
      </button>
    </span>
  </span>
</template>

<script setup lang="ts">
import { copyText } from '@/helper/clipboard'
import { showNotification } from '@/helper/notification'
import { CheckIcon, ClipboardDocumentIcon, EyeIcon, EyeSlashIcon } from '@heroicons/vue/24/outline'
import { computed, onBeforeUnmount, ref, useAttrs, watch } from 'vue'

defineOptions({ inheritAttrs: false })

const props = defineProps<{
  disabled?: boolean
  // 档案接口脱敏后的凭据占位:点眼睛时通过 onReveal 取回明文
  masked?: boolean
  onReveal?: () => Promise<string | null | undefined | false | void> | string | null | false | void
}>()

const value = defineModel<string>({ default: '' })
const attrs = useAttrs()
// class 给外层 span,其余属性给 input
const inputAttrs = computed(() =>
  Object.fromEntries(Object.entries(attrs).filter(([key]) => key !== 'class')),
)

const revealed = ref(false)
const loading = ref(false)
const copied = ref(false)
let copyTimer: ReturnType<typeof setTimeout> | null = null
let revealSeq = 0
let revealEpoch = 0
let internalWrite = false
let disposed = false

const showActions = computed(() => !!value.value || !!(props.masked && props.onReveal))
const showCopy = computed(() => revealed.value && !!value.value)

const cancelLoading = () => {
  revealEpoch += 1
  if (loading.value) {
    revealSeq += 1
    loading.value = false
  }
}
const onInput = () => cancelLoading()

watch(value, (next) => {
  copied.value = false
  if (!internalWrite && loading.value) {
    revealSeq += 1
    loading.value = false
  }
  if (!next) revealed.value = false
})
watch(
  () => props.masked,
  (masked) => {
    if (!masked && !value.value && loading.value) {
      revealSeq += 1
      loading.value = false
    }
  },
)

const onToggle = async () => {
  if (props.disabled || loading.value) return
  if (revealed.value) {
    revealed.value = false
    return
  }
  if (!value.value && props.masked && props.onReveal) {
    const seq = ++revealSeq
    const epoch = revealEpoch
    loading.value = true
    try {
      const result = await props.onReveal?.()
      if (
        !disposed &&
        seq === revealSeq &&
        epoch === revealEpoch &&
        result &&
        (!value.value || value.value === result)
      ) {
        if (value.value !== result) {
          internalWrite = true
          try {
            value.value = String(result)
          } finally {
            internalWrite = false
          }
        }
        revealed.value = true
      }
    } finally {
      if (!disposed && seq === revealSeq) loading.value = false
    }
    return
  }
  if (value.value) revealed.value = true
}

const copy = async () => {
  if (!value.value) return
  const ok = await copyText(value.value)
  if (ok) {
    copied.value = true
    if (copyTimer) clearTimeout(copyTimer)
    copyTimer = setTimeout(() => {
      copied.value = false
    }, 1800)
    showNotification({ content: 'copySuccess', type: 'alert-success', key: 'password-input-copy' })
  } else {
    showNotification({ content: 'copyFailed', type: 'alert-error', key: 'password-input-copy' })
  }
}

onBeforeUnmount(() => {
  disposed = true
  revealSeq += 1
  if (copyTimer) clearTimeout(copyTimer)
})
</script>
