<template>
  <div class="border-base-300/60 flex flex-col gap-3 border-t pt-[var(--app-card-space)]">
    <div class="flex flex-wrap items-center justify-between gap-2">
      <div class="flex items-center gap-2">
        <h3 class="text-sm font-medium">{{ $t('pairedClientsTitle') }}</h3>
        <span v-if="!loading" class="badge badge-sm badge-ghost tabular-nums">{{ visible.length }}</span>
      </div>
      <div v-if="tabs.length > 1" class="max-w-full overflow-x-auto">
        <div role="tablist" class="tabs-box tabs tabs-xs w-max flex-nowrap" :aria-label="$t('pairedClientsFilterAria')">
          <button v-for="tab in tabs" :key="tab.key" type="button" role="tab" class="tab whitespace-nowrap" :class="{ 'tab-active': activeTab === tab.key }" :aria-selected="activeTab === tab.key" @click="activeTab = tab.key">{{ tab.label }}</button>
        </div>
      </div>
    </div>
    <div v-if="loading" class="text-base-content/55 flex items-center gap-2 py-1 text-xs"><span class="loading loading-spinner loading-xs" />{{ $t('pairedClientsLoading') }}</div>
    <p v-else-if="!visible.length" class="text-base-content/50 text-xs">{{ emptyTextValue }}</p>
    <div v-else class="divide-base-content/10 divide-y">
      <div v-for="d in visible" :key="d.id" class="flex items-start gap-2 py-2 first:pt-0 last:pb-0">
        <div class="bg-base-200/70 flex size-8 shrink-0 items-center justify-center rounded-lg" aria-hidden="true"><DevicePhoneMobileIcon class="text-base-content/60 h-4 w-4" /></div>
        <div class="flex min-w-0 flex-1 flex-col gap-0.5">
          <div class="flex min-w-0 flex-wrap items-center gap-x-1.5 gap-y-0.5 text-sm">
            <span class="truncate font-medium">{{ displayName(d) }}</span>
            <span v-if="platformLabel(d.platform)" class="text-base-content/55 truncate text-xs font-normal">{{ platformLabel(d.platform) }}</span>
            <span v-if="d.appVersion" class="badge badge-sm badge-ghost shrink-0 font-normal">{{ 'v' + d.appVersion }}</span>
            <span v-if="viaLabel(d.via)" class="badge badge-sm badge-ghost shrink-0 font-normal">{{ viaLabel(d.via) }}</span>
          </div>
          <div class="text-base-content/50 flex flex-wrap items-center gap-x-1.5 gap-y-0.5 text-xs tabular-nums">
            <template v-for="(line, i) in infoLines(d)" :key="i"><span v-if="i" aria-hidden="true">·</span><span>{{ line }}</span></template>
          </div>
        </div>
        <div class="flex shrink-0 items-center gap-1">
          <button type="button" class="btn btn-ghost btn-square btn-xs" :disabled="busyId === d.id" :aria-label="$t('pairedClientRename')" v-tip.contain="$t('pairedClientRename')" @click="openRename(d)"><PencilSquareIcon class="h-4 w-4" /></button>
          <button type="button" class="btn btn-ghost btn-square btn-xs hover:text-error" :disabled="busyId === d.id" :aria-label="$t('pairedClientRemove')" v-tip.contain="$t('pairedClientRemove')" @click="askRemove(d)"><TrashIcon class="h-4 w-4" /></button>
          <span v-if="busyId === d.id" class="loading loading-spinner loading-xs" />
        </div>
      </div>
    </div>

    <DialogWrapper v-model="renameOpen" :title="$t('pairedClientRenameTitle')" box-class="w-full max-w-sm">
      <div class="flex flex-col gap-1.5 text-sm">
        <label for="paired-client-name-input" class="text-xs font-medium">{{ $t('pairedClientNameLabel') }}</label>
        <input id="paired-client-name-input" v-model="renameDraft" type="text" class="input input-sm w-full" :placeholder="renamePlaceholder" :disabled="renameBusy" autocomplete="off" @keyup.enter="confirmRename" />
        <p class="text-base-content/60 text-xs">{{ renameHint }}</p>
      </div>
      <template #footer><div class="flex justify-end gap-2"><button type="button" class="btn btn-sm" :disabled="renameBusy" @click="renameOpen = false">{{ $t('cancel') }}</button><button type="button" class="btn btn-primary btn-sm" :disabled="renameBusy" @click="confirmRename"><span v-if="renameBusy" class="loading loading-spinner loading-xs" />{{ $t('save') }}</button></div></template>
    </DialogWrapper>

    <DialogWrapper v-model="removeOpen" :title="$t('pairedClientRemoveTitle')" box-class="w-full max-w-sm">
      <p class="text-sm">{{ removeMessage }}</p>
      <template #footer><div class="flex justify-end gap-2"><button type="button" class="btn btn-sm" @click="removeOpen = false">{{ $t('cancel') }}</button><button type="button" class="btn btn-error btn-sm" @click="confirmRemove">{{ $t('confirm') }}</button></div></template>
    </DialogWrapper>
  </div>
</template>

<script setup lang="ts">
import type { OpenboxPairedClient } from '@/api/clientApp'
import DialogWrapper from '@/components/common/DialogWrapper.vue'
import { DevicePhoneMobileIcon, PencilSquareIcon, TrashIcon } from '@heroicons/vue/24/outline'
import dayjs from 'dayjs'
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'

const props = defineProps<{
  mode: 'local' | 'share'
  devices: OpenboxPairedClient[]
  loading: boolean
  busyId?: string
  emptyText?: string
  deleteConfirmKey: string
}>()
const emit = defineEmits<{ rename: [device: OpenboxPairedClient, name: string]; delete: [device: OpenboxPairedClient] }>()
const { t } = useI18n()

const activeTab = ref('all')
const tabs = computed(() => {
  if (props.mode !== 'share') return []
  const seen = new Map<string, string>()
  for (const d of props.devices) {
    if (d.serverId) seen.set(d.serverId, d.serverName || d.serverId)
  }
  if (!seen.size) return []
  return [{ key: 'all', label: t('pairedClientsTabAll') }, ...[...seen].map(([key, label]) => ({ key, label }))]
})
watch(tabs, (list) => {
  if (activeTab.value !== 'all' && !list.some((x) => x.key === activeTab.value)) activeTab.value = 'all'
})
const visible = computed(() =>
  props.mode === 'share' && activeTab.value !== 'all'
    ? props.devices.filter((d) => d.serverId === activeTab.value)
    : props.devices,
)
const emptyTextValue = computed(() =>
  props.emptyText ?? t(props.mode === 'share' ? 'pairedClientsShareEmpty' : 'pairedClientsLocalEmpty'),
)

const platformLabel = (platform?: string) => {
  switch (platform) {
    case 'ios': return 'iOS'
    case 'ipados': return 'iPadOS'
    case 'android': return 'Android'
    case 'macos': return 'macOS'
    case 'windows': return 'Windows'
    case 'linux': return 'Linux'
    default: return platform || ''
  }
}
const viaLabel = (via?: string) =>
  via === 'file' ? t('pairedClientViaFile') : via === 'pair' ? t('pairedClientViaPair') : ''
const autoName = (d: OpenboxPairedClient) =>
  (d.reportedName || '').trim() || (d.deviceModel || '').trim() || (d.lastSyncFrom || '').trim()
const displayName = (d: OpenboxPairedClient) => {
  if (d.customName && (d.name || '').trim()) return d.name.trim()
  if ((d.name || '').trim()) return d.name.trim()
  if (autoName(d)) return autoName(d)
  const suffix = d.id.slice(-4).toUpperCase()
  const p = platformLabel(d.platform)
  return p ? t('pairedClientPlatformFallback', { platform: p, suffix }) : t('pairedClientUnnamedFallback', { suffix })
}
const infoLines = (d: OpenboxPairedClient) => {
  const out: string[] = []
  if (d.lastSyncAt) out.push(t('clientConfigLastSync', { time: dayjs(d.lastSyncAt).format('YYYY-MM-DD HH:mm') }))
  else out.push(t('clientConfigNeverSynced'))
  if (d.lastSyncFrom) out.push(d.lastSyncFrom)
  if (d.createdAt) out.push(t('pairedClientPairedAt', { time: dayjs(d.createdAt).format('YYYY-MM-DD') }))
  return out
}
const autoInfo = (d: OpenboxPairedClient) => {
  const parts: string[] = []
  const auto = autoName(d)
  if (auto) parts.push(auto)
  if (d.deviceModel && d.deviceModel !== auto) parts.push(d.deviceModel)
  const p = platformLabel(d.platform)
  if (p && p !== auto && p !== d.deviceModel) parts.push(p)
  return parts.join(' · ')
}
const renameOpen = ref(false)
const renameDraft = ref('')
const renameTarget = ref<OpenboxPairedClient | null>(null)
const renameBusy = computed(() => !!renameTarget.value && props.busyId === renameTarget.value.id)
const renamePlaceholder = computed(() =>
  renameTarget.value ? autoName(renameTarget.value) || t('pairedClientNamePlaceholder') : t('pairedClientNamePlaceholder'),
)
const renameHint = computed(() => {
  const info = renameTarget.value ? autoInfo(renameTarget.value) : ''
  return info ? t('pairedClientAutoDetectedHint', { info }) : t('pairedClientNameHint')
})
const openRename = (device: OpenboxPairedClient) => {
  renameTarget.value = device
  renameDraft.value = device.customName ? device.name || '' : ''
  renameOpen.value = true
}
const confirmRename = () => {
  const device = renameTarget.value
  if (!device || props.busyId) return
  const name = renameDraft.value.trim()
  renameOpen.value = false
  emit('rename', device, name)
  renameTarget.value = null
}

const removeOpen = ref(false)
const removeTarget = ref<OpenboxPairedClient | null>(null)
const removeMessage = computed(() =>
  removeTarget.value ? t(props.deleteConfirmKey, { name: displayName(removeTarget.value) }) : '',
)
const askRemove = (device: OpenboxPairedClient) => {
  removeTarget.value = device
  removeOpen.value = true
}
const confirmRemove = () => {
  const device = removeTarget.value
  if (!device) return
  removeOpen.value = false
  removeTarget.value = null
  emit('delete', device)
}
</script>
