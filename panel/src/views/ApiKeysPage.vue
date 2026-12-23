<template>
  <div class="flex h-full min-h-0 flex-col overflow-hidden">
    <Teleport
      defer
      to="#settings-header-actions"
    >
      <button
        type="button"
        class="btn btn-primary btn-sm btn-square"
        :aria-label="$t('apiKeysCreateKeyButton')"
        :disabled="!passwordAuthEnabled || keys.length >= maxKeys"
        v-tip="keys.length >= maxKeys ? $t('apiKeysMaxKeysReachedTip', { max: maxKeys }) : $t('apiKeysCreateKeyButton')"
        @click="openCreateKey"
      >
        <PlusIcon class="h-4 w-4" />
      </button>
    </Teleport>

    <div
      class="min-h-0 flex-1 overflow-x-hidden overflow-y-auto"
      :style="padding"
    >
      <div class="flex flex-col app-page-content app-card-gap">
        <div
          v-if="!loading && !passwordAuthEnabled"
          class="alert alert-warning text-sm"
        >
          {{ $t('apiKeysPasswordDisabledHint') }}
        </div>

        <div class="app-card-gap flex flex-col">
          <CollapseCard
            name="apiKeyGroups"
            :content-scrollable="false"
          >
            <template #title>
              <div class="flex items-center justify-between gap-2">
                <div class="min-w-0 flex-1">
                  <div class="flex items-center gap-1.5">
                    <h2 class="text-base font-semibold">
                      <button
                        type="button"
                        class="focus-visible:outline-primary inline-flex min-w-0 cursor-pointer items-center gap-1 rounded-xs text-left focus-visible:outline-2 focus-visible:outline-offset-2"
                        :aria-expanded="groupsExpanded"
                        @click.stop="groupsExpanded = !groupsExpanded"
                      >
                        <span>{{ $t('apiKeysGroupsTitle') }}</span>
                        <ChevronUpIcon
                          v-if="groupsExpanded"
                          class="h-4 w-4 shrink-0"
                        />
                        <ChevronDownIcon
                          v-else
                          class="h-4 w-4 shrink-0"
                        />
                        <span class="text-base-content/50 ml-0.5 text-xs font-normal tabular-nums">{{ groups.length }}</span>
                      </button>
                    </h2>
                    <button
                      type="button"
                      class="app-compact-action btn btn-ghost btn-circle btn-xs shrink-0"
                      aria-haspopup="dialog"
                      :aria-label="$t('apiKeysHelpTitle')"
                      @click.stop="helpOpen = true"
                    >
                      <InformationCircleIcon />
                    </button>
                  </div>
                  <p class="text-base-content/60 mt-1 text-xs">
                    {{ $t('apiKeysGroupsSubtitle') }}
                  </p>
                </div>
                <span class="inline-flex shrink-0">
                  <button
                    type="button"
                    class="btn btn-primary btn-sm btn-square"
                    :aria-label="$t('apiKeysCreateGroupButton')"
                    :disabled="!passwordAuthEnabled || groups.length >= maxGroups"
                    v-tip="groups.length >= maxGroups ? $t('apiKeysMaxGroupsReachedTip', { max: maxGroups }) : $t('apiKeysCreateGroupButton')"
                    @click.stop="openCreateGroup"
                  >
                    <PlusIcon class="h-4 w-4" />
                  </button>
                </span>
              </div>
            </template>

            <template #content>
            <div
              v-if="groups.length"
              class="divide-base-content/10 divide-y"
            >
              <div
                v-for="g in groups"
                :key="g.id"
                class="flex items-start gap-2.5 py-2.5 first:pt-0 last:pb-0 sm:items-center"
              >
                <ShieldCheckIcon class="text-base-content/50 mt-0.5 h-4 w-4 shrink-0 sm:mt-0" />
                <div class="flex min-w-0 flex-1 flex-col gap-0.5">
                  <div class="flex flex-wrap items-center gap-x-2 gap-y-0.5">
                    <span class="min-w-0 truncate text-sm font-medium">{{ g.name }}</span>
                    <span class="text-base-content/50 inline-flex items-center gap-1 text-xs tabular-nums">
                      <span>{{ g.accessMode === 'read_write' ? $t('apiKeysAccessModeReadWrite') : $t('apiKeysAccessModeReadOnly') }} · {{ $t('apiKeysGroupBoundCount', { count: g.boundKeyCount }) }} · {{ $t('apiKeysGroupReadWriteCounts', { read: countRead(g.modules), write: countWrite(g.modules) }) }}</span>
                    </span>
                  </div>
                  <p
                    v-if="g.description"
                    class="text-base-content/60 text-xs leading-relaxed"
                  >
                    {{ g.description }}
                  </p>
                </div>
                <div class="flex shrink-0 items-center app-inline-gap">
                  <button
                    type="button"
                    class="btn btn-ghost btn-xs btn-square"
                    :aria-label="`${g.name}: ${$t('edit')}`"
                    @click.stop="openEditGroup(g)"
                  >
                    <PencilSquareIcon class="h-4 w-4" />
                  </button>
                  <span class="inline-flex">
                    <button
                      type="button"
                      class="btn btn-ghost btn-xs btn-square not-disabled:hover:text-error"
                      :disabled="g.boundKeyCount > 0"
                      :aria-label="`${g.name}: ${$t('delete')}`"
                      @click.stop="removeGroup(g)"
                    >
                      <TrashIcon class="h-4 w-4" />
                    </button>
                  </span>
                </div>
              </div>
            </div>
            <p
              v-else
              class="text-base-content/60 py-2 text-center text-xs"
            >
              {{ $t('apiKeysEmptyGroups') }}
            </p>
            </template>
          </CollapseCard>

          <div
            v-if="loading"
            class="flex justify-center py-12"
          >
            <span class="loading loading-spinner loading-md" />
          </div>
          <EmptyState
            v-else-if="!keys.length"
            :icon="KeyIcon"
            :text="$t('apiKeysEmptyKeys')"
            :action="passwordAuthEnabled ? $t('apiKeysCreateKeyButton') : undefined"
            @action="openCreateKey"
          />
          <div
            v-else
            class="app-card-gap flex flex-col"
          >
            <div
              v-for="k in keys"
              :key="k.id"
              class="card bg-base-100 border-base-content/10 flex flex-col gap-2 border p-3 sm:flex-row sm:items-center"
              :class="(!k.enabled || k.expired) && 'card-inactive'"
            >
              <div class="flex min-w-0 flex-1 items-center gap-2">
                <KeyIcon class="text-base-content/50 h-4 w-4 shrink-0" />
                <div class="min-w-0 flex-1">
                  <div class="flex flex-wrap items-center gap-x-2 gap-y-1">
                    <span class="item-title max-w-full truncate text-base font-medium">{{ k.name }}</span>
                    <span class="badge badge-outline badge-sm max-w-full min-w-0 shrink-0">
                      <span class="truncate">{{ k.groupId ? (k.groupName || $t('apiKeysUnknownGroup')) : $t('apiKeysCustomPreset') }} · {{ k.accessMode === 'read_write' ? $t('apiKeysAccessModeReadWrite') : $t('apiKeysAccessModeReadOnly') }}</span>
                    </span>
                    <span
                      v-if="isElevated(k.modules)"
                      class="text-warning"
                      role="img"
                      :aria-label="$t('apiKeysElevatedRiskTip')"
                      v-tip="$t('apiKeysElevatedRiskTip')"
                    >
                      <ExclamationTriangleIcon class="h-3.5 w-3.5" />
                    </span>
                    <StatusBadge
                      v-if="!k.enabled"
                      :on="false"
                      on-text=""
                      :off-text="$t('apiKeysStatusDisabled')"
                    />
                    <StatusBadge
                      v-else-if="k.expired"
                      :on="false"
                      on-text=""
                      :off-text="$t('apiKeysStatusExpired')"
                    />
                    <span
                      v-if="k.activeStreams > 0"
                      class="badge badge-info badge-soft badge-sm whitespace-nowrap"
                    >
                      <span
                        class="bg-success inline-block h-1.5 w-1.5 rounded-full"
                        aria-hidden="true"
                      />
                      {{ $t('apiKeysActiveStreamsShort', { count: k.activeStreams }) }}
                    </span>
                    <span class="text-base-content/60 text-xs tabular-nums">{{ expiryText(k) }} · {{ $t('apiKeysGroupReadWriteCounts', { read: countRead(k.modules), write: countWrite(k.modules) }) }}</span>
                  </div>
                  <div class="mt-1 flex flex-wrap items-center gap-x-3 gap-y-1 text-xs leading-5">
                    <div class="inline-flex max-w-full min-w-0 items-center">
                      <span class="text-base-content/60 shrink-0 whitespace-pre select-none">{{ $t('apiKeysUrlPrefix') }}</span>
                      <span class="text-base-content/75 max-w-full truncate font-mono select-all">{{ apiBaseUrl }}</span>
                      <button
                        type="button"
                        class="text-base-content/55 hover:text-base-content ml-1 inline-flex h-5 w-5 shrink-0 cursor-pointer items-center justify-center rounded-xs transition-colors"
                        :aria-label="`${k.name}: ${$t('apiKeysCopyUrl')}`"
                        @click="copyUrl(k)"
                      >
                        <CheckIcon
                          v-if="copiedUrl === k.id"
                          class="text-success h-3.5 w-3.5"
                        />
                        <ClipboardDocumentIcon
                          v-else
                          class="h-3.5 w-3.5"
                        />
                      </button>
                    </div>
                    <div class="flex min-w-[min(100%,18rem)] flex-1 items-center">
                      <span class="text-base-content/60 shrink-0 whitespace-pre select-none">{{ $t('apiKeysKeyPrefix') }}</span>
                      <span
                        aria-hidden="true"
                        class="text-base-content/70 block h-5 min-w-0 flex-1 truncate font-mono text-xs leading-5 select-none"
                      >{{ revealed[k.id] || maskedKey(k) }}</span>
                      <span class="sr-only">{{ k.keyPrefix }}</span>
                    </div>
                  </div>
                </div>
              </div>
              <div class="flex shrink-0 items-center justify-end gap-1">
                <button
                  type="button"
                  role="switch"
                  :aria-checked="k.enabled"
                  class="btn btn-ghost btn-square btn-sm"
                  :class="k.enabled && 'text-success'"
                  :aria-label="`${k.name}: ${$t('apiKeysEnableKey')}`"
                  :disabled="busyKey === k.id"
                  @click="toggleEnabled(k)"
                >
                  <PowerIcon class="h-4 w-4" />
                </button>
                <button
                  type="button"
                  class="btn btn-ghost btn-square btn-sm"
                  :aria-label="`${k.name}: ${$t('apiKeysShowSecret')}`"
                  :aria-pressed="!!revealed[k.id]"
                  @click="toggleReveal(k)"
                >
                  <EyeSlashIcon
                    v-if="revealed[k.id]"
                    class="h-4 w-4"
                  />
                  <EyeIcon
                    v-else
                    class="h-4 w-4"
                  />
                </button>
                <button
                  type="button"
                  class="btn btn-ghost btn-square btn-sm"
                  :aria-label="`${k.name}: ${$t('copy')}`"
                  @click="copyKey(k)"
                >
                  <CheckIcon
                    v-if="copiedKey === k.id"
                    class="text-success h-4 w-4"
                  />
                  <ClipboardDocumentIcon
                    v-else
                    class="h-4 w-4"
                  />
                </button>
                <button
                  type="button"
                  class="btn btn-ghost btn-square btn-sm"
                  :aria-label="`${k.name}: ${$t('edit')}`"
                  @click="openEditKey(k)"
                >
                  <PencilSquareIcon class="h-4 w-4" />
                </button>
                <button
                  type="button"
                  class="btn btn-ghost btn-square btn-sm"
                  :aria-label="`${k.name}: ${$t('apiKeysRotateButton')}`"
                  :disabled="busyKey === k.id"
                  @click="rotateKey(k)"
                >
                  <ArrowPathIcon class="h-4 w-4" />
                </button>
                <button
                  type="button"
                  class="btn btn-ghost btn-square btn-sm not-disabled:hover:text-error"
                  :aria-label="`${k.name}: ${$t('delete')}`"
                  :disabled="busyKey === k.id"
                  @click="removeKey(k)"
                >
                  <TrashIcon class="h-4 w-4" />
                </button>
              </div>
            </div>
          </div>
        </div>

        <ApiKeyAuditCard
          ref="auditRef"
          :keys="keys"
          :groups="groups"
        />
      </div>
    </div>

    <ApiKeyGroupDialog
      v-model="groupDialogOpen"
      :group="editingGroup"
      :module-defs="moduleDefs"
      @saved="onGroupSaved"
    />
    <ApiKeyFormDialog
      v-model="keyDialogOpen"
      :api-key="editingKey"
      :groups="groups"
      :module-defs="moduleDefs"
      @saved="onKeySaved"
    />
    <ApiKeySecretDialog
      v-model="secretDialogOpen"
      :secret="secretValue"
      :title-key="secretTitleKey"
    />
    <DialogWrapper
      v-model="helpOpen"
      :title="$t('apiKeysHelpTitle')"
      box-class="w-full max-w-lg"
    >
      <p class="text-base-content/80 text-sm leading-relaxed whitespace-pre-line">
        {{ $t('apiKeysHelpBody') }}
      </p>
      <template #footer>
        <button
          type="button"
          class="btn btn-sm"
          @click="helpOpen = false"
        >
          {{ $t('close') }}
        </button>
      </template>
    </DialogWrapper>
  </div>
</template>

<script setup lang="ts">
import {
  deleteApiKey,
  deleteApiKeyGroup,
  fetchApiKeyGroups,
  fetchApiKeys,
  revealApiKey,
  rotateApiKey,
  updateApiKey,
  type ApiKeyGroup,
  type ApiKeyItem,
  type ApiKeyModuleDef,
  type ApiKeyModulePermissions,
} from '@/api/apiKeys'
import ApiKeyAuditCard from '@/components/apikeys/ApiKeyAuditCard.vue'
import ApiKeyFormDialog from '@/components/apikeys/ApiKeyFormDialog.vue'
import ApiKeyGroupDialog from '@/components/apikeys/ApiKeyGroupDialog.vue'
import ApiKeySecretDialog from '@/components/apikeys/ApiKeySecretDialog.vue'
import CollapseCard from '@/components/common/CollapseCard.vue'
import DialogWrapper from '@/components/common/DialogWrapper.vue'
import EmptyState from '@/components/common/EmptyState.vue'
import StatusBadge from '@/components/common/StatusBadge.vue'
import { usePaddingForViews } from '@/composables/paddingViews'
import { confirm } from '@/composables/confirm'
import { showNotification } from '@/helper/notification'
import { collapseGroupMap } from '@/store/settings'
import {
  ArrowPathIcon,
  CheckIcon,
  ChevronDownIcon,
  ChevronUpIcon,
  ClipboardDocumentIcon,
  ExclamationTriangleIcon,
  EyeIcon,
  EyeSlashIcon,
  InformationCircleIcon,
  KeyIcon,
  PencilSquareIcon,
  PlusIcon,
  PowerIcon,
  ShieldCheckIcon,
  TrashIcon,
} from '@heroicons/vue/24/outline'
import { useI18n } from 'vue-i18n'
import { computed, onBeforeUnmount, onMounted, reactive, ref } from 'vue'

const { padding } = usePaddingForViews({ offsetTop: 0, offsetBottom: 0 })
const { t } = useI18n()

const GROUPS_COLLAPSE_KEY = 'apiKeyGroups'
const groups = ref<ApiKeyGroup[]>([])
const keys = ref<ApiKeyItem[]>([])
const moduleDefs = ref<ApiKeyModuleDef[]>([])
const maxGroups = ref(32)
const maxKeys = ref(32)
const passwordAuthEnabled = ref(true)
const loading = ref(true)
const busyKey = ref('')
const revealed = reactive<Record<string, string>>({})
const copiedUrl = ref('')
const copiedKey = ref('')
let copiedTimer: ReturnType<typeof setTimeout> | undefined

const groupsExpanded = computed({
  get: () => Boolean(collapseGroupMap.value[GROUPS_COLLAPSE_KEY]),
  set: (value: boolean) => {
    collapseGroupMap.value[GROUPS_COLLAPSE_KEY] = value
  },
})

const groupDialogOpen = ref(false)
const editingGroup = ref<ApiKeyGroup | null>(null)
const keyDialogOpen = ref(false)
const editingKey = ref<ApiKeyItem | null>(null)
const secretDialogOpen = ref(false)
const secretValue = ref('')
const secretTitleKey = ref('apiKeysCreatedResultTitle')
const helpOpen = ref(false)
const auditRef = ref<InstanceType<typeof ApiKeyAuditCard> | null>(null)

const apiBaseUrl = computed(() => `${window.location.origin}/api`)

const countRead = (mods: ApiKeyModulePermissions) =>
  Object.values(mods ?? {}).filter((ps) => ps.includes('read') || ps.includes('write')).length
const countWrite = (mods: ApiKeyModulePermissions) =>
  Object.values(mods ?? {}).filter((ps) => ps.includes('write')).length
const isElevated = (mods: ApiKeyModulePermissions) =>
  Object.keys(mods ?? {}).some((id) => {
    const def = moduleDefs.value.find((m) => m.id === id)
    return Boolean(def && (def.sensitive || def.highRisk))
  })
const pad = (n: number) => String(n).padStart(2, '0')
const expiryText = (k: ApiKeyItem) => {
  if (!k.expiresAt) return t('apiKeysExpiryNever')
  const d = new Date(k.expiresAt)
  if (Number.isNaN(d.getTime())) return k.expiresAt
  return t('apiKeysExpiresOn', { date: `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}` })
}
// 列表里把 keyPrefix 的 8 个圆点换成和完整密钥等长的 35 个圆点
const maskedKey = (k: ApiKeyItem) => {
  const m = /^(.{8})•+(.{4})$/.exec(k.keyPrefix || '')
  return m ? `${m[1]}${'•'.repeat(35)}${m[2]}` : (k.keyPrefix || '')
}
const notifyApiError = (key: string, err: unknown) => {
  const code = (err as { code?: string } | null)?.code
  if (code === 'SEAL_KEY_MISSING' || code === 'SEAL_KEY_MISMATCH') {
    showNotification({ content: 'apiKeysSealUnavailableRotateHint', type: 'alert-warning', key })
    return
  }
  const msg = err instanceof Error ? err.message : String(err)
  showNotification({ content: msg || t('apiKeysOperationFailed'), raw: true, type: 'alert-error', key })
}

const load = async () => {
  try {
    const [g, k] = await Promise.all([fetchApiKeyGroups(), fetchApiKeys()])
    groups.value = g.list ?? []
    moduleDefs.value = g.modules ?? []
    maxGroups.value = g.maxGroups ?? 32
    passwordAuthEnabled.value = g.passwordAuthEnabled !== false
    keys.value = k.list ?? []
    maxKeys.value = k.maxKeys ?? 32
    passwordAuthEnabled.value = k.passwordAuthEnabled !== false && passwordAuthEnabled.value
  } catch (err) {
    notifyApiError('api-keys-load', err)
  } finally {
    loading.value = false
  }
}

const openCreateGroup = () => {
  if (!passwordAuthEnabled.value) return
  editingGroup.value = null
  groupDialogOpen.value = true
}
const openEditGroup = (g: ApiKeyGroup) => {
  editingGroup.value = g
  groupDialogOpen.value = true
}
const onGroupSaved = async () => {
  await load()
  auditRef.value?.refresh?.()
}
const removeGroup = async (g: ApiKeyGroup) => {
  if (g.boundKeyCount > 0) {
    showNotification({ content: 'apiKeysGroupDeleteBoundTip', type: 'alert-error', key: 'api-key-group-delete' })
    return
  }
  const ok = await confirm({
    title: t('apiKeysDeleteGroupConfirmTitle'),
    message: t('apiKeysDeleteGroupConfirmBody', { name: g.name }),
    confirmText: t('delete'),
    confirmClass: 'btn-error',
    boxClass: 'w-full max-w-md',
  })
  if (!ok) return
  try {
    await deleteApiKeyGroup(g.id)
    showNotification({ content: t('apiKeysGroupDeleted', { name: g.name }), raw: true, type: 'alert-success', key: 'api-key-group-delete' })
    await load()
    auditRef.value?.refresh?.()
  } catch (err) {
    notifyApiError('api-key-group-delete', err)
  }
}

const openCreateKey = () => {
  if (!passwordAuthEnabled.value) return
  editingKey.value = null
  keyDialogOpen.value = true
}
const openEditKey = (k: ApiKeyItem) => {
  editingKey.value = k
  keyDialogOpen.value = true
}
const onKeySaved = async (payload: { item: ApiKeyItem; secret: string }) => {
  if (payload.secret) {
    secretValue.value = payload.secret
    secretTitleKey.value = 'apiKeysCreatedResultTitle'
    secretDialogOpen.value = true
    showNotification({ content: t('apiKeysKeyCreated', { name: payload.item.name }), raw: true, type: 'alert-success', key: 'api-key-form' })
  }
  await load()
  auditRef.value?.refresh?.()
}

const flashCopied = (which: 'url' | 'key', id: string) => {
  if (which === 'url') copiedUrl.value = id
  else copiedKey.value = id
  if (copiedTimer) clearTimeout(copiedTimer)
  copiedTimer = setTimeout(() => {
    copiedUrl.value = ''
    copiedKey.value = ''
  }, 1600)
}
const copyText = async (text: string, key: string) => {
  try {
    await navigator.clipboard.writeText(text)
    showNotification({ content: 'copySuccess', type: 'alert-success', key })
    return true
  } catch {
    showNotification({ content: 'copyFailed', type: 'alert-error', key })
    return false
  }
}
const copyUrl = async (k: ApiKeyItem) => {
  if (await copyText(apiBaseUrl.value, 'api-keys-copy-url')) flashCopied('url', k.id)
}

const toggleReveal = async (k: ApiKeyItem) => {
  if (revealed[k.id]) {
    delete revealed[k.id]
    return
  }
  try {
    const r = await revealApiKey(k.id)
    revealed[k.id] = r.secret
    auditRef.value?.refresh?.()
  } catch (err) {
    notifyApiError('api-keys-reveal', err)
  }
}
const copyKey = async (k: ApiKeyItem) => {
  try {
    let secret = revealed[k.id]
    if (!secret) {
      const r = await revealApiKey(k.id)
      secret = r.secret
      revealed[k.id] = secret
      auditRef.value?.refresh?.()
    }
    if (await copyText(secret, 'api-keys-copy')) flashCopied('key', k.id)
  } catch (err) {
    notifyApiError('api-keys-copy', err)
  }
}

const toggleEnabled = async (k: ApiKeyItem) => {
  if (busyKey.value) return
  busyKey.value = k.id
  try {
    const r = await updateApiKey(k.id, { enabled: !k.enabled })
    if (!r.item.enabled) delete revealed[k.id]
    const key = 'api-keys-toggle'
    if (r.item.enabled) {
      showNotification({ content: t('apiKeysEnabledSuccess', { name: r.item.name }), raw: true, type: 'alert-success', key })
    } else if (r.revokedStreams > 0) {
      showNotification({ content: t('apiKeysDisabledWithStreams', { name: r.item.name, count: r.revokedStreams }), raw: true, type: 'alert-success', key })
    } else {
      showNotification({ content: t('apiKeysDisabledSuccess', { name: r.item.name }), raw: true, type: 'alert-success', key })
    }
    await load()
    auditRef.value?.refresh?.()
  } catch (err) {
    notifyApiError('api-keys-toggle', err)
  } finally {
    busyKey.value = ''
  }
}

const rotateKey = async (k: ApiKeyItem) => {
  if (busyKey.value) return
  const ok = await confirm({
    title: t('apiKeysRotateConfirmTitle'),
    message: t('apiKeysRotateConfirmBody', { name: k.name }),
    confirmText: t('apiKeysRotateButton'),
    confirmClass: 'btn-warning',
    boxClass: 'w-full max-w-md',
  })
  if (!ok) return
  busyKey.value = k.id
  try {
    const r = await rotateApiKey(k.id)
    delete revealed[k.id]
    secretValue.value = r.secret
    secretTitleKey.value = 'apiKeysRotatedResultTitle'
    secretDialogOpen.value = true
    showNotification({
      content: r.revokedStreams > 0
        ? t('apiKeysKeyRotatedWithStreams', { name: r.item.name, count: r.revokedStreams })
        : t('apiKeysKeyRotated', { name: r.item.name }),
      raw: true,
      type: 'alert-success',
      key: 'api-keys-rotate',
    })
    await load()
    auditRef.value?.refresh?.()
  } catch (err) {
    notifyApiError('api-keys-rotate', err)
  } finally {
    busyKey.value = ''
  }
}

const removeKey = async (k: ApiKeyItem) => {
  if (busyKey.value) return
  const ok = await confirm({
    title: t('apiKeysDeleteKeyConfirmTitle'),
    message: t('apiKeysDeleteKeyConfirmBody', { name: k.name }),
    confirmText: t('delete'),
    confirmClass: 'btn-error',
    boxClass: 'w-full max-w-md',
  })
  if (!ok) return
  busyKey.value = k.id
  try {
    const r = await deleteApiKey(k.id)
    delete revealed[k.id]
    showNotification({
      content: r.revokedStreams > 0
        ? t('apiKeysKeyDeletedWithStreams', { name: k.name, count: r.revokedStreams })
        : t('apiKeysKeyDeleted', { name: k.name }),
      raw: true,
      type: 'alert-success',
      key: 'api-keys-delete',
    })
    await load()
    auditRef.value?.refresh?.()
  } catch (err) {
    notifyApiError('api-keys-delete', err)
  } finally {
    busyKey.value = ''
  }
}

onMounted(load)
onBeforeUnmount(() => {
  if (copiedTimer) clearTimeout(copiedTimer)
})
</script>
