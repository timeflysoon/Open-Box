<template>
  <div class="border-base-content/10 flex min-h-0 flex-col overflow-hidden rounded-lg border">
    <div class="border-base-content/10 flex shrink-0 flex-wrap items-center justify-between gap-x-4 gap-y-1.5 border-b px-3 py-2">
      <div class="flex flex-wrap items-center gap-x-1.5 gap-y-1">
        <span class="text-xs font-medium whitespace-nowrap tabular-nums">{{ $t('apiKeysReadColumnTitle') }} ({{ readCount }}/{{ modules.length }}) </span>
        <div class="flex items-center app-inline-gap">
          <button
            type="button"
            class="btn btn-ghost btn-xs"
            :disabled="disabled"
            @click="selectAllRead"
          >
            {{ $t('groupSelectAll') }}
          </button>
          <button
            type="button"
            class="btn btn-ghost btn-xs"
            :disabled="disabled"
            @click="invertRead"
          >
            {{ $t('groupInvert') }}
          </button>
          <button
            type="button"
            class="btn btn-ghost btn-xs"
            :disabled="disabled"
            @click="clearAll"
          >
            {{ $t('apiKeysSelectNone') }}
          </button>
        </div>
      </div>
      <div class="flex flex-wrap items-center gap-x-1.5 gap-y-1">
        <span class="text-xs font-medium whitespace-nowrap tabular-nums">{{ $t('apiKeysWriteColumnTitle') }} ({{ writeCount }}/{{ writableCount }}) </span>
        <div class="flex items-center app-inline-gap">
          <button
            type="button"
            class="btn btn-ghost btn-xs"
            :disabled="disabled"
            @click="selectAllWrite"
          >
            {{ $t('groupSelectAll') }}
          </button>
          <button
            type="button"
            class="btn btn-ghost btn-xs"
            :disabled="disabled"
            @click="invertWrite"
          >
            {{ $t('groupInvert') }}
          </button>
          <button
            type="button"
            class="btn btn-ghost btn-xs"
            :disabled="disabled"
            @click="clearWrite"
          >
            {{ $t('apiKeysSelectNone') }}
          </button>
        </div>
      </div>
    </div>
    <div
      role="table"
      :aria-label="`${$t('apiKeysReadColumnTitle')} / ${$t('apiKeysWriteColumnTitle')}`"
      class="flex min-h-0 flex-col"
    >
      <div
        role="rowgroup"
        class="border-base-content/10 shrink-0 border-b"
        style="padding-inline-end: 15px;"
      >
        <div
          role="row"
          class="text-base-content/60 grid grid-cols-[minmax(0,1fr)_2.75rem_2.75rem] items-center text-xs font-medium sm:grid-cols-[minmax(0,1fr)_3.5rem_3.5rem]"
        >
          <div
            role="columnheader"
            class="py-1.5 pl-3 pr-2"
          >
            {{ $t('apiKeysColModule') }}
          </div>
          <div
            role="columnheader"
            class="py-1.5 text-center"
          >
            {{ $t('apiKeysColRead') }}
          </div>
          <div
            role="columnheader"
            class="py-1.5 text-center"
          >
            {{ $t('apiKeysColWrite') }}
          </div>
        </div>
      </div>
      <div class="divide-base-content/10 max-h-80 min-h-0 divide-y overflow-y-auto overscroll-contain [@media(min-width:640px)_and_(max-height:559px)]:min-h-36 [@media(max-width:639px)_and_(max-height:739px)]:min-h-36">
        <div
          v-for="section in sections"
          :key="section.id"
          role="rowgroup"
          :aria-labelledby="`${uid}-section-${section.id}`"
          class="divide-base-content/10 divide-y"
        >
          <div
            role="row"
            class="bg-base-200/80 text-base-content/80 grid grid-cols-[minmax(0,1fr)_2.75rem_2.75rem] items-center text-xs font-medium sm:grid-cols-[minmax(0,1fr)_3.5rem_3.5rem]"
          >
            <div
              :id="`${uid}-section-${section.id}`"
              role="cell"
              aria-colspan="3"
              class="col-span-3 py-1 pl-3 pr-2"
            >
              {{ $t(section.label) }}
            </div>
          </div>
          <div
            v-for="m in section.modules"
            :key="m.id"
            role="row"
            class="grid grid-cols-[minmax(0,1fr)_2.75rem_2.75rem] items-center text-sm sm:grid-cols-[minmax(0,1fr)_3.5rem_3.5rem] hover:bg-base-200/60"
          >
            <div
              role="rowheader"
              class="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-0.5 py-1.5 pl-3 pr-2 sm:flex-nowrap"
            >
              <span class="font-medium sm:shrink-0">{{ $t(`apiKeysModules.${m.id}.name`) }}</span>
              <span
                v-if="!m.supportsWrite"
                class="text-base-content/60 shrink-0 text-xs"
              >{{ $t('apiKeysAccessModeReadOnly') }}</span>
              <span
                v-if="m.sensitive"
                class="system-alert-icon-warning shrink-0 text-xs"
              >{{ $t('apiKeysBadgeSensitive') }}</span>
              <span
                v-if="m.highRisk"
                class="system-alert-icon-error shrink-0 text-xs"
              >{{ $t('apiKeysBadgeHighRisk') }}</span>
              <span
                :id="`${uid}-desc-${m.id}`"
                class="sr-only text-base-content/60 text-xs sm:not-sr-only sm:min-w-0 sm:flex-1 sm:truncate"
              >{{ $t(`apiKeysModules.${m.id}.desc`) }}</span>
            </div>
            <div
              role="cell"
              class="h-full"
            >
              <label class="flex h-full w-full items-center justify-center py-1.5 cursor-pointer">
                <input
                  type="checkbox"
                  class="checkbox checkbox-xs"
                  :checked="hasRead(m.id)"
                  :disabled="disabled"
                  :aria-label="`${$t(`apiKeysModules.${m.id}.name`)} - ${$t('apiKeysColRead')}`"
                  :aria-describedby="`${uid}-desc-${m.id}`"
                  @change="toggleRead(m.id, ($event.target as HTMLInputElement).checked)"
                />
              </label>
            </div>
            <div
              role="cell"
              class="h-full"
            >
              <label
                v-if="m.supportsWrite"
                class="flex h-full w-full items-center justify-center py-1.5 cursor-pointer"
              >
                <input
                  type="checkbox"
                  class="checkbox checkbox-xs"
                  :checked="hasWrite(m.id)"
                  :disabled="disabled"
                  :aria-label="`${$t(`apiKeysModules.${m.id}.name`)} - ${$t('apiKeysColWrite')}`"
                  :aria-describedby="`${uid}-desc-${m.id}`"
                  @change="toggleWrite(m.id, ($event.target as HTMLInputElement).checked)"
                />
              </label>
              <div
                v-else
                class="text-base-content/40 flex h-full w-full items-center justify-center py-1.5 text-xs select-none"
              >
                <span aria-hidden="true">—</span>
                <span class="sr-only">{{ $t('apiKeysAccessModeReadOnly') }}</span>
              </div>
            </div>
          </div>
        </div>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import type { ApiKeyModuleDef, ApiKeyModulePermissions } from '@/api/apiKeys'
import { computed, useId } from 'vue'

const props = withDefaults(
  defineProps<{
    modules: ApiKeyModuleDef[]
    modelValue: ApiKeyModulePermissions
    disabled?: boolean
  }>(),
  { disabled: false },
)
const emit = defineEmits<{ 'update:modelValue': [value: ApiKeyModulePermissions] }>()
const uid = useId()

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
const writableCount = computed(() => props.modules.filter((m) => m.supportsWrite).length)

const perms = (id: string) => props.modelValue?.[id] ?? []
const hasRead = (id: string) => perms(id).includes('read') || perms(id).includes('write')
const hasWrite = (id: string) => perms(id).includes('write')
const readCount = computed(() => props.modules.filter((m) => hasRead(m.id)).length)
const writeCount = computed(() => props.modules.filter((m) => hasWrite(m.id)).length)

const copy = () => JSON.parse(JSON.stringify(props.modelValue ?? {})) as ApiKeyModulePermissions
const update = (next: ApiKeyModulePermissions) => emit('update:modelValue', next)

const toggleRead = (id: string, checked: boolean) => {
  if (props.disabled) return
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
  if (props.disabled) return
  const def = props.modules.find((m) => m.id === id)
  if (checked && !def?.supportsWrite) return
  const next = copy()
  if (checked) next[id] = ['read', 'write']
  else if (hasRead(id)) next[id] = ['read']
  else delete next[id]
  update(next)
}

const selectAllRead = () => {
  if (props.disabled) return
  const next = copy()
  for (const m of props.modules) {
    if (!m.supportsWrite) next[m.id] = ['read']
    else next[m.id] = hasWrite(m.id) ? ['read', 'write'] : ['read']
  }
  update(next)
}
const invertRead = () => {
  if (props.disabled) return
  const next: ApiKeyModulePermissions = {}
  for (const m of props.modules) {
    if (hasRead(m.id)) continue
    next[m.id] = ['read']
  }
  update(next)
}
const clearAll = () => {
  if (props.disabled) return
  update({})
}
const selectAllWrite = () => {
  if (props.disabled) return
  const next = copy()
  for (const m of props.modules) {
    if (m.supportsWrite) next[m.id] = ['read', 'write']
  }
  update(next)
}
const invertWrite = () => {
  if (props.disabled) return
  const next = copy()
  for (const m of props.modules) {
    if (!m.supportsWrite) continue
    if (hasWrite(m.id)) next[m.id] = ['read']
    else next[m.id] = ['read', 'write']
  }
  update(next)
}
const clearWrite = () => {
  if (props.disabled) return
  const next = copy()
  for (const m of props.modules) {
    if (hasWrite(m.id)) next[m.id] = ['read']
  }
  update(next)
}
</script>
