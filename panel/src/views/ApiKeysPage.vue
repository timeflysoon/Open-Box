<template>
  <div
    class="flex h-full min-h-0 flex-col overflow-y-auto"
    :style="padding"
  >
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
    <div class="flex flex-col app-card-gap app-card-inset app-page-content">
      <div
        v-if="!loading && !passwordAuthEnabled"
        class="alert alert-warning text-sm"
      >
        {{ $t('apiKeysPasswordDisabledHint') }}
      </div>

      <!-- 权限组 -->
      <div class="card">
        <div class="app-card-inset">
          <div class="flex items-start gap-2">
            <button
              type="button"
              class="flex min-w-0 flex-1 items-center gap-2 text-left"
              :aria-expanded="groupsExpanded"
              @click="groupsExpanded = !groupsExpanded"
            >
              <span class="text-base font-semibold">{{ $t('apiKeysGroupsTitle') }}</span>
              <ChevronDownIcon
                class="h-4 w-4 shrink-0 transition-transform"
                :class="groupsExpanded ? 'rotate-180' : ''"
              />
            </button>
            <button
              type="button"
              class="btn btn-ghost btn-xs btn-circle"
              :aria-label="$t('apiKeysHelpTitle')"
              @click="helpOpen = true"
            >
              <InformationCircleIcon class="h-4 w-4" />
            </button>
            <button
              type="button"
              class="btn btn-primary btn-sm btn-circle ml-auto shrink-0"
              :aria-label="$t('apiKeysCreateGroupButton')"
              :disabled="!passwordAuthEnabled || groups.length >= maxGroups"
              v-tip="groups.length >= maxGroups ? $t('apiKeysMaxGroupsReachedTip', { max: maxGroups }) : $t('apiKeysCreateGroupButton')"
              @click="openCreateGroup"
            >
              <PlusIcon class="h-4 w-4" />
            </button>
          </div>
          <p class="mt-1 max-w-3xl text-xs text-base-content/60">
            {{ $t('apiKeysGroupsSubtitle') }}
          </p>

          <div
            v-if="groupsExpanded"
            class="mt-3 flex flex-col gap-2"
          >
            <div
              v-if="groups.length"
              class="grid grid-cols-1 gap-2 md:grid-cols-2"
            >
              <div
                v-for="g in groups"
                :key="g.id"
                class="rounded-box border border-base-content/10 p-3"
              >
                <div class="flex items-start gap-2">
                  <div class="min-w-0 flex-1">
                    <div class="flex flex-wrap items-center gap-1.5">
                      <span class="font-medium break-all">{{ g.name }}</span>
                      <span class="badge badge-ghost badge-sm">
                        {{ g.accessMode === 'read_write' ? $t('apiKeysAccessModeReadWrite') : $t('apiKeysAccessModeReadOnly') }}
                      </span>
                      <span class="text-xs text-base-content/60">
                        {{ $t('apiKeysGroupBoundCount', { count: g.boundKeyCount }) }}
                      </span>
                    </div>
                    <p
                      v-if="g.description"
                      class="mt-1 text-xs text-base-content/60 break-words"
                    >{{ g.description }}</p>
                    <div class="mt-1 text-xs text-base-content/60">
                      {{ $t('apiKeysGroupReadWriteCounts', { read: countRead(g.modules), write: countWrite(g.modules) }) }}
                    </div>
                  </div>
                  <div class="flex shrink-0 items-center gap-1">
                    <button
                      type="button"
                      class="btn btn-ghost btn-xs btn-square"
                      :aria-label="$t('edit')"
                      @click="openEditGroup(g)"
                    >
                      <PencilSquareIcon class="h-4 w-4" />
                    </button>
                    <button
                      type="button"
                      class="btn btn-ghost btn-xs btn-square text-error"
                      :aria-label="$t('delete')"
                      @click="removeGroup(g)"
                    >
                      <TrashIcon class="h-4 w-4" />
                    </button>
                  </div>
                </div>
              </div>
            </div>
            <p
              v-else
              class="py-3 text-center text-xs text-base-content/60"
            >
              {{ $t('apiKeysEmptyGroups') }}
            </p>
          </div>
        </div>
      </div>

      <!-- API Key 列表(上游与权限组卡片同页,不另套 header) -->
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
        class="flex flex-col gap-2"
      >
        <div
          v-for="k in keys"
          :key="k.id"
          class="card border border-base-content/10 bg-base-100 flex flex-col gap-2 p-3 sm:flex-row sm:items-center"
          :class="(!k.enabled || k.expired) && 'opacity-70'"
        >
          <div class="flex min-w-0 flex-1 items-start gap-2.5">
            <KeyIcon class="mt-0.5 h-4 w-4 shrink-0 text-base-content/50" />
            <div class="min-w-0 flex-1">
              <div class="flex flex-wrap items-center gap-1.5">
                <span class="font-medium break-all">{{ k.name }}</span>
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
                  class="badge badge-info badge-sm gap-1"
                >
                  <span class="inline-block h-1.5 w-1.5 rounded-full bg-success" />
                  {{ $t('apiKeysActiveStreamsShort', { count: k.activeStreams }) }}
                </span>
              </div>
              <div class="mt-1 flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-base-content/60">
                <span>{{ k.groupId ? (k.groupName || $t('apiKeysUnknownGroup')) : $t('apiKeysCustomPreset') }}</span>
                <span>·</span>
                <span>{{ k.accessMode === 'read_write' ? $t('apiKeysAccessModeReadWrite') : $t('apiKeysAccessModeReadOnly') }}</span>
                <span>·</span>
                <span>{{ $t('apiKeysGroupReadWriteCounts', { read: countRead(k.modules), write: countWrite(k.modules) }) }}</span>
                <span>·</span>
                <span>{{ k.expiresAt ? $t('apiKeysExpiresOn', { date: formatDate(k.expiresAt) }) : $t('apiKeysExpiryNever') }}</span>
              </div>
              <div class="mt-2 flex flex-wrap items-center gap-x-3 gap-y-1 text-xs">
                <span class="font-mono break-all">
                  <span class="text-base-content/60">{{ $t('apiKeysUrlPrefix') }}</span>{{ apiBaseUrl }}
                </span>
                <button
                  type="button"
                  class="btn btn-ghost btn-xs"
                  :aria-label="$t('apiKeysCopyUrl')"
                  @click="copyText(apiBaseUrl, 'api-keys-copy-url')"
                >
                  <ClipboardDocumentIcon class="h-3.5 w-3.5" />
                  {{ $t('apiKeysCopyUrl') }}
                </button>
              </div>
              <div class="mt-1 flex flex-wrap items-center gap-x-2 gap-y-1 text-xs">
                <span class="text-base-content/60">{{ $t('apiKeysKeyPrefix') }}</span>
                <span class="font-mono break-all">{{ revealed[k.id] || k.keyPrefix }}</span>
                <button
                  type="button"
                  class="btn btn-ghost btn-xs btn-square"
                  :aria-label="revealed[k.id] ? $t('apiKeysHideSecret') : $t('apiKeysShowSecret')"
                  @click="toggleReveal(k)"
                >
                  <EyeSlashIcon v-if="revealed[k.id]" class="h-3.5 w-3.5" />
                  <EyeIcon v-else class="h-3.5 w-3.5" />
                </button>
                <button
                  type="button"
                  class="btn btn-ghost btn-xs btn-square"
                  :aria-label="$t('copy')"
                  @click="copyKey(k)"
                >
                  <DocumentDuplicateIcon class="h-3.5 w-3.5" />
                </button>
              </div>
              <div v-if="k.lastUsedAt" class="mt-1 text-xs text-base-content/60">
                {{ formatDate(k.lastUsedAt) }}<template v-if="k.lastUsedIp"> ({{ k.lastUsedIp }})</template>
              </div>
            </div>
          </div>
          <div class="flex shrink-0 flex-wrap items-center justify-end gap-1">
            <button
              type="button"
              class="btn btn-ghost btn-xs btn-square"
              :aria-label="k.enabled ? $t('apiKeysDisableKey') : $t('apiKeysEnableKey')"
              :disabled="busyKey === k.id"
              v-tip="k.enabled ? $t('apiKeysDisableKey') : $t('apiKeysEnableKey')"
              @click="toggleEnabled(k)"
            >
              <PauseCircleIcon v-if="k.enabled" class="h-4 w-4" />
              <PlayCircleIcon v-else class="h-4 w-4" />
            </button>
            <button
              type="button"
              class="btn btn-ghost btn-xs btn-square"
              :aria-label="$t('apiKeysRotateButton')"
              :disabled="busyKey === k.id"
              v-tip="$t('apiKeysRotateButton')"
              @click="rotateKey(k)"
            >
              <ArrowPathIcon class="h-4 w-4" />
            </button>
            <button
              type="button"
              class="btn btn-ghost btn-xs btn-square"
              :aria-label="$t('edit')"
              v-tip="$t('edit')"
              @click="openEditKey(k)"
            >
              <PencilSquareIcon class="h-4 w-4" />
            </button>
            <button
              type="button"
              class="btn btn-ghost btn-xs btn-square not-disabled:hover:text-error"
              :aria-label="$t('delete')"
              :disabled="busyKey === k.id"
              v-tip="$t('delete')"
              @click="removeKey(k)"
            >
              <TrashIcon class="h-4 w-4" />
            </button>
          </div>
        </div>
      </div>

      <ApiKeyAuditCard
        ref="auditRef"
        :keys="keys"
        :groups="groups"
      />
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
    >
      <p class="text-sm whitespace-pre-wrap">{{ $t('apiKeysHelpBody') }}</p>
    </DialogWrapper>
  </div>
</template>

<script setup lang="ts">
import {
  deleteApiKey,
  deleteApiKeyGroup,
  disableAllApiKeys,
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
import DialogWrapper from '@/components/common/DialogWrapper.vue'
import EmptyState from '@/components/common/EmptyState.vue'
import StatusBadge from '@/components/common/StatusBadge.vue'
import { usePaddingForViews } from '@/composables/paddingViews'
import { confirm } from '@/composables/confirm'
import { showNotification } from '@/helper/notification'
import {
  ArrowPathIcon,
  ChevronDownIcon,
  ClipboardDocumentIcon,
  DocumentDuplicateIcon,
  ExclamationTriangleIcon,
  EyeIcon,
  EyeSlashIcon,
  InformationCircleIcon,
  KeyIcon,
  PauseCircleIcon,
  PencilSquareIcon,
  PlayCircleIcon,
  PlusIcon,
  TrashIcon,
} from '@heroicons/vue/24/outline'
import { useI18n } from 'vue-i18n'
import { computed, onMounted, reactive, ref } from 'vue'

const { padding } = usePaddingForViews({ offsetTop: 0, offsetBottom: 0 })
const { t } = useI18n()

const groups = ref<ApiKeyGroup[]>([])
const keys = ref<ApiKeyItem[]>([])
const moduleDefs = ref<ApiKeyModuleDef[]>([])
const maxGroups = ref(32)
const maxKeys = ref(32)
const passwordAuthEnabled = ref(true)
const loading = ref(true)
const groupsExpanded = ref(false)
const busyKey = ref('')
const revealed = reactive<Record<string, string>>({})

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
const formatDate = (s: string) => {
  const d = new Date(s)
  return Number.isNaN(d.getTime()) ? s : d.toLocaleString()
}
const notifyError = (key: string, err: unknown) => {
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
    notifyError('api-keys-load', err)
  } finally {
    loading.value = false
  }
}

const openCreateGroup = () => {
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
  })
  if (!ok) return
  try {
    await deleteApiKeyGroup(g.id)
    showNotification({ content: t('apiKeysGroupDeleted', { name: g.name }), raw: true, type: 'alert-success', key: 'api-key-group-delete' })
    await load()
    auditRef.value?.refresh?.()
  } catch (err) {
    notifyError('api-key-group-delete', err)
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

const copyText = async (text: string, key: string) => {
  try {
    await navigator.clipboard.writeText(text)
    showNotification({ content: 'copySuccess', type: 'alert-success', key })
  } catch {
    showNotification({ content: 'copyFailed', type: 'alert-error', key })
  }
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
    notifyError('api-keys-reveal', err)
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
    await copyText(secret, 'api-keys-copy')
  } catch (err) {
    notifyError('api-keys-copy', err)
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
    notifyError('api-keys-toggle', err)
  } finally {
    busyKey.value = ''
  }
}

const rotateKey = async (k: ApiKeyItem) => {
  if (busyKey.value) return
  const ok = await confirm({
    title: t('apiKeysRotateConfirmTitle'),
    message: t('apiKeysRotateConfirmBody', { name: k.name }),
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
    notifyError('api-keys-rotate', err)
  } finally {
    busyKey.value = ''
  }
}

const removeKey = async (k: ApiKeyItem) => {
  if (busyKey.value) return
  const ok = await confirm({
    title: t('apiKeysDeleteKeyConfirmTitle'),
    message: t('apiKeysDeleteKeyConfirmBody', { name: k.name }),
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
    notifyError('api-keys-delete', err)
  } finally {
    busyKey.value = ''
  }
}

onMounted(load)

// 保留给紧急停用入口/未来按钮复用
void disableAllApiKeys
</script>
