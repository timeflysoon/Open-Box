<template>
  <DialogWrapper
    v-model="open"
    :title="$t(isEdit ? 'apiKeysEditKeyTitle' : 'apiKeysCreateKeyTitle')"
    box-class="w-full max-w-3xl max-md:max-h-[90dvh]!"
    content-class="[@media(min-width:640px)_and_(min-height:560px)]:flex [@media(min-width:640px)_and_(min-height:560px)]:flex-col [@media(min-width:640px)_and_(min-height:560px)]:overflow-hidden! [@media(max-width:639px)_and_(min-height:740px)]:flex [@media(max-width:639px)_and_(min-height:740px)]:flex-col [@media(max-width:639px)_and_(min-height:740px)]:overflow-hidden!"
    footer-class="flex-wrap items-center justify-between gap-2"
  >
    <div class="app-card-gap flex min-h-0 flex-col text-sm">
      <div class="grid shrink-0 grid-cols-1 gap-3 sm:grid-cols-2">
        <div class="flex flex-col gap-1">
          <label
            for="api-key-name-input"
            class="text-xs font-medium"
          >{{ $t('apiKeysKeyName') }}</label>
          <input
            id="api-key-name-input"
            v-model="name"
            type="text"
            class="input input-sm w-full"
            maxlength="64"
            :placeholder="$t('apiKeysKeyNamePlaceholder')"
          />
        </div>
        <div class="flex flex-col gap-1">
          <label
            for="api-key-preset-select"
            class="text-xs font-medium"
          >{{ $t('apiKeysPresetSectionTitle') }}</label>
          <select
            id="api-key-preset-select"
            :value="groupId"
            class="select select-sm w-full"
            @change="onPresetChange(($event.target as HTMLSelectElement).value)"
          >
            <option
              v-for="g in groups"
              :key="g.id"
              :value="g.id"
            >{{ g.name }} ({{ g.accessMode === 'read_write' ? $t('apiKeysAccessModeReadWrite') : $t('apiKeysAccessModeReadOnly') }})</option>
            <option value="">{{ $t('apiKeysCustomPreset') }}</option>
          </select>
        </div>
      </div>
      <div class="flex min-h-0 flex-col gap-2">
        <ApiKeyPermissionPicker
          :model-value="modules"
          :modules="moduleDefs"
          @update:model-value="onModulesChange"
        />
        <p class="text-base-content/60 shrink-0 text-xs leading-relaxed">
          {{ $t('apiKeysWriteImpliesReadNote') }}
        </p>
      </div>
      <div class="flex shrink-0 flex-col gap-1.5">
        <span class="text-xs font-medium">{{ $t('apiKeysExpiryLabel') }}</span>
        <div
          v-segmented
          role="radiogroup"
          :aria-label="$t('apiKeysExpiryLabel')"
          class="tabs-box tabs tabs-xs w-fit max-w-full flex-nowrap overflow-x-auto"
        >
          <button
            v-for="opt in expiryOptions"
            :key="opt.value"
            type="button"
            role="radio"
            class="tab whitespace-nowrap"
            :class="expiry === opt.value && 'tab-active'"
            :aria-checked="expiry === opt.value"
            :tabindex="expiry === opt.value ? 0 : -1"
            @click="expiry = opt.value"
          >
            {{ opt.label }}
          </button>
        </div>
      </div>
    </div>
    <template #footer>
      <span class="text-base-content/50 mr-auto text-xs">{{ $t(isEdit ? 'apiKeysExpiryEditShortHint' : 'apiKeysFooterRevealHint') }}</span>
      <div class="flex items-center gap-2">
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
          {{ $t(isEdit ? 'save' : 'apiKeysCreateAndGenerate') }}
        </button>
      </div>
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

const cloneModules = (m?: ApiKeyModulePermissions) => JSON.parse(JSON.stringify(m ?? {})) as ApiKeyModulePermissions

watch(open, (v) => {
  if (!v) return
  const k = props.apiKey
  name.value = k?.name ?? ''
  if (k) {
    groupId.value = k.groupId ?? ''
    const g = k.groupId ? props.groups.find((x) => x.id === k.groupId) ?? null : null
    modules.value = k.modules && Object.keys(k.modules).length > 0 ? cloneModules(k.modules) : cloneModules(g?.modules)
    expiry.value = -1
  } else {
    const first = props.groups[0] ?? null
    groupId.value = first?.id ?? ''
    modules.value = cloneModules(first?.modules)
    expiry.value = 0
  }
})

const expiryOptions = computed(() => {
  const opts: { value: number; label: string }[] = []
  if (isEdit.value) opts.push({ value: -1, label: t('apiKeysExpiryKeep') })
  opts.push(
    { value: 30, label: t('apiKeysExpiryDays', { days: 30 }) },
    { value: 90, label: t('apiKeysExpiryDays', { days: 90 }) },
    { value: 365, label: t('apiKeysExpiryDays', { days: 365 }) },
    { value: 0, label: t('apiKeysExpiryNever') },
  )
  return opts
})

const onPresetChange = (value: string) => {
  groupId.value = value
  const g = value ? props.groups.find((x) => x.id === value) : null
  if (g) modules.value = cloneModules(g.modules)
}
const onModulesChange = (next: ApiKeyModulePermissions) => {
  modules.value = next
  // 手动改模块权限即切换为自定义预设
  if (groupId.value) groupId.value = ''
}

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
  if (!isEdit.value) {
    body.expiresInDays = Math.max(0, expiry.value)
  } else if (expiry.value !== -1) {
    body.expiresInDays = expiry.value
  }
  saving.value = true
  try {
    if (props.apiKey) {
      const r = await updateApiKey(props.apiKey.id, body)
      const key = 'api-key-form'
      if (r.revokedStreams > 0) {
        showNotification({ content: t('apiKeysKeyUpdatedWithStreams', { name: r.item.name, count: r.revokedStreams }), raw: true, type: 'alert-success', key })
      } else {
        showNotification({ content: t('apiKeysKeyUpdated', { name: r.item.name }), raw: true, type: 'alert-success', key })
      }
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
