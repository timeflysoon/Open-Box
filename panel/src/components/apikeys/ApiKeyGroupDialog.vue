<template>
  <DialogWrapper
    v-model="open"
    :title="$t(group ? 'apiKeysGroupEditTitle' : 'apiKeysGroupCreateTitle')"
    box-class="w-full max-w-3xl max-md:max-h-[90dvh]!"
    content-class="[@media(min-width:640px)_and_(min-height:560px)]:flex [@media(min-width:640px)_and_(min-height:560px)]:flex-col [@media(min-width:640px)_and_(min-height:560px)]:overflow-hidden! [@media(max-width:639px)_and_(min-height:740px)]:flex [@media(max-width:639px)_and_(min-height:740px)]:flex-col [@media(max-width:639px)_and_(min-height:740px)]:overflow-hidden!"
  >
    <div class="app-card-gap flex min-h-0 flex-col text-sm">
      <div class="grid shrink-0 grid-cols-1 gap-3 sm:grid-cols-2">
        <div class="flex flex-col gap-1">
          <label
            for="api-key-group-name"
            class="text-xs font-medium"
          >{{ $t('apiKeysGroupName') }}</label>
          <input
            id="api-key-group-name"
            v-model="name"
            type="text"
            class="input input-sm w-full"
            maxlength="64"
            :placeholder="$t('apiKeysGroupNamePlaceholder')"
          />
        </div>
        <div class="flex flex-col gap-1">
          <label
            for="api-key-group-desc"
            class="text-xs font-medium"
          >{{ $t('apiKeysGroupDescription') }}</label>
          <input
            id="api-key-group-desc"
            v-model="description"
            type="text"
            class="input input-sm w-full"
            maxlength="256"
            :placeholder="$t('apiKeysGroupDescriptionPlaceholder')"
          />
        </div>
      </div>
      <div class="flex min-h-0 flex-col gap-2">
        <ApiKeyPermissionPicker
          v-model="modules"
          :modules="moduleDefs"
        />
        <p class="text-base-content/60 shrink-0 text-xs leading-relaxed">
          {{ $t('apiKeysWriteImpliesReadNote') }}
        </p>
      </div>
    </div>
    <template #footer>
      <button
        type="button"
        class="btn btn-sm"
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
      const key = 'api-key-group-form'
      if (r.revokedStreams > 0) {
        showNotification({ content: t('apiKeysGroupUpdatedWithStreams', { name: r.item.name, count: r.revokedStreams }), raw: true, type: 'alert-success', key })
      } else {
        showNotification({ content: t('apiKeysGroupUpdated', { name: r.item.name }), raw: true, type: 'alert-success', key })
      }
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
