<template>
  <DialogWrapper
    v-model="open"
    :title="$t(isEdit ? 'apiKeysEditKeyTitle' : 'apiKeysCreateKeyTitle')"
    mobile-fullscreen
  >
    <div class="flex flex-col gap-4 text-sm">
      <div class="flex flex-col gap-1">
        <label class="text-sm">{{ $t('apiKeysKeyName') }}</label>
        <input
          v-model="name"
          type="text"
          class="input input-sm w-full"
          :placeholder="$t('apiKeysKeyNamePlaceholder')"
          maxlength="80"
          autocomplete="off"
        />
      </div>
      <div class="flex flex-col gap-1">
        <label class="text-sm">{{ $t('apiKeysPresetSectionTitle') }}</label>
        <select
          v-model="groupId"
          class="select select-sm w-full"
          :aria-label="$t('apiKeysPresetSectionTitle')"
        >
          <option value="">{{ $t('apiKeysCustomPreset') }}</option>
          <option
            v-for="g in groups"
            :key="g.id"
            :value="g.id"
          >
            {{ g.name }} · {{ g.accessMode === 'read_write' ? $t('apiKeysAccessModeReadWrite') : $t('apiKeysAccessModeReadOnly') }}
          </option>
        </select>
      </div>
      <div
        v-if="!groupId"
        class="flex flex-col gap-2"
      >
        <ApiKeyPermissionPicker
          v-model="modules"
          :modules="moduleDefs"
        />
      </div>
      <div class="flex flex-col gap-1">
        <label class="text-sm">{{ $t('apiKeysExpiryLabel') }}</label>
        <select
          v-model.number="expiry"
          class="select select-sm w-full"
          :aria-label="$t('apiKeysExpiryLabel')"
        >
          <option
            v-if="isEdit"
            :value="-1"
          >
            {{ $t('apiKeysExpiryKeep') }}
          </option>
          <option :value="30">{{ $t('apiKeysExpiryDays', { days: 30 }) }}</option>
          <option :value="90">{{ $t('apiKeysExpiryDays', { days: 90 }) }}</option>
          <option :value="365">{{ $t('apiKeysExpiryDays', { days: 365 }) }}</option>
          <option :value="0">{{ $t('apiKeysExpiryNever') }}</option>
        </select>
        <p
          v-if="isEdit"
          class="text-xs text-base-content/60"
        >
          {{ $t('apiKeysExpiryEditShortHint') }}
        </p>
      </div>
      <p class="text-xs text-base-content/60">
        {{ $t('apiKeysFooterRevealHint') }}
      </p>
    </div>
    <template #footer>
      <button
        type="button"
        class="btn btn-ghost btn-sm"
        :disabled="saving"
        @click="open = false"
      >
        {{ $t('cancel') }}
      </button>
      <button
        type="button"
        class="btn btn-primary btn-sm"
        :disabled="saving"
        @click="submit"
      >
        <span
          v-if="saving"
          class="loading loading-spinner loading-xs"
        />
        {{ $t(isEdit ? 'save' : 'apiKeysCreateAndGenerate') }}
      </button>
    </template>
  </DialogWrapper>
</template>

<script setup lang="ts">
import {
  createApiKey,
  updateApiKey,
  type ApiKeyGroup,
  type ApiKeyItem,
  type ApiKeyModuleDef,
  type ApiKeyModulePermissions,
} from '@/api/apiKeys'
import DialogWrapper from '@/components/common/DialogWrapper.vue'
import { showNotification } from '@/helper/notification'
import { useI18n } from 'vue-i18n'
import { computed, ref, watch } from 'vue'
import ApiKeyPermissionPicker from './ApiKeyPermissionPicker.vue'

const props = defineProps<{
  apiKey?: ApiKeyItem | null
  groups: ApiKeyGroup[]
  moduleDefs: ApiKeyModuleDef[]
}>()
const open = defineModel<boolean>({ required: true })
const emit = defineEmits<{ saved: [payload: { item: ApiKeyItem; secret: string }] }>()
const { t } = useI18n()

const name = ref('')
const groupId = ref('')
const modules = ref<ApiKeyModulePermissions>({})
const expiry = ref(0)
const saving = ref(false)
const isEdit = computed(() => Boolean(props.apiKey))

watch(open, (v) => {
  if (!v) return
  const k = props.apiKey
  name.value = k?.name ?? ''
  groupId.value = k?.groupId ?? ''
  modules.value = k?.groupId ? {} : (k?.modules ? JSON.parse(JSON.stringify(k.modules)) : {})
  expiry.value = isEdit.value ? -1 : 0
})

const fail = (err: unknown) => {
  const msg = err instanceof Error ? err.message : String(err)
  showNotification({ content: msg || t('apiKeysOperationFailed'), raw: true, type: 'alert-error', key: 'api-key-form' })
}

const submit = async () => {
  if (saving.value) return
  const nm = name.value.trim()
  if (!nm) {
    showNotification({ content: 'apiKeysKeyNameRequired', type: 'alert-error', key: 'api-key-form' })
    return
  }
  const gid = groupId.value
  if (!gid && Object.keys(modules.value).length === 0) {
    showNotification({ content: 'apiKeysGroupModulesRequired', type: 'alert-error', key: 'api-key-form' })
    return
  }
  const accessMode = Object.values(modules.value).some((p) => p.includes('write')) ? 'read_write' : 'read_only'
  const body: {
    name: string
    groupId?: string
    accessMode?: string
    modules?: ApiKeyModulePermissions
    expiresInDays?: number
  } = { name: nm }
  if (gid) {
    body.groupId = gid
  } else {
    body.groupId = ''
    body.accessMode = accessMode
    body.modules = modules.value
  }
  if (!isEdit.value || expiry.value !== -1) body.expiresInDays = Math.max(0, expiry.value)
  saving.value = true
  try {
    if (props.apiKey) {
      const r = await updateApiKey(props.apiKey.id, body)
      showNotification({ content: t('apiKeysKeyUpdated', { name: r.item.name }), raw: true, type: 'alert-success', key: 'api-key-form' })
      emit('saved', { item: r.item, secret: '' })
    } else {
      const r = await createApiKey(body)
      emit('saved', { item: r.item, secret: r.secret })
    }
    open.value = false
  } catch (err) {
    fail(err)
  } finally {
    saving.value = false
  }
}
</script>
