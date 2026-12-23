<template>
  <section class="card bg-base-100 border-base-300/60 border">
    <div class="card-body gap-3 p-4 text-sm">
      <div class="flex flex-col gap-1">
        <div class="flex flex-wrap items-center justify-between gap-3">
          <div class="flex flex-wrap items-center gap-3">
            <h2
              :id="headingId"
              class="text-base font-semibold"
            >
              {{ $t('apiKeysAuditButton') }}
            </h2>
            <div
              v-segmented
              role="tablist"
              :aria-label="$t('apiKeysAuditSourceLabel')"
              class="tabs-box tabs tabs-xs w-fit max-w-full shrink-0 flex-nowrap overflow-x-auto"
            >
              <button
                :id="persistentTabId"
                type="button"
                role="tab"
                class="tab whitespace-nowrap"
                :class="source === 'persistent' && 'tab-active'"
                :aria-selected="source === 'persistent'"
                :aria-controls="panelId"
                :tabindex="source === 'persistent' ? 0 : -1"
                @click="switchSource('persistent')"
              >
                {{ $t('apiKeysAuditTabPersistent') }}
              </button>
              <button
                :id="rejectionsTabId"
                type="button"
                role="tab"
                class="tab whitespace-nowrap"
                :class="source === 'rejections' && 'tab-active'"
                :aria-selected="source === 'rejections'"
                :aria-controls="panelId"
                :tabindex="source === 'rejections' ? 0 : -1"
                @click="switchSource('rejections')"
              >
                {{ $t('apiKeysAuditTabRejections') }}
              </button>
            </div>
          </div>
          <form
            class="flex flex-wrap items-center gap-2"
            @submit.prevent
          >
            <div class="relative w-52">
              <input
                v-model="search"
                type="text"
                class="input join-item w-full input-sm"
                :aria-label="$t('apiKeysAuditSearchPlaceholder')"
                :placeholder="$t('apiKeysAuditSearchPlaceholder')"
                maxlength="256"
                name=""
                autocomplete=""
              />
            </div>
            <template v-if="source === 'persistent'">
              <select
                v-model="keyFilter"
                class="select select-sm w-32"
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
                class="select select-sm w-32"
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
                class="select select-sm w-32"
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
              class="btn btn-ghost btn-square btn-sm"
              :aria-label="$t('refresh')"
              :disabled="loading"
              @click="load"
            >
              <ArrowPathIcon class="h-4 w-4" />
            </button>
          </form>
        </div>
        <p class="text-base-content/60 text-xs">
          {{ $t('apiKeysAuditFooterNote') }}
        </p>
      </div>

      <div
        :id="panelId"
        role="tabpanel"
        :aria-labelledby="source === 'persistent' ? persistentTabId : rejectionsTabId"
      >
        <template v-if="source === 'persistent'">
          <div
            class="app-plain-table overflow-x-auto focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-primary"
            role="region"
            :aria-labelledby="headingId"
            tabindex="0"
          >
            <table class="table-sm table">
              <thead>
                <tr>
                  <th scope="col">{{ $t('apiKeysAuditColTime') }}</th>
                  <th scope="col">{{ $t('apiKeysAuditColEvent') }}</th>
                  <th scope="col">{{ $t('apiKeysAuditColActor') }}</th>
                  <th scope="col">{{ $t('apiKeysAuditColTarget') }}</th>
                  <th scope="col">{{ $t('apiKeysAuditColIp') }}</th>
                </tr>
              </thead>
              <tbody>
                <tr
                  v-for="e in items"
                  :key="e.id"
                >
                  <td class="text-xs tabular-nums">{{ formatTime(e.at) }}</td>
                  <td>
                    <span
                      class="badge badge-sm font-normal"
                      :class="badgeClass(e.event)"
                    >{{ $t(`apiKeysAuditEvents.${e.event}`) }}</span>
                  </td>
                  <td class="text-xs">
                    <span>{{ e.keyName || $t('apiKeysAuditActorAdmin') }}</span>
                    <span
                      v-if="e.groupName"
                      class="text-base-content/60 ml-1"
                    > · {{ e.groupName }}</span>
                  </td>
                  <td class="max-w-md text-xs break-all whitespace-normal">
                    <div
                      v-if="e.method || e.path"
                      class="font-mono"
                    >
                      <span v-if="e.status && e.status >= 400" class="text-error mr-1">{{ e.status }} </span>
                      <span>{{ [e.method, e.path].filter(Boolean).join(' ') }}</span>
                    </div>
                    <div
                      v-if="auditDetail(e)"
                      class="text-base-content/60 mt-0.5"
                    >
                      {{ auditDetail(e) }}
                    </div>
                  </td>
                  <td class="font-mono text-xs tabular-nums">{{ e.clientIp || '—' }}</td>
                </tr>
                <tr v-if="!items.length">
                  <td
                    colspan="5"
                    class="text-base-content/50 py-10 text-center"
                  >
                    {{ loading ? $t('dfLoading') : $t('apiKeysAuditEmpty') }}
                  </td>
                </tr>
              </tbody>
            </table>
          </div>
        </template>
        <div
          v-else
          class="app-plain-table overflow-x-auto focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-primary"
          role="region"
          :aria-labelledby="headingId"
          tabindex="0"
        >
          <table class="table-sm table">
            <thead>
              <tr>
                <th scope="col">{{ $t('apiKeysAuditColIp') }}</th>
                <th scope="col">{{ $t('apiKeysRejectionsColCode') }}</th>
                <th scope="col">{{ $t('apiKeysRejectionsColCount') }}</th>
                <th scope="col">{{ $t('apiKeysRejectionsColSamplePath') }}</th>
                <th scope="col">{{ $t('apiKeysRejectionsColLastAt') }}</th>
              </tr>
            </thead>
            <tbody>
              <tr
                v-for="r in rejections"
                :key="r.clientIp + r.code"
              >
                <td class="font-mono text-xs tabular-nums">{{ r.clientIp }}</td>
                <td>
                  <span class="badge badge-sm badge-error badge-soft font-mono font-normal">{{ r.code }}</span>
                </td>
                <td class="text-xs tabular-nums">{{ r.count }}</td>
                <td class="max-w-md font-mono text-xs break-all whitespace-normal">{{ r.samplePath || '—' }}</td>
                <td class="font-mono text-xs tabular-nums">{{ formatTime(r.lastAt) }}</td>
              </tr>
              <tr v-if="!rejections.length">
                <td
                  colspan="5"
                  class="text-base-content/50 py-10 text-center"
                >
                  {{ loading ? $t('dfLoading') : $t('apiKeysRejectionsEmpty') }}
                </td>
              </tr>
            </tbody>
          </table>
        </div>
      </div>
      <AppPagination
        v-if="source === 'persistent'"
        v-model:page="page"
        v-model:page-size="pageSize"
        :total="total"
        :disabled="loading"
        :page-sizes="[10, 20, 50, 100]"
        @change="load"
      />
    </div>
  </section>
</template>

<script setup lang="ts">
import { fetchApiKeyAudit, type ApiKeyAuditEntry, type ApiKeyGroup, type ApiKeyItem, type ApiKeyRejection } from '@/api/apiKeys'
import AppPagination from '@/components/common/AppPagination.vue'
import { showNotification } from '@/helper/notification'
import { ArrowPathIcon } from '@heroicons/vue/24/outline'
import { useI18n } from 'vue-i18n'
import { computed, onBeforeUnmount, onMounted, ref, useId, watch } from 'vue'

const props = defineProps<{ keys: ApiKeyItem[]; groups: ApiKeyGroup[] }>()
const { t } = useI18n()
const headingId = useId()
const persistentTabId = useId()
const rejectionsTabId = useId()
const panelId = useId()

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
  'api_write', 'api_denied', 'key_revealed', 'server_secret_revealed', 'key_created', 'key_updated',
  'key_rotated', 'key_deleted', 'key_disable_all', 'group_created', 'group_updated', 'group_deleted',
]

const pad = (n: number) => String(n).padStart(2, '0')
const formatTime = (s?: string) => {
  if (!s) return '—'
  const d = new Date(s)
  if (Number.isNaN(d.getTime())) return s
  return `${d.getFullYear()}/${pad(d.getMonth() + 1)}/${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`
}
const badgeClass = (event: string) => {
  switch (event) {
    case 'api_write':
    case 'key_created':
    case 'group_created':
      return 'badge-success badge-soft'
    case 'key_revealed':
    case 'server_secret_revealed':
    case 'key_rotated':
      return 'system-alert-badge-warning'
    case 'api_denied':
    case 'key_deleted':
    case 'key_disable_all':
    case 'group_deleted':
      return 'badge-error badge-soft'
    case 'key_updated':
    case 'group_updated':
      return 'badge-info badge-soft'
    default:
      return 'badge-ghost'
  }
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

const switchSource = (next: 'persistent' | 'rejections') => {
  if (source.value === next) return
  source.value = next
  page.value = 1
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

const activeTabId = computed(() => (source.value === 'persistent' ? persistentTabId : rejectionsTabId))
void activeTabId
void props
defineExpose({ refresh: load })
</script>
