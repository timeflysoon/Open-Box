<template>
  <div class="card">
    <div class="flex flex-col gap-3 app-card-inset">
      <div class="flex flex-wrap items-center gap-2">
        <span class="text-base font-semibold">{{ $t('apiKeysAuditButton') }}</span>
        <div
          class="tabs tabs-box tabs-xs"
          role="tablist"
          :aria-label="$t('apiKeysAuditSourceLabel')"
        >
          <button
            type="button"
            role="tab"
            class="tab whitespace-nowrap"
            :class="source === 'persistent' && 'tab-active'"
            :aria-selected="source === 'persistent'"
            @click="source = 'persistent'"
          >
            {{ $t('apiKeysAuditTabPersistent') }}
          </button>
          <button
            type="button"
            role="tab"
            class="tab whitespace-nowrap"
            :class="source === 'rejections' && 'tab-active'"
            :aria-selected="source === 'rejections'"
            @click="source = 'rejections'"
          >
            {{ $t('apiKeysAuditTabRejections') }}
          </button>
        </div>
        <div class="ml-auto flex flex-wrap items-center gap-2">
          <input
            v-model="search"
            type="search"
            class="input input-xs w-52"
            :placeholder="$t('apiKeysAuditSearchPlaceholder')"
            :aria-label="$t('apiKeysAuditSearchPlaceholder')"
          />
          <template v-if="source === 'persistent'">
            <select
              v-model="keyFilter"
              class="select select-xs w-32"
              :aria-label="$t('apiKeysAuditFilterKey')"
            >
              <option value="">{{ $t('apiKeysAuditAllKeys') }}</option>
              <option
                v-for="k in keys"
                :key="k.id"
                :value="k.id"
              >
                {{ k.name }}
              </option>
            </select>
            <select
              v-model="groupFilter"
              class="select select-xs w-32"
              :aria-label="$t('apiKeysAuditFilterGroup')"
            >
              <option value="">{{ $t('apiKeysAuditAllGroups') }}</option>
              <option
                v-for="g in groups"
                :key="g.id"
                :value="g.id"
              >
                {{ g.name }}
              </option>
            </select>
            <select
              v-model="eventFilter"
              class="select select-xs w-36"
              :aria-label="$t('apiKeysAuditFilterEvent')"
            >
              <option value="">{{ $t('apiKeysAuditAllEvents') }}</option>
              <option
                v-for="ev in auditEvents"
                :key="ev"
                :value="ev"
              >
                {{ $t(`apiKeysAuditEvents.${ev}`) }}
              </option>
            </select>
          </template>
          <button
            type="button"
            class="btn btn-ghost btn-xs btn-square"
            :aria-label="$t('refresh')"
            :disabled="loading"
            @click="load"
          >
            <ArrowPathIcon
              class="h-4 w-4"
              :class="loading && 'animate-spin'"
            />
          </button>
        </div>
      </div>
      <p class="text-xs text-base-content/60">
        {{ $t('apiKeysAuditFooterNote') }}
      </p>

      <div
        v-if="source === 'persistent'"
        class="overflow-x-auto rounded-box border border-base-content/10"
      >
        <table class="table table-sm">
          <thead>
            <tr>
              <th>{{ $t('apiKeysAuditColTime') }}</th>
              <th>{{ $t('apiKeysAuditColEvent') }}</th>
              <th>{{ $t('apiKeysAuditColActor') }}</th>
              <th>{{ $t('apiKeysAuditColTarget') }}</th>
              <th>{{ $t('apiKeysAuditColIp') }}</th>
            </tr>
          </thead>
          <tbody>
            <tr
              v-for="e in items"
              :key="e.id"
            >
              <td class="whitespace-nowrap text-xs">{{ formatTime(e.at) }}</td>
              <td class="whitespace-nowrap">
                <span class="badge badge-ghost badge-sm">{{ $t(`apiKeysAuditEvents.${e.event}`) }}</span>
              </td>
              <td class="text-xs">
                <span>{{ e.keyName || $t('apiKeysAuditActorAdmin') }}</span>
                <span
                  v-if="e.groupName"
                  class="text-base-content/60"
                > · {{ e.groupName }}</span>
              </td>
              <td class="text-xs">
                <div
                  v-if="e.method || e.path"
                  class="font-mono break-all"
                >
                  <span v-if="e.status && e.status >= 400" class="text-error">{{ e.status }} </span>
                  {{ [e.method, e.path].filter(Boolean).join(' ') }}
                </div>
                <div
                  v-if="auditDetail(e)"
                  class="text-base-content/60 break-all"
                >
                  {{ auditDetail(e) }}
                </div>
                <span v-if="!e.method && !e.path && !auditDetail(e)" class="text-base-content/40">—</span>
              </td>
              <td class="text-xs">{{ e.clientIp || '—' }}</td>
            </tr>
            <tr v-if="!items.length">
              <td
                colspan="5"
                class="text-center text-xs text-base-content/60"
              >
                {{ loading ? $t('loading') : $t('apiKeysAuditEmpty') }}
              </td>
            </tr>
          </tbody>
        </table>
      </div>

      <div
        v-else
        class="overflow-x-auto rounded-box border border-base-content/10"
      >
        <table class="table table-sm">
          <thead>
            <tr>
              <th>{{ $t('apiKeysAuditColIp') }}</th>
              <th>{{ $t('apiKeysRejectionsColCode') }}</th>
              <th>{{ $t('apiKeysRejectionsColCount') }}</th>
              <th>{{ $t('apiKeysRejectionsColSamplePath') }}</th>
              <th>{{ $t('apiKeysRejectionsColLastAt') }}</th>
            </tr>
          </thead>
          <tbody>
            <tr
              v-for="r in rejections"
              :key="r.clientIp + r.code"
            >
              <td class="text-xs">{{ r.clientIp }}</td>
              <td class="text-xs">
                <span class="badge badge-ghost badge-sm">{{ r.code }}</span>
              </td>
              <td class="text-xs tabular-nums">{{ r.count }}</td>
              <td class="font-mono text-xs break-all">{{ r.samplePath || '—' }}</td>
              <td class="whitespace-nowrap text-xs">{{ formatTime(r.lastAt) }}</td>
            </tr>
            <tr v-if="!rejections.length">
              <td
                colspan="5"
                class="text-center text-xs text-base-content/60"
              >
                {{ loading ? $t('loading') : $t('apiKeysRejectionsEmpty') }}
              </td>
            </tr>
          </tbody>
        </table>
      </div>

      <div
        v-if="source === 'persistent'"
        class="flex justify-end"
      >
        <AppPagination
          v-model:page="page"
          v-model:page-size="pageSize"
          :total="total"
          :disabled="loading"
          :page-sizes="[10, 20, 50, 100]"
          @change="load"
        />
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { fetchApiKeyAudit, type ApiKeyAuditEntry, type ApiKeyGroup, type ApiKeyItem, type ApiKeyRejection } from '@/api/apiKeys'
import AppPagination from '@/components/common/AppPagination.vue'
import { showNotification } from '@/helper/notification'
import { ArrowPathIcon } from '@heroicons/vue/24/outline'
import { useI18n } from 'vue-i18n'
import { onBeforeUnmount, onMounted, ref, watch } from 'vue'

const props = defineProps<{ keys: ApiKeyItem[]; groups: ApiKeyGroup[] }>()
const { t } = useI18n()

const source = ref<'persistent' | 'rejections'>('persistent')
const search = ref('')
const keyFilter = ref('')
const groupFilter = ref('')
const eventFilter = ref('')
const page = ref(1)
const pageSize = ref(10)
const total = ref(0)
const items = ref<ApiKeyAuditEntry[]>([])
const rejections = ref<ApiKeyRejection[]>([])
const loading = ref(false)
let controller: AbortController | null = null
let timer: ReturnType<typeof setTimeout> | null = null

const auditEvents = [
  'group_created', 'group_updated', 'group_deleted', 'key_created', 'key_updated', 'key_revealed',
  'server_secret_revealed', 'key_rotated', 'key_deleted', 'key_disable_all', 'api_write', 'api_denied',
]

const formatTime = (s?: string) => {
  if (!s) return '—'
  const d = new Date(s)
  return Number.isNaN(d.getTime()) ? s : d.toLocaleString()
}
const auditDetail = (e: ApiKeyAuditEntry) => {
  const parts: string[] = []
  if (e.fields?.length) parts.push(`${t('apiKeysAuditFieldsPrefix')}: ${e.fields.join(', ')}`)
  if (e.detail) parts.push(e.detail)
  return parts.join(' · ')
}

const load = async () => {
  controller?.abort()
  controller = new AbortController()
  loading.value = true
  try {
    const res = await fetchApiKeyAudit({
      source: source.value,
      keyId: source.value === 'persistent' ? keyFilter.value : undefined,
      groupId: source.value === 'persistent' ? groupFilter.value : undefined,
      event: source.value === 'persistent' ? eventFilter.value : undefined,
      q: search.value.trim() || undefined,
      page: source.value === 'persistent' ? page.value : 1,
      pageSize: pageSize.value,
    }, controller.signal)
    if (res.page) page.value = res.page
    if (res.pageSize) pageSize.value = res.pageSize
    total.value = res.total ?? 0
    items.value = res.items ?? []
    rejections.value = res.rejections ?? []
  } catch (err) {
    if ((err as { name?: string })?.name === 'AbortError') return
    const msg = err instanceof Error ? err.message : String(err)
    showNotification({ content: msg || 'apiKeysAuditLoadFailed', raw: true, type: 'alert-error', key: 'api-key-audit' })
  } finally {
    loading.value = false
  }
}

const scheduleLoad = () => {
  if (timer) clearTimeout(timer)
  timer = setTimeout(() => {
    page.value = 1
    load()
  }, 250)
}

watch([source, keyFilter, groupFilter, eventFilter], () => {
  page.value = 1
  load()
})
watch(search, scheduleLoad)
onMounted(load)
onBeforeUnmount(() => {
  if (timer) clearTimeout(timer)
  controller?.abort()
})

defineExpose({ refresh: load })
</script>
