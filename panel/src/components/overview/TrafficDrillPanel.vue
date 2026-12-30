<template>
  <!-- 一条流量记录的构成(上游 v0.1.511):哪一维由上面那行的页签决定,这里只画一张带边框的表,占比相对这条记录本身 -->
  <div class="app-plain-table bg-base-100 border-base-300/60 overflow-x-auto rounded-lg border">
    <table
      v-tab-content="by"
      class="table-sm table"
    >
      <colgroup>
        <col />
        <col class="w-24" />
        <col class="w-24" />
        <col class="w-24" />
        <col class="w-44" />
      </colgroup>
      <thead>
        <tr class="text-base-content/60">
          <th>{{ $t('trafficName') }}</th>
          <th class="text-right">{{ $t('trafficIn') }}</th>
          <th class="text-right">{{ $t('trafficOut') }}</th>
          <th class="text-right">{{ $t('trafficTotal') }}</th>
          <th class="w-44">{{ $t('trafficShare') }}</th>
        </tr>
      </thead>
      <tbody>
        <template
          v-for="e in entries"
          :key="e.type === 'row' ? `row:${e.row.key}` : 'rest'"
        >
          <tr
            v-if="e.type === 'row'"
            class="hover"
          >
            <td
              v-if="by === 'client'"
              class="max-w-[24rem]"
            >
              <span class="flex min-w-0 max-w-[24rem] items-center gap-1">
                <span
                  class="min-w-0 truncate"
                  :title="e.row.key ? undefined : $t('trafficUnknownClientHint')"
                >{{ trafficKeyLabel(e.row.key, by) }}</span>
                <span
                  v-if="rowNote(e.row)"
                  class="text-base-content/60 min-w-0 truncate"
                >{{ rowNote(e.row) }}</span>
                <!-- v0.1.498:钻取子卡片里也能给终端改名——key 是合法 IP 才给 -->
                <ConnectionDeviceRenameButton
                  v-if="ipaddr.isValid(e.row.key)"
                  class="ml-1"
                  @rename="emit('rename-device', e.row.key, e.row.name || '')"
                />
              </span>
            </td>
            <td
              v-else
              class="max-w-[24rem] truncate"
            >
              {{ trafficKeyLabel(e.row.key, by) || '—' }}
              <span
                v-if="rowNote(e.row)"
                class="text-base-content/60 ml-1"
              >{{ rowNote(e.row) }}</span>
            </td>
            <td class="text-right tabular-nums">{{ fmt(e.row.down) }}</td>
            <td class="text-right tabular-nums">{{ fmt(e.row.up) }}</td>
            <td class="text-right tabular-nums">{{ fmt(e.row.up + e.row.down) }}</td>
            <td>
              <div class="flex items-center gap-2">
                <progress
                  class="progress progress-primary w-24"
                  :value="share(e.row)"
                  max="100"
                />
                <span class="w-10 text-xs tabular-nums">{{ share(e.row) }}%</span>
              </div>
            </td>
          </tr>
          <tr
            v-else
            class="text-base-content/70"
          >
            <td>
              <span class="inline-flex items-center gap-2">
                {{ $t('trafficOthersCount', { n: restRows.length }) }}
                <button
                  type="button"
                  class="app-compact-action btn btn-ghost btn-xs font-normal whitespace-nowrap"
                  :aria-expanded="restExpanded"
                  @click="restExpanded = !restExpanded"
                >
                  {{ $t(restExpanded ? 'trafficCollapseRest' : 'trafficExpandRest') }}
                  <ChevronUpIcon
                    v-if="restExpanded"
                  />
                  <ChevronDownIcon
                    v-else
                  />
                </button>
              </span>
            </td>
            <td class="text-right tabular-nums">{{ fmt(restSummary.down) }}</td>
            <td class="text-right tabular-nums">{{ fmt(restSummary.up) }}</td>
            <td class="text-right tabular-nums">{{ fmt(restSummary.up + restSummary.down) }}</td>
            <td>
              <div class="flex items-center gap-2">
                <progress
                  class="progress w-24"
                  :value="share(restSummary)"
                  max="100"
                />
                <span class="w-10 text-xs tabular-nums">{{ share(restSummary) }}%</span>
              </div>
            </td>
          </tr>
        </template>
        <!-- 父行总量减去构成合计 = 记录时还没有交叉明细(旧版本记的)或没采样到的部分 -->
        <tr
          v-if="unrecorded && unrecorded.up + unrecorded.down > 1024"
          class="text-base-content/60"
        >
          <td>
            <span class="inline-flex items-center gap-1">
              {{ $t('trafficDrillUnrecorded') }}
              <HelpTrigger
                as="span"
                class="h-3.5 w-3.5 cursor-help"
                v-tip="$t('trafficDrillUnrecordedHint')"
              />
            </span>
          </td>
          <td class="text-right tabular-nums">{{ fmt(unrecorded.down) }}</td>
          <td class="text-right tabular-nums">{{ fmt(unrecorded.up) }}</td>
          <td class="text-right tabular-nums">{{ fmt(unrecorded.up + unrecorded.down) }}</td>
          <td>
            <div class="flex items-center gap-2">
              <progress
                class="progress w-24"
                :value="share(unrecorded)"
                max="100"
              />
              <span class="w-10 text-xs tabular-nums">{{ share(unrecorded) }}%</span>
            </div>
          </td>
        </tr>
        <tr v-if="loading && !current">
          <td
            colspan="5"
            class="text-center"
          >
            <span class="loading loading-spinner loading-xs" />
          </td>
        </tr>
        <tr v-else-if="current && !current.rows.length">
          <td
            colspan="5"
            class="text-base-content/50"
          >
            {{ $t('trafficDrillEmpty') }}
          </td>
        </tr>
      </tbody>
    </table>
    <p
      v-if="hidden > 0"
      class="text-base-content/50 px-3 py-1.5 text-xs"
    >
      {{ $t('trafficDrillMore', { n: hidden }) }}
    </p>
  </div>
</template>

<script setup lang="ts">
import {
  fetchTrafficDrill,
  type OpenboxTrafficDim,
  type OpenboxTrafficDrill,
  type OpenboxTrafficRow,
} from '@/api/openbox'
import ConnectionDeviceRenameButton from '@/components/connections/ConnectionDeviceRenameButton.vue'
import HelpTrigger from '@/components/common/HelpTrigger.vue'
import { trafficClientNote, trafficKeyLabel, trafficRowNote, mergeTrafficNodeRows } from '@/helper/trafficName'
import { showNotification } from '@/helper/notification'
import { prettyBytesHelper } from '@/helper/utils'
import { trafficCountDirect } from '@/store/settings'
import { ChevronDownIcon, ChevronUpIcon } from '@heroicons/vue/24/outline'
import { computed, ref, watch } from 'vue'
import ipaddr from 'ipaddr.js'
import { useI18n } from 'vue-i18n'

const TOP_N = 10

const props = defineProps<{
  day: string
  hour?: number | null
  kind: OpenboxTrafficDim
  itemKey: string
  by: OpenboxTrafficDim
  total: { up: number; down: number }
}>()

const emit = defineEmits<{ 'rename-device': [key: string, name: string]; 'update:counts': [counts: Partial<Record<OpenboxTrafficDim, number>>] }>()

const { t } = useI18n()
const cache = ref<Partial<Record<OpenboxTrafficDim, OpenboxTrafficDrill>>>({})
const loadingBy = ref<Partial<Record<OpenboxTrafficDim, boolean>>>({})
const loading = computed(() => Boolean(loadingBy.value[props.by]))
const restExpanded = ref(false)
const rowNote = (row: OpenboxTrafficRow) => (props.by === 'client' ? trafficClientNote(row.key, row, t) : trafficRowNote(row, t))

const fmt = (n?: number) => prettyBytesHelper(Math.max(0, Math.round(n || 0)), { maximumFractionDigits: 1 })

const current = computed(() => cache.value[props.by])
const rows = computed<OpenboxTrafficRow[]>(() => {
  const list = current.value?.rows ?? []
  return props.by === 'node' ? mergeTrafficNodeRows(list) : list
})
const restRows = computed(() => rows.value.slice(TOP_N))
const restSummary = computed(() =>
  restRows.value.reduce(
    (acc, r) => ({ up: acc.up + r.up, down: acc.down + r.down }),
    { up: 0, down: 0 },
  ),
)
type Entry = { type: 'row'; row: OpenboxTrafficRow } | { type: 'rest' }
const entries = computed<Entry[]>(() => {
  const head: Entry[] = rows.value.slice(0, TOP_N).map((row) => ({ type: 'row', row }))
  if (!restRows.value.length) return head
  head.push({ type: 'rest' })
  if (restExpanded.value) for (const row of restRows.value) head.push({ type: 'row', row })
  return head
})
const hidden = computed(() => (current.value ? Math.max(0, current.value.count - current.value.rows.length) : 0))
const unrecorded = computed(() => {
  const s = current.value?.sum
  if (!s) return null
  return { up: Math.max(0, props.total.up - s.up), down: Math.max(0, props.total.down - s.down) }
})
const parentTotal = computed(() => props.total.up + props.total.down)
const share = (r: { up: number; down: number }) =>
  parentTotal.value > 0 ? Math.min(100, Math.round(((r.up + r.down) / parentTotal.value) * 100)) : 0

const reportCounts = () => {
  const counts: Partial<Record<OpenboxTrafficDim, number>> = {}
  for (const [dim, drill] of Object.entries(cache.value)) if (drill) counts[dim as OpenboxTrafficDim] = drill.count
  emit('update:counts', counts)
}

let seq = 0
const loadSeq: Partial<Record<OpenboxTrafficDim, number>> = {}
const load = async () => {
  const dim = props.by
  if (cache.value[dim] || loadingBy.value[dim]) return
  const mine = ++seq
  loadSeq[dim] = mine
  const day = props.day
  const kind = props.kind
  const itemKey = props.itemKey
  const hour = props.hour ?? null
  const direct = trafficCountDirect.value
  const stale = () =>
    loadSeq[dim] !== mine ||
    props.day !== day ||
    props.kind !== kind ||
    props.itemKey !== itemKey ||
    (props.hour ?? null) !== hour ||
    trafficCountDirect.value !== direct
  loadingBy.value = { ...loadingBy.value, [dim]: true }
  try {
    const res = await fetchTrafficDrill(day, kind, itemKey, dim, 200, hour, direct)
    if (stale()) return
    cache.value[dim] = res
    reportCounts()
  } catch (e) {
    if (stale()) return
    showNotification({
      content: 'trafficLoadError',
      params: { message: e instanceof Error ? e.message : String(e) },
      key: 'traffic-drill-error',
      type: 'alert-error',
    })
  } finally {
    if (loadSeq[dim] === mine) loadingBy.value = { ...loadingBy.value, [dim]: false }
  }
}
watch(
  () => props.by,
  () => {
    restExpanded.value = false
    void load()
  },
  { immediate: true },
)

watch(trafficCountDirect, () => {
  seq++
  for (const key of Object.keys(loadSeq)) delete loadSeq[key as OpenboxTrafficDim]
  cache.value = {}
  loadingBy.value = {}
  restExpanded.value = false
  reportCounts()
  void load()
})
watch([() => props.day, () => props.hour, () => props.kind, () => props.itemKey], () => {
  seq++
  for (const key of Object.keys(loadSeq)) delete loadSeq[key as OpenboxTrafficDim]
  cache.value = {}
  loadingBy.value = {}
  restExpanded.value = false
  reportCounts()
  void load()
})
</script>
