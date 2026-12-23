import ConnectionChain from '@/components/connections/ConnectionChain.vue'
import ConnectionActions from '@/components/connections/ConnectionActions.vue'
import ConnectionDeviceRenameButton from '@/components/connections/ConnectionDeviceRenameButton.vue'
import ConnectionTargetRoutingButton from '@/components/connections/ConnectionTargetRoutingButton.vue'
import LogLabel from '@/components/logs/LogLabel.vue'
import { useConnections } from '@/composables/connections'
import {
  CONNECTIONS_TABLE_ACCESSOR_KEY,
  TARGET_ROUTING_COLUMN,
  type ConnectionCardColumn,
  type ConnectionCardRow,
} from '@/constant'
import {
  getConnectionChains,
  getConnectionNodeChains,
  getConnectionRawHost,
  getConnectionRoutingPolicy,
  getDestinationFromConnection,
  getDestinationTypeFromConnection,
  getHostFromConnection,
  getInboundUserFromConnection,
  getNetworkTypeFromConnection,
  getProcessFromConnection,
} from '@/helper'
import { displayRewrittenDomain } from '@/helper/domainRewrite'
import { getDeviceLabel } from '@/helper/sourceip'
import { fromNow, isMiddleScreen, prettyBytesHelper } from '@/helper/utils'
import { connectionCardLines } from '@/store/settings'
import type { Connection } from '@/types'
import {
  ArrowDownCircleIcon,
  ArrowDownIcon,
  ArrowUpCircleIcon,
  ArrowUpIcon,
} from '@heroicons/vue/24/outline'
import { defineComponent } from 'vue'
import type { JSX } from 'vue/jsx-runtime'
import ProxyName from '../proxies/ProxyName.vue'

// 桌面端三列网格:左右两列按内容宽度(最宽 30%),中间一列占满剩余
const CARD_GRID_COLUMNS = 'grid-cols-[fit-content(30%)_minmax(0,1fr)_fit-content(30%)]'
const CARD_COLUMN_ALIGN = ['justify-start', 'justify-center', 'justify-end']

export default defineComponent<{
  conn: Connection
}>({
  props: {
    conn: Object,
  },
  name: 'ConnectionCard',
  emits: ['renameDevice'],
  setup(props, { emit }) {
    const { handlerInfo } = useConnections()

    return () => {
      const conn = props.conn
      const metadata = conn.metadata
      const routingPolicy = getConnectionRoutingPolicy(conn)
      const narrow = isMiddleScreen.value
      const componentMap: Record<ConnectionCardColumn, JSX.Element> = {
        [TARGET_ROUTING_COLUMN]: (
          <div class="min-w-0 truncate">
            {routingPolicy && (
              <ProxyName
                name={routingPolicy}
                class="inline-flex!"
                hideBandwidth
              />
            )}
          </div>
        ),
        [CONNECTIONS_TABLE_ACCESSOR_KEY.Host]: (
          <LogLabel
            class="text-main justify-end text-end"
            label={getHostFromConnection(conn)}
            address={metadata.fakeIP}
          >
            <ConnectionTargetRoutingButton target={getConnectionRawHost(conn)} port={metadata.destinationPort} />
          </LogLabel>
        ),
        [CONNECTIONS_TABLE_ACCESSOR_KEY.Destination]: (
          <span class="truncate">{getDestinationFromConnection(conn)}</span>
        ),
        [CONNECTIONS_TABLE_ACCESSOR_KEY.RemoteAddress]: (
          <span class="truncate">
            {displayRewrittenDomain(metadata.remoteDestination || '-')}
          </span>
        ),
        [CONNECTIONS_TABLE_ACCESSOR_KEY.SourceIP]: (
          <LogLabel
            label={getDeviceLabel(metadata.sourceIP)}
            address={metadata.sourceIP || undefined}
          >
            {metadata.sourceIP && (
              <ConnectionDeviceRenameButton
                onRename={() => emit('renameDevice', metadata.sourceIP)}
              />
            )}
          </LogLabel>
        ),
        [CONNECTIONS_TABLE_ACCESSOR_KEY.SourcePort]: (
          <span class="truncate">{metadata.sourcePort}</span>
        ),
        [CONNECTIONS_TABLE_ACCESSOR_KEY.SniffHost]: (
          <span class="truncate">{displayRewrittenDomain(metadata.sniffHost || '-')}</span>
        ),
        [CONNECTIONS_TABLE_ACCESSOR_KEY.Type]: (
          <span class="truncate">{getNetworkTypeFromConnection(conn)}</span>
        ),
        [CONNECTIONS_TABLE_ACCESSOR_KEY.Rule]: (
          <span class="truncate">
            {metadata ? (conn.rulePayload ? `${conn.rule}: ${conn.rulePayload}` : conn.rule || '') : ''}
          </span>
        ),
        [CONNECTIONS_TABLE_ACCESSOR_KEY.Process]: (
          <span class="truncate">{getProcessFromConnection(conn)}</span>
        ),
        [CONNECTIONS_TABLE_ACCESSOR_KEY.Chains]: (
          <ConnectionChain
            names={getConnectionChains(conn)}
            wrap={narrow}
          />
        ),
        [CONNECTIONS_TABLE_ACCESSOR_KEY.Outbound]: (
          <ConnectionChain
            names={getConnectionNodeChains(conn)}
            routingPolicy={routingPolicy}
            wrap={narrow}
          />
        ),
        [CONNECTIONS_TABLE_ACCESSOR_KEY.Download]: (
          <div class="flex items-center gap-1 text-xs whitespace-nowrap">
            {prettyBytesHelper(conn.download)}
            <ArrowDownIcon class="text-success h-3 w-3" />
          </div>
        ),
        [CONNECTIONS_TABLE_ACCESSOR_KEY.Upload]: (
          <div class="flex items-center gap-1 text-xs whitespace-nowrap">
            {prettyBytesHelper(conn.upload)}
            <ArrowUpIcon class="text-info h-3 w-3" />
          </div>
        ),
        [CONNECTIONS_TABLE_ACCESSOR_KEY.DlSpeed]: (
          <div class="text-success flex items-center gap-1 text-xs whitespace-nowrap tabular-nums">
            <ArrowDownCircleIcon
              class="size-4 shrink-0"
              aria-hidden="true"
            />
            {prettyBytesHelper(conn.downloadSpeed)}/s
          </div>
        ),
        [CONNECTIONS_TABLE_ACCESSOR_KEY.UlSpeed]: (
          <div class="text-info flex items-center gap-1 text-xs whitespace-nowrap tabular-nums">
            <ArrowUpCircleIcon
              class="size-4 shrink-0"
              aria-hidden="true"
            />
            {prettyBytesHelper(conn.uploadSpeed)}/s
          </div>
        ),
        [CONNECTIONS_TABLE_ACCESSOR_KEY.ConnectTime]: (
          <div class="truncate">{fromNow(conn.start)}</div>
        ),
        [CONNECTIONS_TABLE_ACCESSOR_KEY.DestinationType]: (
          <div class="truncate">{getDestinationTypeFromConnection(conn)}</div>
        ),
        [CONNECTIONS_TABLE_ACCESSOR_KEY.InboundUser]: (
          <div class="truncate">{getInboundUserFromConnection(conn)}</div>
        ),
      }

      // 每行固定三列;整行都是空的就跳过,全空时只显示目标
      const filledRows = connectionCardLines.value.filter((row) =>
        row.some((column) => column.length),
      )
      const rows: ConnectionCardRow[] = filledRows.length
        ? filledRows
        : [[[], [], [CONNECTIONS_TABLE_ACCESSOR_KEY.Host]]]

      return (
        <div
          class="app-card-inset bg-base-100 flex cursor-pointer items-center gap-[var(--app-card-space)]"
          onClick={() => handlerInfo(conn)}
        >
          <ConnectionActions conn={conn} />
          <div
            class={[
              'min-w-0 flex-1 gap-y-1',
              narrow ? 'flex flex-col' : ['grid gap-x-2', CARD_GRID_COLUMNS],
            ]}
          >
            {rows.map((row, rowIndex) => (
              <div
                key={rowIndex}
                class={[
                  'min-h-5 gap-2 text-sm',
                  narrow
                    ? 'flex items-center'
                    : [
                        'col-span-3 grid items-start supports-[grid-template-columns:subgrid]:grid-cols-subgrid',
                        CARD_GRID_COLUMNS,
                      ],
                ]}
              >
                {row.map((column, columnIndex) => {
                  const visible = column.filter(
                    (key) =>
                      key !== TARGET_ROUTING_COLUMN ||
                      (routingPolicy && !column.includes(CONNECTIONS_TABLE_ACCESSOR_KEY.Outbound)),
                  )
                  if (narrow && !visible.length) return null
                  const speedPair =
                    visible.length === 2 &&
                    visible.includes(CONNECTIONS_TABLE_ACCESSOR_KEY.DlSpeed) &&
                    visible.includes(CONNECTIONS_TABLE_ACCESSOR_KEY.UlSpeed)
                  return (
                    <div
                      key={columnIndex}
                      class={[
                        'flex min-w-0 items-center overflow-hidden',
                        CARD_COLUMN_ALIGN[columnIndex],
                        narrow && (speedPair ? 'flex-none' : 'flex-wrap'),
                        speedPair ? 'gap-x-2' : 'gap-x-1',
                        narrow && !speedPair && 'flex-auto',
                      ]}
                    >
                      {visible.map((key, index) => (
                        <div
                          key={key}
                          class="flex max-w-full min-w-0 items-center gap-1"
                        >
                          {index > 0 && !speedPair && (
                            <span
                              class="text-base-content/60"
                              aria-hidden="true"
                            >·</span>
                          )}
                          {componentMap[key]}
                        </div>
                      ))}
                    </div>
                  )
                })}
              </div>
            ))}
          </div>
        </div>
      )
    }
  },
})
