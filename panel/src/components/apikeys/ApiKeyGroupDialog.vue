<template>
  <DialogWrapper
    v-model="open"
    :title="$t(group ? 'apiKeysGroupEditTitle' : 'apiKeysGroupCreateTitle')"
    mobile-fullscreen
  >
    <div class="flex flex-col gap-4 text-sm">
      <div class="flex flex-col gap-1">
        <label class="text-sm">{{ $t('apiKeysGroupName') }}</label>
        <input
          v-model="name"
          type="text"
          class="input input-sm w-full"
          :placeholder="$t('apiKeysGroupNamePlaceholder')"
          maxlength="80"
          autocomplete="off"
        />
      </div>
      <div class="flex flex-col gap-1">
        <label class="text-sm">{{ $t('apiKeysGroupDescription') }}</label>
        <input
          v-model="description"
          type="text"
          class="input input-sm w-full"
          :placeholder="$t('apiKeysGroupDescriptionPlaceholder')"
          maxlength="200"
          autocomplete="off"
        />
      </div>
      <div class="flex flex-col gap-2">
        <div class="text-sm font-medium">{{ $t('apiKeysPresetSectionTitle') }}</div>
        <ApiKeyPermissionPicker
          v-model="modules"
          :modules="moduleDefs"
        />
      </div>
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
        {{ $t(group ? 'apiKeysGroupSave' : 'apiKeysGroupCreate') }}
      </button>
    </template>
  </DialogWrapper>
</template>

<script setup lang="ts">
import { createApiKeyGroup, updateApiKeyGroup, type ApiKeyGroup, type ApiKeyModuleDef, type ApiKeyModulePermissions } from '@/api/apiKeys'
import DialogWrapper from '@/components/common/DialogWrapper.vue'
import { showNotification } from '@/helper/notification'
import { useI18n } from 'vue-i18n'
import { ref, watch } from 'vue'
import ApiKeyPermissionPicker from './ApiKeyPermissionPicker.vue'

const props = defineProps<{
  group?: ApiKeyGroup | null
  moduleDefs: ApiKeyModuleDef[]
}>()
const open = defineModel<boolean>({ required: true })
const emit = defineEmits<{ saved: [group: ApiKeyGroup, created: boolean] }>()
const { t } = useI18n()

const name = ref('')
const description = ref('')
const modules = ref<ApiKeyModulePermissions>({})
const saving = ref(false)

watch(open, (v) => {
  if (!v) return
  name.value = props.group?.name ?? ''
  description.value = props.group?.description ?? ''
  modules.value = props.group?.modules ? JSON.parse(JSON.stringify(props.group.modules)) : {}
})

const fail = (err: unknown) => {
  const msg = err instanceof Error ? err.message : String(err)
  showNotification({ content: msg || t('apiKeysOperationFailed'), raw: true, type: 'alert-error', key: 'api-key-group-form' })
}

const submit = async () => {
  if (saving.value) return
  const nm = name.value.trim()
  if (!nm) {
    showNotification({ content: 'apiKeysGroupNameRequired', type: 'alert-error', key: 'api-key-group-form' })
    return
  }
  if (Object.keys(modules.value).length === 0) {
    showNotification({ content: 'apiKeysGroupModulesRequired', type: 'alert-error', key: 'api-key-group-form' })
    return
  }
  const accessMode = Object.values(modules.value).some((p) => p.includes('write')) ? 'read_write' : 'read_only'
  saving.value = true
  try {
    const body = { name: nm, description: description.value.trim(), accessMode, modules: modules.value }
    if (props.group) {
      const r = await updateApiKeyGroup(props.group.id, body)
      showNotification({ content: t('apiKeysGroupUpdated', { name: r.item.name }), raw: true, type: 'alert-success', key: 'api-key-group-form' })
      emit('saved', r.item, false)
    } else {
      const r = await createApiKeyGroup(body)
      showNotification({ content: t('apiKeysGroupCreated', { name: r.item.name }), raw: true, type: 'alert-success', key: 'api-key-group-form' })
      emit('saved', r.item, true)
    }
    open.value = false
  } catch (err) {
    fail(err)
  } finally {
    saving.value = false
  }
}
</script>
