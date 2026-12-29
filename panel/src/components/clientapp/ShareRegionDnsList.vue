<template>
  <!-- 地区组的 DNS:直连 / 代理各一行(哪一侧 / 协议 / 地址 / 端口),每行能修改、删除;
       支持 UDP / TCP / DoT(tls);DoT 用域名时还要填 bootstrap DNS。 -->
  <div class="flex flex-col gap-2">
    <div class="flex items-center justify-between gap-2">
      <label
        v-if="!hideTitle"
        class="text-xs font-medium"
        >{{ $t('shareRegionsDnsTitle') }}</label
      >
      <div class="app-inline-gap ml-auto flex items-center">
        <button
          v-tip="$t('dnsUpstreamRestore')"
          type="button"
          class="btn btn-ghost btn-square btn-xs"
          :aria-label="$t('dnsUpstreamRestore')"
          @click="restoreOpen = true"
        >
          <ArrowUturnLeftIcon class="h-3.5 w-3.5" />
        </button>
        <button
          type="button"
          class="btn btn-ghost btn-xs"
          @click="openEditor(null)"
        >
          <PlusIcon class="h-3.5 w-3.5" />
          {{ $t('dnsUpstreamAdd') }}
        </button>
      </div>
    </div>

    <div class="border-base-content/10 divide-base-content/10 divide-y rounded-lg border px-3">
      <div
        v-for="row in rows"
        :key="row.key"
        class="flex items-center gap-2 py-2"
      >
        <span class="badge badge-sm shrink-0">{{ sideName(row.side) }}</span>
        <div class="flex min-w-0 flex-1 flex-wrap items-center gap-x-1.5 font-mono text-xs">
          <span
            v-if="!row.wan"
            class="text-base-content/60"
            >{{ protocolLabel(row.protocol) }}</span
          >
          <template v-if="row.wan">
            <span class="font-sans">{{ $t('shareRegionsDnsSystem') }}</span>
            <span class="text-base-content/50 truncate font-sans">{{
              $t('shareRegionsDnsSystemText')
            }}</span>
            <span
              v-if="row.side === 'proxy'"
              class="text-base-content/50 font-sans"
              >{{ $t('dnsUpstreamWanDirectTag') }}</span
            >
          </template>
          <span
            v-else
            class="truncate"
            >{{ row.server }}<span class="text-base-content/50">:{{ row.port }}</span></span
          >
          <span
            v-if="row.index > 0"
            class="text-base-content/50 font-sans"
            >{{ $t('dnsUpstreamBackupTag') }}</span
          >
        </div>
        <button
          type="button"
          class="btn btn-ghost btn-square btn-xs"
          :aria-label="$t('groupEdit')"
          @click="openEditor(row)"
        >
          <PencilSquareIcon class="h-4 w-4" />
        </button>
        <button
          v-tip="deleteBlocked(row) || $t('delete')"
          type="button"
          class="btn btn-ghost btn-square btn-xs hover:text-error"
          :disabled="!!deleteBlocked(row)"
          :aria-label="$t('delete')"
          @click="removeRow(row)"
        >
          <TrashIcon class="h-4 w-4" />
        </button>
      </div>
    </div>
    <p class="text-base-content/50 text-xs">{{ $t('shareRegionsDnsNote') }}</p>

    <!-- 恢复默认前确认一次 -->
    <DialogWrapper
      v-model="restoreOpen"
      :title="$t('dnsUpstreamRestore')"
    >
      <div class="flex flex-col gap-3">
        <p class="text-sm">{{ $t('shareRegionsDnsRestoreConfirm') }}</p>
        <div class="flex justify-end gap-2">
          <button
            type="button"
            class="btn btn-sm"
            @click="restoreOpen = false"
          >
            {{ $t('cancel') }}
          </button>
          <button
            type="button"
            class="btn btn-error btn-sm"
            @click="restoreDefaults"
          >
            {{ $t('confirm') }}
          </button>
        </div>
      </div>
    </DialogWrapper>

    <DialogWrapper
      v-model="editorOpen"
      :title="$t(editing ? 'dnsUpstreamEditTitle' : 'dnsUpstreamAddTitle')"
      box-class="w-full max-w-xl"
      modal-class="z-[1000]"
    >
      <div
        v-if="draft"
        class="flex flex-col gap-3 text-sm"
      >
        <div class="flex flex-col gap-1">
          <label class="text-xs font-medium">{{ $t('dnsUpstreamSide') }}</label>
          <div
            role="tablist"
            v-segmented
            class="tabs-box tabs tabs-xs w-fit"
          >
            <a
              v-for="s in SIDES"
              :key="s"
              role="tab"
              class="tab"
              :class="draft.side === s && 'tab-active'"
              @click="draft.side = s"
              >{{ sideName(s) }}</a
            >
          </div>
          <p class="text-base-content/50 text-xs">
            {{
              $t(draft.side === 'direct' ? 'shareRegionsDnsDirectNote' : 'shareRegionsDnsProxyNote')
            }}
          </p>
        </div>
        <div class="flex flex-col gap-1">
          <div
            role="tablist"
            v-segmented
            class="tabs-box tabs tabs-xs w-fit"
          >
            <a
              role="tab"
              class="tab"
              :class="!draft.wan && 'tab-active'"
              @click="draft.wan = false"
              >{{ $t('dnsUpstreamSourceIp') }}</a
            >
            <a
              role="tab"
              class="tab"
              :class="[draft.wan && 'tab-active', !wanAllowed(draft.side) && 'tab-disabled']"
              @click="wanAllowed(draft.side) && (draft.wan = true)"
              >{{ $t('shareRegionsDnsSystem') }}</a
            >
          </div>
          <template v-if="wanAllowed(draft.side)">
            <p
              v-if="draft.side === 'proxy' && draft.wan"
              class="text-base-content/50 text-xs"
            >
              {{ $t('shareRegionsDnsSystemProxyNote') }}
            </p>
          </template>
          <p
            v-else
            class="text-base-content/50 text-xs"
          >
            {{ $t('shareRegionsDnsSystemNotInCn') }}
          </p>
        </div>
        <div class="flex items-center gap-2">
          <select
            v-if="!draft.wan"
            :value="draft.protocol"
            class="select select-sm w-20 shrink-0"
            :aria-label="$t('dnsUpstreamProtocol')"
            @change="
              onProtocolSelect(($event.target as HTMLSelectElement).value as ShareDnsProtocol)
            "
          >
            <option value="udp">UDP</option>
            <option value="tcp">TCP</option>
            <option value="tls">DoT</option>
          </select>
          <span
            v-if="draft.wan"
            class="text-base-content/60 min-w-0 flex-1 truncate text-xs"
            >{{ $t('shareRegionsDnsSystemText') }}</span
          >
          <template v-else>
            <input
              v-model.trim="draft.server"
              type="text"
              class="input input-sm min-w-32 flex-1 font-mono"
              :class="{ 'input-error': draft.server && addressInvalid }"
              :placeholder="
                draft.protocol === 'tls'
                  ? 'dns.example.net'
                  : draft.side === 'direct'
                    ? '223.5.5.5'
                    : '1.1.1.1'
              "
              :aria-label="
                $t(draft.protocol === 'tls' ? 'dnsUpstreamDotHost' : 'dnsUpstreamSourceIp')
              "
              spellcheck="false"
              @change="onServerChange"
              @paste="onServerPaste"
            />
            <NumberStepper
              v-model="draft.port"
              :label="$t('dnsUpstreamPort')"
              :description="$t('dnsUpstreamPort')"
              :min="1"
              :max="65535"
              integer
            />
          </template>
        </div>

        <!-- DoT 用域名解析时,解析这个域名要用的 bootstrap DNS(IP 或系统 DNS) -->
        <div
          v-if="!draft.wan && showBootstrap"
          class="flex flex-col gap-1"
        >
          <div class="flex flex-col gap-1">
            <label class="text-xs font-medium">{{ $t('dnsUpstreamEncryptedBootstrap') }}</label>
            <div
              role="tablist"
              v-segmented
              class="tabs-box tabs tabs-xs w-fit"
            >
              <a
                role="tab"
                class="tab"
                :class="draft.bootstrap.server === WAN_UPSTREAM && 'tab-active'"
                @click="draft.bootstrap.server = WAN_UPSTREAM"
                >{{ $t('shareRegionsDnsSystem') }}</a
              >
              <a
                role="tab"
                class="tab"
                :class="draft.bootstrap.server !== WAN_UPSTREAM && 'tab-active'"
                @click="draft.bootstrap.server === WAN_UPSTREAM && (draft.bootstrap.server = '')"
                >{{ $t('dnsUpstreamSourceIp') }}</a
              >
            </div>
          </div>
          <p
            v-if="draft.bootstrap.server === WAN_UPSTREAM"
            class="text-base-content/50 text-xs"
          >
            {{ $t('shareRegionsDnsSystemText') }}
          </p>
          <div
            v-else
            class="flex items-center gap-2"
          >
            <select
              v-model="draft.bootstrap.protocol"
              class="select select-sm w-20 shrink-0"
              :aria-label="$t('dnsUpstreamProtocol')"
            >
              <option value="udp">UDP</option>
              <option value="tcp">TCP</option>
            </select>
            <input
              v-model.trim="draft.bootstrap.server"
              type="text"
              class="input input-sm min-w-32 flex-1 font-mono"
              :class="{ 'input-error': draft.bootstrap.server && !isDnsIp(draft.bootstrap.server) }"
              placeholder="223.5.5.5"
              :aria-label="$t('dnsUpstreamEncryptedBootstrap')"
              spellcheck="false"
            />
            <NumberStepper
              v-model="draft.bootstrap.port"
              :label="$t('dnsUpstreamPort')"
              :min="1"
              :max="65535"
              integer
            />
          </div>
        </div>
      </div>

      <template #footer>
        <button
          type="button"
          class="btn btn-sm"
          @click="editorOpen = false"
        >
          {{ $t('cancel') }}
        </button>
        <button
          type="button"
          class="btn btn-primary btn-sm"
          @click="saveEditor"
        >
          {{ $t('confirm') }}
        </button>
      </template>
    </DialogWrapper>
  </div>
</template>

<script setup lang="ts">
import type { OpenboxShareDnsBootstrap, OpenboxShareGroupDns } from '@/api/clientApp'
import DialogWrapper from '@/components/common/DialogWrapper.vue'
import NumberStepper from '@/components/common/NumberStepper.vue'
import {
  DEFAULT_DNS_PORT,
  DEFAULT_DOT_PORT,
  MAX_DNS_EXTRAS,
  WAN_UPSTREAM,
  defaultDnsPort,
  dnsUpstreamError,
  dnsUpstreamOut,
  hostPart,
  isDnsIp,
  isDnsPort,
  isDotHost,
  needsBootstrap,
  normalizeBootstrap,
  normalizeDnsUpstream,
  parseDoTAddress,
  regionDnsDefaults,
  type NormalizedDnsUpstream,
  type ShareDnsProtocol,
} from '@/constant/shareRegionDns'
import { showNotification } from '@/helper/notification'
import {
  ArrowUturnLeftIcon,
  PencilSquareIcon,
  PlusIcon,
  TrashIcon,
} from '@heroicons/vue/24/outline'
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'

type Side = 'direct' | 'proxy'
interface Upstream {
  side: Side
  wan: boolean
  server: string
  protocol: ShareDnsProtocol
  port: number
  bootstrap: OpenboxShareDnsBootstrap
}
interface Row extends Upstream {
  index: number
  key: string
}
type Draft = Upstream

const props = defineProps<{
  // 这一组含中国大陆:代理侧不能用系统 DNS(中国大陆的 DNS 对境外域名有污染)
  inCn: boolean
  // 嵌在地区组编辑弹窗的 DNS 页签里:不重复显示标题
  hideTitle?: boolean
}>()
const dns = defineModel<OpenboxShareGroupDns>({ required: true })

const { t } = useI18n()

const SIDES: Side[] = ['direct', 'proxy']

const sideName = (side: Side) => t(side === 'direct' ? 'dnsUpstreamDirect' : 'dnsUpstreamProxy')
const protocolLabel = (p: string) => (p === 'tls' ? 'DoT' : p.toUpperCase())
// 系统 DNS 只有直连能用;不含中国大陆的组代理侧也能用
const wanAllowed = (side: Side) => side === 'direct' || !props.inCn

const defaultBootstrap = () => normalizeBootstrap(undefined)

// ---- 档案 ⇄ 行
const readOne = (
  side: Side,
  server: unknown,
  protocol: unknown,
  port: unknown,
  bootstrapRaw: unknown,
): Upstream | null => {
  const rawServer = typeof server === 'string' ? server : ''
  const wan = rawServer === WAN_UPSTREAM
  if (!wan && !rawServer.trim()) return null
  const e = normalizeDnsUpstream(
    { wan, server: rawServer, protocol, port, bootstrap: bootstrapRaw },
    side,
  )
  return {
    side,
    wan,
    server: wan ? '' : e.server,
    protocol: e.protocol,
    port: e.port,
    bootstrap: e.bootstrap,
  }
}
const sideRows = (side: Side): Row[] => {
  const d = dns.value as unknown as Record<string, unknown>
  const main =
    side === 'direct'
      ? readOne(side, d.direct, d.directProtocol, d.directPort, d.directBootstrap)
      : readOne(side, d.proxy, d.proxyProtocol, d.proxyPort, d.proxyBootstrap)
  const extrasRaw = (side === 'direct' ? d.directExtras : d.proxyExtras) as
    | Array<Record<string, unknown>>
    | undefined
  const extras = (Array.isArray(extrasRaw) ? extrasRaw : [])
    .slice(0, MAX_DNS_EXTRAS)
    .map((x) => readOne(side, x?.server, x?.protocol, x?.port, x?.bootstrap))
  return [main, ...extras]
    .filter((x): x is Upstream => !!x)
    .map((x, index) => ({ ...x, index, key: `${side}-${index}` }))
}
const rows = computed<Row[]>(() => [...sideRows('direct'), ...sideRows('proxy')])
const countOf = (side: Side) => rows.value.filter((r) => r.side === side).length

const write = (list: Upstream[]) => {
  const out: Record<string, unknown> = {}
  for (const side of SIDES) {
    const own = list.filter((r) => r.side === side)
    const [main, ...extras] = own.length
      ? own
      : [
          {
            side,
            wan: true,
            server: '',
            protocol: 'udp' as ShareDnsProtocol,
            port: DEFAULT_DNS_PORT,
            bootstrap: defaultBootstrap(),
          },
        ]
    const m = dnsUpstreamOut(normalizeDnsUpstream(main, side))
    const ex = extras
      .slice(0, MAX_DNS_EXTRAS)
      .map((x) => dnsUpstreamOut(normalizeDnsUpstream(x, side)))
    if (side === 'direct') {
      Object.assign(out, {
        direct: m.server,
        directProtocol: m.protocol,
        directPort: m.port,
        directExtras: ex,
      })
      if ('bootstrap' in m && m.bootstrap) out.directBootstrap = m.bootstrap
    } else {
      Object.assign(out, {
        proxy: m.server,
        proxyProtocol: m.protocol,
        proxyPort: m.port,
        proxyExtras: ex,
      })
      if ('bootstrap' in m && m.bootstrap) out.proxyBootstrap = m.bootstrap
    }
  }
  dns.value = out as unknown as OpenboxShareGroupDns
}

// ---- 删除:不能删光;含中国大陆的组代理 DNS 至少留一个,别的一侧删光了改用系统 DNS
const deleteBlocked = (r: Row) => {
  if (countOf(r.side) > 1) return ''
  if (wanAllowed(r.side)) return r.wan ? t('shareRegionsDnsSystemLast') : ''
  return t('shareRegionsDnsLastOne')
}
const removeRow = (r: Row) => {
  if (deleteBlocked(r)) return
  write(rows.value.filter((x) => x.key !== r.key))
}

// ---- 恢复默认:按这一组含不含中国大陆
const restoreOpen = ref(false)
const restoreDefaults = () => {
  dns.value = regionDnsDefaults(props.inCn ? 'cn' : 'intl')
  restoreOpen.value = false
}

// ---- 添加 / 修改
const editorOpen = ref(false)
const editing = ref<Row | null>(null)
const draft = ref<Draft | null>(null)
const normalizedDraft = computed<NormalizedDnsUpstream | null>(() =>
  draft.value ? normalizeDnsUpstream(draft.value, draft.value.side) : null,
)
const showBootstrap = computed(
  () =>
    !!draft.value &&
    !draft.value.wan &&
    !!normalizedDraft.value &&
    needsBootstrap(normalizedDraft.value),
)
// 地址/端口这一行自身是否合法(不含 bootstrap);用于输入框红框
const addressInvalid = computed(() => {
  const d = draft.value
  if (!d || d.wan) return false
  const e = normalizedDraft.value
  if (!e) return false
  if (e.protocol === 'tls') {
    const parsed = parseDoTAddress(d.server, e.port)
    const ok = parsed !== null || (e.server !== WAN_UPSTREAM && isDotHost(hostPart(e.server)))
    if (!ok) return true
  } else if (!isDnsIp(e.server)) {
    return true
  }
  return !isDnsPort(e.port)
})

const openEditor = (row: Row | null) => {
  editing.value = row
  draft.value = row
    ? {
        side: row.side,
        wan: row.wan,
        server: row.server,
        protocol: row.protocol,
        port: row.port,
        bootstrap: normalizeBootstrap(row.bootstrap),
      }
    : {
        side: 'proxy',
        wan: false,
        server: '',
        protocol: 'tcp',
        port: DEFAULT_DNS_PORT,
        bootstrap: defaultBootstrap(),
      }
  editorOpen.value = true
}

const onProtocolSelect = (next: ShareDnsProtocol) => {
  const d = draft.value
  if (!d) return
  if (d.port === defaultDnsPort(d.protocol)) d.port = defaultDnsPort(next)
  d.protocol = next
}

// 输入/粘贴 tls:// 地址:自动切到 DoT 并拆出主机与端口(对齐 511 osIndexForDurableT83)
const applyServerInput = (value: string): boolean => {
  const d = draft.value
  if (!d) return false
  const trimmed = String(value ?? '').trim()
  if (/^tls:\/\//i.test(trimmed)) {
    const fallback = d.protocol === 'tls' && isDnsPort(d.port) ? d.port : DEFAULT_DOT_PORT
    const parsed = parseDoTAddress(trimmed, fallback)
    if (parsed) {
      d.protocol = 'tls'
      d.server = parsed.server
      d.port = parsed.port
      return true
    }
  }
  return false
}
const onServerChange = () => {
  const d = draft.value
  if (!d) return
  applyServerInput(d.server)
}
const onServerPaste = (e: ClipboardEvent) => {
  const d = draft.value
  if (!d) return
  const text = e.clipboardData?.getData('text') ?? ''
  if (/^tls:\/\//i.test(text.trim())) {
    const fallback = d.protocol === 'tls' && isDnsPort(d.port) ? d.port : DEFAULT_DOT_PORT
    const parsed = parseDoTAddress(text.trim(), fallback)
    if (parsed) {
      e.preventDefault()
      d.protocol = 'tls'
      d.server = parsed.server
      d.port = parsed.port
    }
  }
}

const notifyError = (content: string, params?: Record<string, string>) =>
  showNotification({ content, params, key: 'share-region-dns-error', type: 'alert-error' })

const saveEditor = () => {
  const d = draft.value
  if (!d) return
  const err = dnsUpstreamError(d, d.side)
  if (err) {
    notifyError(err)
    return
  }
  if (d.wan && !wanAllowed(d.side)) {
    notifyError('shareRegionsDnsSystemNotInCn')
    return
  }
  const e = normalizeDnsUpstream(d, d.side)
  const current = editing.value
  // 把这一条从原来那一侧挪走以后,原来那一侧不能空(含中国大陆的组代理 DNS)
  if (
    current &&
    current.side !== d.side &&
    !wanAllowed(current.side) &&
    countOf(current.side) <= 1
  ) {
    notifyError('shareRegionsDnsLastOne')
    return
  }
  const duplicate = rows.value
    .filter((r) => r.key !== current?.key && r.side === d.side)
    .some((r) => {
      if (d.wan || r.wan) return d.wan && r.wan
      if (e.protocol === 'tls' || r.protocol === 'tls') {
        return (
          r.protocol === e.protocol &&
          r.port === e.port &&
          r.server.toLowerCase() === e.server.toLowerCase()
        )
      }
      return r.server === e.server
    })
  if (duplicate) {
    notifyError('dnsUpstreamExtraDuplicate')
    return
  }
  if ((!current || current.side !== d.side) && countOf(d.side) > MAX_DNS_EXTRAS) {
    notifyError('dnsUpstreamTooMany', { max: String(MAX_DNS_EXTRAS + 1) })
    return
  }
  const next: Upstream = {
    side: d.side,
    wan: d.wan,
    server: d.wan ? '' : e.server,
    protocol: e.protocol,
    port: e.port,
    bootstrap: normalizeBootstrap(d.bootstrap),
  }
  const list = current
    ? rows.value.map((r) => (r.key === current.key ? next : r))
    : [...rows.value, next]
  write([...list.filter((r) => r.side === 'direct'), ...list.filter((r) => r.side === 'proxy')])
  editorOpen.value = false
}
</script>
