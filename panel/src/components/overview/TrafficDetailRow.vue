<template>
  <!-- 一条流量记录的一行:点击展开,展开后第二格出现「终端设备 / 节点 / 访问目标」页签,下面接一行放这条记录的构成。
       对齐上游 v0.1.511:页签在行内(名称右侧),构成表是独立的带边框表格。 -->
  <tr
    class="hover cursor-pointer"
    :class="expanded && 'bg-base-200/40'"
    @click="$emit('toggle')"
  >
    <td class="max-w-[28rem]">
      <span class="flex min-w-0 max-w-[28rem] items-center gap-1">
        <ChevronDownIcon
          class="text-base-content/50 h-3.5 w-3.5 shrink-0 transition-transform"
          :class="expanded && 'rotate-180'"
        />
        <span
          class="min-w-0 truncate"
          :title="kind === 'client' && !row.key ? $t('trafficUnknownClientHint') : undefined"
        >{{ trafficKeyLabel(row.key, kind) || '—' }}</span>
        <span
          v-if="note"
          class="text-base-content/60"
          :class="kind === 'client' ? 'min-w-0 truncate' : 'shrink-0'"
        >{{ note }}</span>
        <ConnectionDeviceRenameButton
          v-if="kind === 'client' && isValidKey(row.key)"
          class="ml-1"
          @rename="$emit('rename-device', row.key, row.name || '')"
        />
      </span>
    </td>
    <td class="py-1 align-middle">
      <div
        v-if="expanded && dims.length"
        role="tablist"
        v-segmented="{ content: false }"
        class="tabs-box tabs tabs-xs w-max flex-nowrap"
        @click.stop
      >
        <button
          v-for="d in dims"
          :key="d"
          type="button"
          role="tab"
          class="tab whitespace-nowrap"
          :class="by === d && 'tab-active'"
          :aria-selected="by === d"
          @click.stop="by = d"
        >
          {{ dimLabel(d) }}<template v-if="counts[d] !== undefined"> ({{ counts[d] }})</template>
        </button>
      </div>
    </td>
    <td class="text-right tabular-nums">{{ fmt(row.down) }}</td>
    <td class="text-right tabular-nums">{{ fmt(row.up) }}</td>
    <td class="text-right tabular-nums">{{ fmt(row.up + row.down) }}</td>
    <td>
      <div class="flex items-center gap-2">
        <progress
          class="progress progress-primary w-24"
          :value="share"
          max="100"
        />
        <span class="w-10 text-xs tabular-nums">{{ share }}%</span>
      </div>
    </td>
  </tr>
  <tr v-if="expanded">
    <td
      colspan="6"
      class="bg-base-200/40 app-card-inset"
    >
      <TrafficDrillPanel
        :day="day"
        :hour="hour"
        :kind="kind"
        :item-key="row.key"
        :by="by"
        :total="row"
        @update:counts="counts = $event"
        @rename-device="(key, name) => $emit('rename-device', key, name)"
      />
    </td>
  </tr>
</template>

<script setup lang="ts">
import type { OpenboxTrafficDim, OpenboxTrafficRow } from '@/api/openbox'
import { prettyBytesHelper } from '@/helper/utils'
import { ChevronDownIcon } from '@heroicons/vue/24/outline'
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { trafficClientNote, trafficKeyLabel, trafficRowNote } from '@/helper/trafficName'
import ConnectionDeviceRenameButton from '@/components/connections/ConnectionDeviceRenameButton.vue'
import * as ipaddr from 'ipaddr.js'
import TrafficDrillPanel from './TrafficDrillPanel.vue'

const props = defineProps<{
  row: OpenboxTrafficRow
  share: number
  expanded: boolean
  day: string
  hour?: number | null
  kind: OpenboxTrafficDim
  dims: OpenboxTrafficDim[]
}>()
defineEmits<{ toggle: []; 'rename-device': [key: string, name: string] }>()

const { t } = useI18n()
const isValidKey = (key: string) => ipaddr.isValid(key)
const note = computed(() =>
  props.kind === 'client' ? trafficClientNote(props.row.key, props.row, t) : trafficRowNote(props.row, t),
)
const DIM_LABEL: Record<OpenboxTrafficDim, string> = { client: 'trafficByClient', node: 'trafficByNode', host: 'trafficByHost' }
const dimLabel = (d: OpenboxTrafficDim) => t(DIM_LABEL[d])
const by = ref<OpenboxTrafficDim>(props.dims[0])
const counts = ref<Partial<Record<OpenboxTrafficDim, number>>>({})
watch(
  () => props.expanded,
  (open) => {
    if (open) return
    by.value = props.dims[0]
    counts.value = {}
  },
)
watch([() => props.dims, () => props.day, () => props.hour, () => props.row.key], () => {
  counts.value = {}
  if (!props.dims.includes(by.value)) by.value = props.dims[0]
})
const fmt = (n?: number) => prettyBytesHelper(Math.max(0, Math.round(n || 0)), { maximumFractionDigits: 1 })
</script>
