<template>
  <div class="flex flex-col gap-3">
    <div class="flex items-center justify-between gap-2">
      <div class="text-xs text-base-content/60">
        {{ $t('apiKeysWriteImpliesReadNote') }}
      </div>
      <button
        type="button"
        class="btn btn-ghost btn-xs shrink-0"
        @click="clearAll"
      >
        {{ $t('apiKeysSelectNone') }}
      </button>
    </div>
    <div
      v-for="section in sections"
      :key="section.id"
      class="flex flex-col gap-2"
    >
      <div class="text-sm font-semibold">
        {{ $t(section.label) }}
      </div>
      <div class="overflow-hidden rounded-box border border-base-content/10">
        <div
          v-for="m in section.modules"
          :key="m.id"
          class="grid grid-cols-[minmax(0,1fr)_4rem_4rem] items-center gap-2 border-b border-base-content/10 px-3 py-2 last:border-b-0"
          :class="isModuleDisabled(m.id) ? 'opacity-50' : ''"
        >
          <div class="min-w-0">
            <div class="flex flex-wrap items-center gap-1.5">
              <span class="text-sm font-medium">{{ $t(`apiKeysModules.${m.id}.name`) }}</span>
              <span
                v-if="m.sensitive"
                class="badge badge-warning badge-xs"
              >{{ $t('apiKeysBadgeSensitive') }}</span>
              <span
                v-if="m.highRisk"
                class="badge badge-error badge-xs"
              >{{ $t('apiKeysBadgeHighRisk') }}</span>
            </div>
            <div class="mt-0.5 text-xs text-base-content/60 break-words">
              {{ $t(`apiKeysModules.${m.id}.desc`) }}
            </div>
            <div
              v-if="m.id === 'backup' && hasWrite"
              class="mt-1 text-xs text-warning"
            >
              {{ $t('apiKeysBackupWriteStaticNote') }}
            </div>
          </div>
          <label class="flex cursor-pointer items-center justify-center gap-1">
            <input
              type="checkbox"
              class="checkbox checkbox-xs"
              :checked="hasRead(m.id)"
              :disabled="isModuleDisabled(m.id)"
              :aria-label="`${$t(`apiKeysModules.${m.id}.name`)} - ${$t('apiKeysColRead')}`"
              @change="toggleRead(m.id, ($event.target as HTMLInputElement).checked)"
            />
            <span class="text-xs">{{ $t('apiKeysColRead') }}</span>
          </label>
          <label class="flex cursor-pointer items-center justify-center gap-1" :class="!m.supportsWrite && 'cursor-not-allowed'">
            <input
              type="checkbox"
              class="checkbox checkbox-xs"
              :checked="hasWriteFor(m.id)"
              :disabled="!m.supportsWrite || isModuleDisabled(m.id)"
              :aria-label="`${$t(`apiKeysModules.${m.id}.name`)} - ${$t('apiKeysColWrite')}`"
              @change="toggleWrite(m.id, ($event.target as HTMLInputElement).checked)"
            />
            <span class="text-xs">{{ $t('apiKeysColWrite') }}</span>
          </label>
        </div>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import type { ApiKeyModuleDef, ApiKeyModulePermissions } from '@/api/apiKeys'
import { computed } from 'vue'

const props = defineProps<{
  modules: ApiKeyModuleDef[]
  modelValue: ApiKeyModulePermissions
  disabledIds?: string[]
}>()
const emit = defineEmits<{ 'update:modelValue': [value: ApiKeyModulePermissions] }>()

const sections = computed(() => [
  {
    id: 'workspace',
    label: 'apiKeysSectionWorkspace',
    modules: props.modules.filter((m) => m.category === 'workspace'),
  },
  {
    id: 'settings',
    label: 'apiKeysSectionSettings',
    modules: props.modules.filter((m) => m.category !== 'workspace'),
  },
])

const isModuleDisabled = (id: string) => Boolean(props.disabledIds?.includes(id))
const perms = (id: string) => props.modelValue?.[id] ?? []
const hasRead = (id: string) => perms(id).includes('read') || perms(id).includes('write')
const hasWriteFor = (id: string) => perms(id).includes('write')
const hasWrite = computed(() => Object.values(props.modelValue ?? {}).some((ps) => ps.includes('write')))

const update = (next: ApiKeyModulePermissions) => emit('update:modelValue', next)
const copy = () => JSON.parse(JSON.stringify(props.modelValue ?? {})) as ApiKeyModulePermissions

const toggleRead = (id: string, checked: boolean) => {
  if (isModuleDisabled(id)) return
  const next = copy()
  if (checked) {
    const cur = new Set(perms(id))
    cur.add('read')
    next[id] = ['read', ...(cur.has('write') ? ['write'] : [])]
  } else {
    delete next[id]
  }
  update(next)
}
const toggleWrite = (id: string, checked: boolean) => {
  if (isModuleDisabled(id)) return
  const def = props.modules.find((m) => m.id === id)
  if (checked && !def?.supportsWrite) return
  const next = copy()
  if (checked) next[id] = ['read', 'write']
  else if (hasRead(id)) next[id] = ['read']
  else delete next[id]
  update(next)
}
const clearAll = () => update({})
</script>
