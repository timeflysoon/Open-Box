<template>
  <div class="app-card-inset flex min-h-0 flex-1">
    <div
      class="connection-table-shell need-blur border-base-300/60 bg-base-100 flex min-h-0 flex-1 overflow-hidden rounded-lg border"
      :class="{ 'connection-table-extra-action': hasExtraAction }"
    >
      <div
        ref="parentRef"
        class="connection-table-scroll min-h-0 flex-1 overflow-auto overscroll-contain"
      >
        <div :style="{ minHeight: `${totalSize}px` }">
          <table
            :class="sharedTableClass"
            :style="tableStyle"
          >
            <colgroup>
              <col
                v-for="column in visibleColumns"
                :key="column.id"
                :style="getColgroupStyle(column.id, column.getSize())"
              />
            </colgroup>
            <thead
              ref="headerRef"
              class="bg-base-100 sticky top-0 z-10"
            >
              <tr
                v-for="headerGroup in tanstackTable.getHeaderGroups()"
                :key="headerGroup.id"
              >
                <th
                  v-for="header in headerGroup.headers"
                  :key="header.id"
                  :colSpan="header.colSpan"
                  :aria-sort="getAriaSort(header.column.id)"
                  :class="
                    header.column.getIsPinned?.() === 'left'
                      ? 'pinned-td bg-base-100 sticky z-20'
                      : 'relative'
                  "
                  :style="getColumnStyle(header.column.id, header.getSize())"
                >
                  <div class="flex items-center gap-1">
                    <span
                      v-if="!header.isPlaceholder"
                      class="min-w-0 truncate"
                    >
                      <FlexRender
                        :render="header.column.columnDef.header"
                        :props="header.getContext()"
                      />
                    </span>
                    <template v-if="header.column.id === sortColumnId">
                      <ArrowDownCircleIcon
                        v-if="activeSortDesc"
                        class="size-4 shrink-0"
                        aria-hidden="true"
                      />
                      <ArrowUpCircleIcon
                        v-else
                        class="size-4 shrink-0"
                        aria-hidden="true"
                      />
                    </template>
                    <button
                      v-if="
                        !isMiddleScreen &&
                        (header.column.id === CONNECTIONS_TABLE_ACCESSOR_KEY.Host ||
                          header.column.id === CONNECTIONS_TABLE_ACCESSOR_KEY.SniffHost)
                      "
                      class="btn btn-xs btn-circle btn-ghost"
                      @click.stop="() => handlePinColumn(header.column)"
                    >
                      <MapPinIcon
                        v-if="header.column.getIsPinned() !== 'left'"
                        class="size-4"
                      />
                      <XMarkIcon
                        v-else
                        class="size-4"
                      />
                    </button>
                  </div>
                  <div
                    v-if="
                      isManualTable && header.column.id !== CONNECTIONS_TABLE_ACCESSOR_KEY.Close
                    "
                    class="resizer bg-neutral absolute top-0 right-0 h-full w-1 cursor-ew-resize"
                    @dblclick="() => header.column.resetSize()"
                    @click.stop
                    @mousedown.stop="(e) => header.getResizeHandler()(e)"
                    @touchstart.stop="(e) => header.getResizeHandler()(e)"
                  />
                </th>
              </tr>
            </thead>
            <tbody>
              <tr
                v-if="topSpacer > 0"
                class="connection-table-spacer"
                aria-hidden="true"
              >
                <td
                  :colspan="visibleColumns.length"
                  :style="{ height: `${topSpacer}px` }"
                ></td>
              </tr>
              <tr
                v-for="{ virtualRow, item, classes } in virtualItems"
                :key="item.key"
                :data-index="virtualRow.index"
                :style="{ height: `${virtualRow.size}px` }"
                :class="['bg-base-100 cursor-pointer', classes]"
                @click="handlerClickRow(item, $event)"
              >
                <template v-if="item.kind === 'tabs'">
                  <td class="pinned-td sticky left-0 z-20 bg-inherit"></td>
                  <td
                    :colspan="Math.max(1, visibleColumns.length - 1)"
                    class="connection-table-group-tabs"
                  >
                    <ConnectionSubgroupTabs
                      :group-id="item.groupId"
                      :mode="item.mode"
                    />
                  </td>
                </template>
                <template v-else-if="item.kind !== 'connection'">
                  <td class="pinned-td sticky left-0 z-20 bg-inherit">
                    <component
                      :is="item.expanded ? ChevronDownIcon : ChevronRightIcon"
                      class="size-4"
                      aria-hidden="true"
                    />
                  </td>
                  <td
                    v-if="labelColumn"
                    :class="
                      labelColumn.getIsPinned?.() === 'left'
                        ? 'pinned-td sticky z-20 bg-inherit'
                        : ''
                    "
                    :style="getColumnStyle(labelColumn.id, labelColumn.getSize())"
                  >
                    <div class="connection-table-group-label flex items-center gap-2">
                      <div class="min-w-0">
                        <div class="flex min-w-0 items-center gap-2">
                          <ConnectionRoutingIcon
                            v-if="item.kind === 'subgroup' && item.mode === 'routing'"
                            :policy="item.group.key"
                          />
                          <button
                            type="button"
                            class="min-w-0 cursor-pointer truncate text-start"
                            :class="
                              item.kind === 'subgroup' && item.mode === 'routing'
                                ? 'font-normal'
                                : 'font-semibold'
                            "
                            :aria-expanded="item.expanded"
                            :aria-label="item.group.label || $t('connectionRoutingUnmatched')"
                            @click.stop="handlerClickRow(item, $event)"
                          >
                            {{ item.group.label || $t('connectionRoutingUnmatched') }}
                          </button>
                          <ConnectionDeviceRenameButton
                            v-if="item.group.deviceIP"
                            @rename="emit('renameDevice', item.group.deviceIP)"
                          />
                          <ConnectionTargetRoutingButton :target="item.group.target" :port="item.group.targetPort" />
                        </div>
                        <span class="text-base-content/65 block truncate text-xs">
                          <template v-if="item.group.sourceIP || item.group.fakeIP">
                            {{ (item.group.sourceIP || item.group.fakeIP) + ' · ' }}
                          </template>
                          {{ ' ' + $t('connectionGroupCount', { count: item.group.connections.length }) }}
                        </span>
                      </div>
                      <span
                        v-if="METRIC_KEY[labelColumn.id]"
                        class="shrink-0 tabular-nums"
                        :class="getMetricClass(labelColumn.id)"
                      >
                        {{ getMetricText(item.group, labelColumn.id) }}
                      </span>
                    </div>
                  </td>
                  <template
                    v-for="(column, colIndex) in visibleColumns.slice(2)"
                    :key="column.id"
                  >
                    <td
                      v-if="
                        item.kind === 'group' &&
                        item.expanded &&
                        inlineTabsSpan > 0 &&
                        colIndex === 0
                      "
                      :colspan="inlineTabsSpan"
                      class="connection-table-group-tabs"
                    >
                      <div class="text-xs">
                        <ConnectionSubgroupTabs
                          :group-id="item.key"
                          :mode="item.subgroupMode"
                        />
                      </div>
                    </td>
                    <td
                      v-else-if="
                        item.kind === 'group' && item.expanded && colIndex < inlineTabsSpan
                      "
                    />
                    <td
                      v-else
                      class="tabular-nums"
                      :class="[
                        getMetricClass(column.id),
                        column.getIsPinned?.() === 'left'
                          ? 'pinned-td sticky z-20 bg-inherit'
                          : '',
                      ]"
                      :style="getColumnStyle(column.id, column.getSize())"
                    >
                      {{ getMetricText(item.group, column.id) }}
                    </td>
                  </template>
                </template>
                <template v-else>
                  <td
                    v-for="cell in rowsById[item.connection.id]?.getVisibleCells() ?? []"
                    :key="cell.id"
                    :data-column="cell.column.id"
                    :class="[
                      'cursor-pointer truncate select-text',
                      cell.column.getIsPinned?.() === 'left'
                        ? 'pinned-td sticky z-20 bg-inherit'
                        : '',
                    ]"
                    :style="getColumnStyle(cell.column.id, cell.column.getSize())"
                    @contextmenu="handleCellRightClick($event, cell)"
                  >
                    <div class="connection-table-cell-content truncate">
                      <FlexRender
                        :render="cell.column.columnDef.cell"
                        :props="cell.getContext()"
                      />
                    </div>
                  </td>
                </template>
              </tr>
              <tr
                v-if="bottomSpacer > 0"
                class="connection-table-spacer"
                aria-hidden="true"
              >
                <td
                  :colspan="visibleColumns.length"
                  :style="{ height: `${bottomSpacer}px` }"
                ></td>
              </tr>
            </tbody>
          </table>
        </div>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { useConnections } from '@/composables/connections'
import {
  CONNECTIONS_TABLE_ACCESSOR_KEY,
  SORT_TYPE_COLUMN,
  TABLE_SIZE,
  TABLE_WIDTH_MODE,
  type CONNECTION_SUBGROUP_MODE,
} from '@/constant'
import {
  getConnectionChains,
  getConnectionChainsString,
  getConnectionNodeChains,
  getConnectionOutboundString,
  getConnectionRawHost,
  getConnectionRoutingPolicy,
  getDestinationFromConnection,
  getDestinationTypeFromConnection,
  getHostFromConnection,
  getInboundUserFromConnection,
  getNetworkTypeFromConnection,
  getProcessFromConnection,
} from '@/helper'
import { preserveRowPosition } from '@/helper/cardScrollAnchor'
import { copyText } from '@/helper/clipboard'
import { displayRewrittenDomain } from '@/helper/domainRewrite'
import { showNotification } from '@/helper/notification'
import { getDeviceLabel } from '@/helper/sourceip'
import { fromNow, isMiddleScreen, prettyBytesHelper } from '@/helper/utils'
import {
  connectionGroupItems,
  toggleConnectionGroupItem,
  type ConnectionGroup,
  type ConnectionGroupItem,
} from '@/store/connectionGroups'
import { activeSortDesc, activeSortType, renderConnections } from '@/store/connections'
import {
  connectionTableColumns,
  tableSize,
  tableWidthMode,
} from '@/store/settings'
import type { Connection } from '@/types'
import {
  ArrowDownCircleIcon,
  ArrowUpCircleIcon,
  ChevronDownIcon,
  ChevronRightIcon,
  MapPinIcon,
  XMarkIcon,
} from '@heroicons/vue/24/outline'
import {
  FlexRender,
  getCoreRowModel,
  isFunction,
  useVueTable,
  type Column,
  type ColumnDef,
  type ColumnPinningState,
} from '@tanstack/vue-table'
import { useVirtualizer } from '@tanstack/vue-virtual'
import { useResizeObserver, useStorage } from '@vueuse/core'
import { computed, h, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import LogLabel from '@/components/logs/LogLabel.vue'
import ConnectionActions from './ConnectionActions.vue'
import ConnectionChain from './ConnectionChain.vue'
import ConnectionDeviceRenameButton from './ConnectionDeviceRenameButton.vue'
import ConnectionRoutingIcon from './ConnectionRoutingIcon.vue'
import ConnectionSubgroupTabs from './ConnectionSubgroupTabs.vue'
import ConnectionTargetRoutingButton from './ConnectionTargetRoutingButton.vue'

// 表格里的行:组头 / 子组头 / 连接(和卡片视图同一份分组数据),外加展开的组下面单独一行的子分组页签
type TableItem =
  | ConnectionGroupItem
  | {
      kind: 'tabs'
      key: string
      groupId: string
      mode: CONNECTION_SUBGROUP_MODE
      sectionKey: string
    }
type GroupHeadItem = Exclude<ConnectionGroupItem, { kind: 'connection' }>

const { handlerInfo } = useConnections()
const columnWidthMap = useStorage('config/table-column-width', {
  [CONNECTIONS_TABLE_ACCESSOR_KEY.Close]: 50,
  [CONNECTIONS_TABLE_ACCESSOR_KEY.Host]: 320,
  [CONNECTIONS_TABLE_ACCESSOR_KEY.Chains]: 320,
  [CONNECTIONS_TABLE_ACCESSOR_KEY.Rule]: 200,
  [CONNECTIONS_TABLE_ACCESSOR_KEY.Download]: 80,
  [CONNECTIONS_TABLE_ACCESSOR_KEY.DlSpeed]: 96,
  [CONNECTIONS_TABLE_ACCESSOR_KEY.Upload]: 80,
  [CONNECTIONS_TABLE_ACCESSOR_KEY.UlSpeed]: 80,
  [CONNECTIONS_TABLE_ACCESSOR_KEY.Outbound]: 320,
  [CONNECTIONS_TABLE_ACCESSOR_KEY.Type]: 150,
  [CONNECTIONS_TABLE_ACCESSOR_KEY.Process]: 150,
  [CONNECTIONS_TABLE_ACCESSOR_KEY.SourceIP]: 150,
  [CONNECTIONS_TABLE_ACCESSOR_KEY.SourcePort]: 100,
  [CONNECTIONS_TABLE_ACCESSOR_KEY.SniffHost]: 200,
  [CONNECTIONS_TABLE_ACCESSOR_KEY.Destination]: 150,
  [CONNECTIONS_TABLE_ACCESSOR_KEY.ConnectTime]: 100,
} as Record<CONNECTIONS_TABLE_ACCESSOR_KEY, number>)
const isManualTable = computed(() => tableWidthMode.value === TABLE_WIDTH_MODE.MANUAL)
const emit = defineEmits<{ renameDevice: [ip: string] }>()

const { t } = useI18n()
const columns: ColumnDef<Connection>[] = [
  {
    // 「关闭」列:表头不写字,列里是 ConnectionActions(关闭 → 智能阻断)
    header: '',
    enableSorting: false,
    id: CONNECTIONS_TABLE_ACCESSOR_KEY.Close,
    cell: ({ row }) => h(ConnectionActions, { conn: row.original }),
  },
  {
    header: () => t(CONNECTIONS_TABLE_ACCESSOR_KEY.Type),
    id: CONNECTIONS_TABLE_ACCESSOR_KEY.Type,
    accessorFn: getNetworkTypeFromConnection,
  },
  {
    header: () => t(CONNECTIONS_TABLE_ACCESSOR_KEY.Process),
    id: CONNECTIONS_TABLE_ACCESSOR_KEY.Process,
    accessorFn: getProcessFromConnection,
  },
  {
    header: () => t('connectionTarget'),
    id: CONNECTIONS_TABLE_ACCESSOR_KEY.Host,
    accessorFn: getHostFromConnection,
    cell: ({ row, getValue }) =>
      h(
        LogLabel,
        { label: String(getValue()), address: row.original.metadata.fakeIP },
        { default: () => h(ConnectionTargetRoutingButton, { target: getConnectionRawHost(row.original), port: row.original.metadata.destinationPort }) },
      ),
  },
  {
    header: () => t(CONNECTIONS_TABLE_ACCESSOR_KEY.SniffHost),
    id: CONNECTIONS_TABLE_ACCESSOR_KEY.SniffHost,
    accessorFn: (original) => displayRewrittenDomain(original.metadata.sniffHost || '-'),
  },
  {
    header: () => t(CONNECTIONS_TABLE_ACCESSOR_KEY.Rule),
    id: CONNECTIONS_TABLE_ACCESSOR_KEY.Rule,
    accessorFn: (original) =>
      !original.rulePayload ? original.rule : `${original.rule}: ${original.rulePayload}`,
  },
  {
    header: () => t(CONNECTIONS_TABLE_ACCESSOR_KEY.Chains),
    id: CONNECTIONS_TABLE_ACCESSOR_KEY.Chains,
    accessorFn: getConnectionChainsString,
    cell: ({ row }) => h(ConnectionChain, { names: getConnectionChains(row.original) }),
  },
  {
    header: () => t(CONNECTIONS_TABLE_ACCESSOR_KEY.Outbound),
    id: CONNECTIONS_TABLE_ACCESSOR_KEY.Outbound,
    accessorFn: getConnectionOutboundString,
    cell: ({ row }) =>
      h(ConnectionChain, {
        names: getConnectionNodeChains(row.original),
        routingPolicy: getConnectionRoutingPolicy(row.original),
      }),
  },
  {
    header: () => t(CONNECTIONS_TABLE_ACCESSOR_KEY.ConnectTime),
    id: CONNECTIONS_TABLE_ACCESSOR_KEY.ConnectTime,
    accessorFn: (original) => fromNow(original.start),
  },
  {
    header: () => t(CONNECTIONS_TABLE_ACCESSOR_KEY.DlSpeed),
    id: CONNECTIONS_TABLE_ACCESSOR_KEY.DlSpeed,
    accessorFn: (original) => `${prettyBytesHelper(original.downloadSpeed)}/s`,
  },
  {
    header: () => t(CONNECTIONS_TABLE_ACCESSOR_KEY.UlSpeed),
    id: CONNECTIONS_TABLE_ACCESSOR_KEY.UlSpeed,
    accessorFn: (original) => `${prettyBytesHelper(original.uploadSpeed)}/s`,
  },
  {
    header: () => t(CONNECTIONS_TABLE_ACCESSOR_KEY.Download),
    id: CONNECTIONS_TABLE_ACCESSOR_KEY.Download,
    accessorFn: (original) => prettyBytesHelper(original.download),
  },
  {
    header: () => t(CONNECTIONS_TABLE_ACCESSOR_KEY.Upload),
    id: CONNECTIONS_TABLE_ACCESSOR_KEY.Upload,
    accessorFn: (original) => prettyBytesHelper(original.upload),
  },
  {
    header: () => t('connectionDevice'),
    id: CONNECTIONS_TABLE_ACCESSOR_KEY.SourceIP,
    accessorFn: (original) => getDeviceLabel(original.metadata.sourceIP),
    cell: ({ row }) => {
      const sourceIP = row.original.metadata.sourceIP
      return h(
        LogLabel,
        { label: getDeviceLabel(sourceIP), address: sourceIP || undefined },
        sourceIP
          ? { default: () => h(ConnectionDeviceRenameButton, { onRename: () => emit('renameDevice', sourceIP) }) }
          : undefined,
      )
    },
  },
  {
    header: () => t(CONNECTIONS_TABLE_ACCESSOR_KEY.SourcePort),
    id: CONNECTIONS_TABLE_ACCESSOR_KEY.SourcePort,
    accessorFn: (original) => original.metadata.sourcePort,
  },
  {
    header: () => t(CONNECTIONS_TABLE_ACCESSOR_KEY.Destination),
    id: CONNECTIONS_TABLE_ACCESSOR_KEY.Destination,
    accessorFn: getDestinationFromConnection,
  },
  {
    header: () => t(CONNECTIONS_TABLE_ACCESSOR_KEY.DestinationType),
    id: CONNECTIONS_TABLE_ACCESSOR_KEY.DestinationType,
    accessorFn: getDestinationTypeFromConnection,
  },
  {
    header: () => t(CONNECTIONS_TABLE_ACCESSOR_KEY.RemoteAddress),
    id: CONNECTIONS_TABLE_ACCESSOR_KEY.RemoteAddress,
    accessorFn: (original) => displayRewrittenDomain(original.metadata.remoteDestination || '-'),
  },
  {
    header: () => t(CONNECTIONS_TABLE_ACCESSOR_KEY.InboundUser),
    id: CONNECTIONS_TABLE_ACCESSOR_KEY.InboundUser,
    accessorFn: getInboundUserFromConnection,
  },
]

const columnPinning = useStorage<ColumnPinningState>('config/table-column-pinning', {
  left: [],
  right: [],
})

const tanstackTable = useVueTable({
  get data() {
    return renderConnections.value
  },
  columns,
  getRowId: (conn) => conn.id,
  // 排序不走 TanStack:顺序由全局排序项决定(组的顺序和组内连接的顺序都在 store 里排好)
  enableSorting: false,
  columnResizeMode: 'onChange',
  columnResizeDirection: 'ltr',
  state: {
    get columnOrder() {
      return [CONNECTIONS_TABLE_ACCESSOR_KEY.Close, ...connectionTableColumns.value]
    },
    get columnVisibility() {
      return {
        ...Object.fromEntries(
          Object.values(CONNECTIONS_TABLE_ACCESSOR_KEY).map((key) => [key, false]),
        ),
        ...Object.fromEntries(
          [
            // 「关闭」列固定在最左
            CONNECTIONS_TABLE_ACCESSOR_KEY.Close,
            ...connectionTableColumns.value,
          ].map((key) => [key, true]),
        ),
      }
    },
    get columnSizing() {
      return columnWidthMap.value
    },
    get columnPinning() {
      // 511:桌面端「关闭」列始终固定在左边;设置里存的 left 不含它
      const left = isMiddleScreen.value ? [] : (columnPinning.value.left ?? [])
      return { left: [CONNECTIONS_TABLE_ACCESSOR_KEY.Close, ...left.filter((id) => id !== CONNECTIONS_TABLE_ACCESSOR_KEY.Close)] }
    },
  },
  onColumnSizingChange: (updater) => {
    if (isFunction(updater)) {
      columnWidthMap.value = updater(columnWidthMap.value) as Record<
        CONNECTIONS_TABLE_ACCESSOR_KEY,
        number
      >
    } else {
      columnWidthMap.value = updater as Record<CONNECTIONS_TABLE_ACCESSOR_KEY, number>
    }
  },
  onColumnPinningChange: (updater) => {
    const next = isFunction(updater) ? updater(columnPinning.value) : updater
    columnPinning.value = {
      ...next,
      left: next.left?.filter((id) => id !== CONNECTIONS_TABLE_ACCESSOR_KEY.Close),
    }
  },
  getCoreRowModel: getCoreRowModel(),
})

const rowsById = computed(() => tanstackTable.getCoreRowModel().rowsById)

// 实际显示的列:固定在左边的在前,和表头 / 单元格的顺序一致
const visibleColumns = computed(() => [
  ...tanstackTable.getLeftVisibleLeafColumns(),
  ...tanstackTable.getCenterVisibleLeafColumns(),
])
// 组头里放名字的那一列:第一个不是「关闭」的列
const labelColumn = computed(() =>
  visibleColumns.value.find((column) => column.id !== CONNECTIONS_TABLE_ACCESSOR_KEY.Close),
)

// 组头里每个流量列显示的是组内合计
const METRIC_KEY: Partial<Record<string, 'downloadSpeed' | 'uploadSpeed' | 'download' | 'upload'>> =
  {
    [CONNECTIONS_TABLE_ACCESSOR_KEY.DlSpeed]: 'downloadSpeed',
    [CONNECTIONS_TABLE_ACCESSOR_KEY.UlSpeed]: 'uploadSpeed',
    [CONNECTIONS_TABLE_ACCESSOR_KEY.Download]: 'download',
    [CONNECTIONS_TABLE_ACCESSOR_KEY.Upload]: 'upload',
  }
const getMetricText = (group: ConnectionGroup, columnId: string) => {
  const key = METRIC_KEY[columnId]

  if (!key) return ''

  return prettyBytesHelper(group[key]) + (key.endsWith('Speed') ? '/s' : '')
}
const getMetricClass = (columnId: string) => ({
  'text-success': columnId === CONNECTIONS_TABLE_ACCESSOR_KEY.DlSpeed,
  'text-info': columnId === CONNECTIONS_TABLE_ACCESSOR_KEY.UlSpeed,
})

const inlineTabsSpan = computed(() => {
  if (isManualTable.value) return 0
  const rest = visibleColumns.value.slice(2)
  const index = rest.findIndex((column) => column.getIsPinned() || METRIC_KEY[column.id])
  return index < 0 ? rest.length : index
})
const rowItems = computed<TableItem[]>(() => {
  if (inlineTabsSpan.value > 0) return connectionGroupItems.value

  return connectionGroupItems.value.flatMap<TableItem>((item) =>
    item.kind === 'group' && item.expanded
      ? [
          { ...item, sectionKey: item.key },
          { kind: 'tabs', key: `tabs:${item.key}`, groupId: item.key, mode: item.subgroupMode, sectionKey: item.key },
        ]
      : [item],
  )
})

const parentRef = ref<HTMLElement | null>(null)
const headerRef = ref<HTMLElement | null>(null)
const headerHeight = ref(0)

useResizeObserver(headerRef, () => {
  headerHeight.value = headerRef.value?.offsetHeight ?? 0
})

const GROUP_ROW_SIZE = 52
const rowVirtualizerOptions = computed(() => {
  const list = rowItems.value

  return {
    count: list.length,
    getItemKey: (index: number) => list[index]?.key ?? index,
    getScrollElement: () => parentRef.value,
    estimateSize: () => GROUP_ROW_SIZE,
    overscan: 24,
  }
})

const rowVirtualizer = useVirtualizer(rowVirtualizerOptions)
const sectionKeyOf = (item: TableItem | undefined) => {
  if (!item) return undefined
  if (item.kind === 'connection') return item.sectionKey
  return item.sectionKey
}
const virtualItems = computed(() =>
  rowVirtualizer.value.getVirtualItems().flatMap((virtualRow) => {
    const item = rowItems.value[virtualRow.index]
    if (!item) return []
    const expanded = (item.kind === 'group' || item.kind === 'subgroup') && item.expanded
    const start = item.kind === 'group' && expanded
    const framed = start || ('sectionKey' in item && item.key !== item.sectionKey)
    const section = sectionKeyOf(item)
    return [
      {
        virtualRow,
        item,
        classes: {
          'table-group-expanded': expanded,
          'table-group-frame': framed,
          'table-group-start': start,
          'table-group-end': framed && section !== sectionKeyOf(rowItems.value[virtualRow.index + 1]),
        },
      },
    ]
  }),
)
// 虚拟列表只渲染可见的行,上下用两行空白撑出完整的滚动高度
const topSpacer = computed(() => virtualItems.value[0]?.virtualRow.start ?? 0)
const bottomSpacer = computed(() => {
  const last = virtualItems.value[virtualItems.value.length - 1]?.virtualRow

  return last ? Math.max(0, rowVirtualizer.value.getTotalSize() - last.end) : 0
})
const totalSize = computed(() => rowVirtualizer.value.getTotalSize() + headerHeight.value)

const sharedTableClass = computed(() => {
  return [
    'table rounded-none',
    isManualTable.value ? 'table-fixed' : 'table-auto connection-table-auto',
    sizeOfTable.value,
  ]
})
// 「关闭」列宽由按钮宽度决定(--connection-table-action-column),不跟列宽设置走
const CLOSE_COLUMN_WIDTH = 'var(--connection-table-action-column)'
const tableStyle = computed(() => {
  if (!isManualTable.value) {
    return { width: '100%' }
  }
  const dataWidth = visibleColumns.value
    .filter((column) => column.id !== CONNECTIONS_TABLE_ACCESSOR_KEY.Close)
    .reduce((total, column) => total + column.getSize(), 0)

  return {
    width: `calc(${CLOSE_COLUMN_WIDTH} + ${dataWidth}px)`,
  }
})
const getColumnStyle = (columnId: string, width: number) => {
  const column = tanstackTable.getColumn(columnId)
  const pinnedLeft = column?.getIsPinned?.() === 'left'
  const left = pinnedLeft
    ? columnId === CONNECTIONS_TABLE_ACCESSOR_KEY.Close
      ? '0'
      : CLOSE_COLUMN_WIDTH
    : undefined
  const size =
    columnId === CONNECTIONS_TABLE_ACCESSOR_KEY.Close
      ? CLOSE_COLUMN_WIDTH
      : isManualTable.value
        ? `${width}px`
        : undefined
  return {
    ...(left !== undefined ? { left } : {}),
    ...(size !== undefined ? { width: size, minWidth: size, maxWidth: size } : {}),
  }
}
// 自动列宽时:这几列吃掉剩余宽度,其它列收缩到刚好放下内容(速度 / 流量 / 时间等靠右挤在一起,与上游 v0.1.488 一致)
const FLEXIBLE_COLUMNS = new Set<string>([
  CONNECTIONS_TABLE_ACCESSOR_KEY.Outbound,
  CONNECTIONS_TABLE_ACCESSOR_KEY.Chains,
  CONNECTIONS_TABLE_ACCESSOR_KEY.Host,
  CONNECTIONS_TABLE_ACCESSOR_KEY.Destination,
  CONNECTIONS_TABLE_ACCESSOR_KEY.SniffHost,
  CONNECTIONS_TABLE_ACCESSOR_KEY.RemoteAddress,
])
const getColgroupStyle = (columnId: string, width: number) => {
  if (isManualTable.value || columnId === CONNECTIONS_TABLE_ACCESSOR_KEY.Close) {
    return {
      width:
        columnId === CONNECTIONS_TABLE_ACCESSOR_KEY.Close
          ? CLOSE_COLUMN_WIDTH
          : `${width}px`,
    }
  }

  return FLEXIBLE_COLUMNS.has(columnId) ? undefined : { width: '1px' }
}
// 有连接带「降级」按钮时,「关闭」列要放得下两个按钮
const hasExtraAction = computed(() =>
  renderConnections.value.some((conn) => conn.metadata.smartBlock === 'normal'),
)

const classMap = {
  [TABLE_SIZE.SMALL]: 'table-xs',
  [TABLE_SIZE.LARGE]: 'table-sm',
}
const sizeOfTable = computed(() => {
  return classMap[tableSize.value]
})

// 排序在工具栏的排序菜单里选(与上游 v0.1.488 一致),表头不再点击排序;
// 当前排序项对应的那一列表头上显示升 / 降序箭头
const sortColumnId = computed(() => SORT_TYPE_COLUMN[activeSortType.value])
const getAriaSort = (columnId: string) => {
  if (columnId !== sortColumnId.value) return undefined

  return activeSortDesc.value ? 'descending' : 'ascending'
}

const hasSelectedText = () => {
  return Boolean(window.getSelection?.()?.toString().trim())
}

const toggleItemWithAnchor = (item: GroupHeadItem, event?: MouseEvent) => {
  const header = headerRef.value?.offsetHeight ?? 40
  const restore = preserveRowPosition(
    {
      getScrollElement: () => parentRef.value,
      findIndexByKey: (key) => rowItems.value.findIndex((row) => row.key === key),
      getItemOffset: (index) => {
        const offset = rowVirtualizer.value.getOffsetForIndex(index, 'start')?.[0]
        return typeof offset === 'number' ? header + offset : undefined
      },
      getRowElement: (index) =>
        parentRef.value?.querySelector(`tbody tr[data-index="${index}"]`) ?? null,
      minTopOffset: header,
    },
    item.key,
    (event?.currentTarget as HTMLElement | null)?.closest('tr') ?? null,
  )
  toggleConnectionGroupItem(item)
  restore()
}

const handlerClickRow = (item: TableItem, event?: MouseEvent) => {
  if (item.kind === 'tabs') return
  if (item.kind === 'connection') {
    if (hasSelectedText()) return
    handlerInfo(item.connection)

    return
  }
  toggleItemWithAnchor(item, event)
}

const handlePinColumn = (column: Column<Connection, unknown>) => {
  if (column.getIsPinned() === 'left') {
    column.pin(false)
  } else {
    const currentPinning = columnPinning.value.left || []

    currentPinning.forEach((pinnedColumnId: string) => {
      if (pinnedColumnId !== column.id) {
        const pinnedColumn = tanstackTable.getColumn(pinnedColumnId)
        if (pinnedColumn) {
          pinnedColumn.pin(false)
        }
      }
    })
    column.pin('left')
  }
}

// 复制功能:统一走 helper/clipboard(http 下 navigator.clipboard 不可用时走兜底)
const copyToClipboard = async (text: string) => {
  const ok = await copyText(text)
  showNotification(
    ok
      ? { content: 'copySuccess', type: 'alert-success', timeout: 2000 }
      : { content: 'copyFailed', type: 'alert-error' },
  )
}

const handleCellRightClick = (
  event: MouseEvent,
  cell: { column: { id: string }; getValue: () => unknown },
) => {
  event.preventDefault()

  const cellValue =
    cell.column.id === CONNECTIONS_TABLE_ACCESSOR_KEY.SourceIP
      ? getDeviceLabel((cell as unknown as { row: { original: Connection } }).row?.original?.metadata?.sourceIP)
      : cell.getValue()

  if (cellValue && cellValue !== '-') {
    copyToClipboard(String(cellValue))
  }
}
</script>

<style>
th .resizer {
  @apply opacity-0;
}
th:hover .resizer {
  @apply opacity-100;
}

.connection-table-shell {
  --connection-table-button: calc(var(--size-field, 0.25rem) * 6);
  --connection-table-actions: var(--connection-table-button);
  --connection-table-action-column: calc(
    var(--connection-table-actions) + 2 * var(--app-card-space, 12px)
  );
}
.connection-table-shell.connection-table-extra-action {
  --connection-table-actions: calc(2 * var(--connection-table-button) + var(--spacing));
}

.connection-table-shell th,
.connection-table-shell td {
  font-size: var(--text-sm, 0.875rem);
  line-height: var(--text-sm--line-height, calc(1.25 / 0.875));
  padding-inline: var(--app-card-space, 12px);
  text-align: start;
  vertical-align: middle;
}

.connection-table-auto :is(.connection-table-cell-content, .connection-table-group-label) {
  width: max-content;
  max-width: min(15rem, 55cqw);
}
.connection-table-auto [data-column='host'] > .connection-table-cell-content {
  max-width: clamp(10rem, 30cqw, 32rem);
}
.connection-table-auto
  :is([data-column='outbound'], [data-column='chains'])
  > .connection-table-cell-content {
  max-width: clamp(14rem, 55cqw, 80rem);
}

/* 组头第一格的展开箭头与「关闭」按钮居中对齐 */
.connection-table-shell td:first-child > svg {
  margin-inline: calc((var(--connection-table-button) - 1rem) / 2) 0;
}

/* 自动列宽:单元格不换行,收缩列才能缩到刚好放下内容 */
.connection-table-auto :is(th, td) {
  white-space: nowrap;
}

.connection-table-shell thead th {
  border-bottom: 1px solid color-mix(in srgb, var(--color-base-300) 60%, transparent) !important;
}

/* 「关闭」列后面紧跟的第一个数据列贴着它,不再留左边距(与上游 v0.1.488 一致) */
.connection-table-shell :is(th, td):nth-child(2) {
  padding-inline-start: 0;
}

.connection-table-shell .connection-table-spacer td {
  padding: 0 !important;
  border: 0 !important;
}

.connection-table-shell td.connection-table-group-tabs {
  padding-block: 0.25rem;
}
</style>
