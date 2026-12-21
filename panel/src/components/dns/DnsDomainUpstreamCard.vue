<template>
  <!-- 指定域名 DNS:为特定域名 / 通配子域指定直连上游。规则存在档案 dns.domainUpstreams 里,布局与 DNS 重写卡统一 -->
  <div class="card bg-base-100 border-base-300/60 border">
    <div class="card-body gap-3 p-4 text-sm">
      <div class="flex flex-col gap-1">
        <div class="flex flex-wrap items-center justify-between gap-2">
          <div class="flex flex-wrap items-center gap-2">
            <h2 class="text-base font-semibold">{{ $t('dnsDomainUpstreamTitle') }}</h2>
            <input
              type="checkbox"
              class="toggle toggle-sm shrink-0"
              :aria-label="$t('dnsDomainUpstreamTitle')"
              :checked="enabled"
              :disabled="saving || busy"
              @change="toggleMaster"
            >
            <span
              class="badge badge-sm"
              :class="enabledBadge.cls"
            >{{ $t(enabledBadge.key) }}</span>
          </div>
          <button
            v-tip="$t('dnsDomainUpstreamAdd')"
            type="button"
            class="btn btn-primary btn-sm btn-square shrink-0"
            :disabled="saving || busy"
            :aria-label="$t('dnsDomainUpstreamAdd')"
            @click="openEditor(null)"
          >
            <PlusIcon class="h-4 w-4" />
          </button>
        </div>
        <p class="text-base-content/60 text-xs leading-relaxed">{{ $t('dnsDomainUpstreamDescription') }}</p>
      </div>

      <p
        v-if="!rules.length"
        class="text-base-content/50 text-xs"
      >{{ $t('dnsDomainUpstreamEmpty') }}</p>
      <div
        v-else
        class="divide-base-content/10 divide-y"
      >
        <div
          v-for="rule in rules"
          :key="rule.id"
          class="flex items-center gap-2 py-2 first:pt-0 last:pb-0"
          :class="rule.enabled === false && 'opacity-50'"
        >
          <input
            type="checkbox"
            class="toggle toggle-sm shrink-0"
            :checked="rule.enabled !== false"
            :disabled="saving"
            @change="toggleRule(rule, ($event.target as HTMLInputElement).checked)"
          >
          <div class="flex min-w-0 flex-1 flex-col gap-0.5">
            <div class="flex min-w-0 flex-wrap items-center gap-x-1.5 gap-y-0.5 font-mono text-xs">
              <span class="badge badge-xs badge-ghost shrink-0 font-sans">{{ $t(matchTypeLabelKey(rule)) }}</span>
              <span
                class="truncate"
                :title="(rule.domains ?? []).join(', ')"
              >{{ domainText(rule) }}</span>
              <span
                v-if="(rule.domains ?? []).length > 2"
                class="badge badge-xs shrink-0"
                :title="(rule.domains ?? []).join(', ')"
              >{{ $t('dnsDomainUpstreamMoreDomains', { count: (rule.domains ?? []).length - 2 }) }}</span>
              <span class="text-base-content/50">→</span>
              <span
                class="truncate"
                :title="serverText(rule)"
              >{{ serverText(rule) }}</span>
            </div>
            <p
              v-if="rule.note"
              class="text-base-content/50 truncate text-xs"
            >{{ rule.note }}</p>
          </div>
          <button
            type="button"
            class="btn btn-ghost btn-square btn-xs"
            :disabled="saving"
            :aria-label="$t('groupEdit')"
            @click="openEditor(rule)"
          >
            <PencilSquareIcon class="h-4 w-4" />
          </button>
          <button
            type="button"
            class="btn btn-ghost btn-square btn-xs hover:text-error"
            :disabled="saving"
            :aria-label="$t('delete')"
            @click="askDelete(rule)"
          >
            <TrashIcon class="h-4 w-4" />
          </button>
        </div>
      </div>
    </div>

    <DialogWrapper
      v-model="showEditor"
      :title="$t(editing ? 'dnsDomainUpstreamEditTitle' : 'dnsDomainUpstreamAddTitle')"
      box-class="w-full max-w-2xl"
    >
      <div
        v-if="draft"
        class="app-card-gap flex flex-col text-sm"
      >
        <div class="flex flex-col gap-1">
          <label class="text-xs font-medium">{{ $t('dnsDomainUpstreamDomains') }}</label>
          <!-- 与上游一致:域名类型下拉(w-32)和域名标签输入在同一行,标签输入走公共 TagInput -->
          <div class="flex items-start gap-1.5">
            <select
              v-model="draft.matchType"
              class="select select-sm w-32 shrink-0"
              :aria-label="$t('dnsDomainUpstreamMatchType')"
            >
              <option value="domain">{{ $t('routingPolicyDomain') }}</option>
              <option value="domainSuffix">{{ $t('routingPolicyDomainSuffix') }}</option>
            </select>
            <div class="min-w-0 flex-1">
              <TagInput
                ref="domainsInput"
                v-model="draft.domains"
                v-model:pending="domainsPending"
                unique
                :separator="DOMAIN_SEPARATOR"
                :label="$t('dnsDomainUpstreamDomains')"
                :placeholder="draft.matchType === 'domain' ? $t('dnsDomainUpstreamDomainPlaceholder') : $t('dnsDomainUpstreamSuffixPlaceholder')"
              />
            </div>
          </div>
          <p class="text-base-content/50 text-xs">
            {{ $t(draft.matchType === 'domain' ? 'dnsDomainUpstreamDomainHint' : 'dnsDomainUpstreamSuffixHint') }}
          </p>
        </div>
        <div class="flex flex-col gap-1">
          <div class="flex items-center justify-between gap-2">
            <label class="text-xs font-medium">{{ $t('dnsDomainUpstreamServer') }}</label>
          </div>
          <div class="flex flex-col gap-2">
            <div class="flex items-start gap-2">
              <div class="flex min-w-0 flex-1 flex-wrap items-center gap-2">
                <DnsProtocolSelect v-model="draft.protocol" />
                <input
                  v-model.trim="draft.server"
                  data-domain-dns-server
                  type="text"
                  class="input input-sm min-w-32 flex-1 font-mono"
                  :aria-label="$t(draft.protocol === 'https' ? 'dnsUpstreamDohHost' : draft.protocol === 'tls' ? 'dnsUpstreamDotHost' : 'subscriptionNodeDnsIpPlaceholder')"
                  :placeholder="serverPlaceholder"
                  autocomplete="off"
                  spellcheck="false"
                  @input="onServerInput"
                  @blur="onServerBlur"
                >
                <NumberStepper
                  v-model="draft.port"
                  :label="$t('port')"
                  :min="1"
                  :max="65535"
                  integer
                />
                <!-- DoT / DoH 的地址是域名时,另填解析这个域名用的 DNS(IP) -->
                <input
                  v-if="showBootstrap"
                  v-model.trim="draft.bootstrapServer"
                  type="text"
                  class="input input-sm w-full font-mono sm:w-40"
                  :placeholder="$t('dnsUpstreamEncryptedBootstrap')"
                  :aria-label="$t('dnsUpstreamEncryptedBootstrap')"
                  autocomplete="off"
                  spellcheck="false"
                >
              </div>
            </div>
          </div>
          <p class="text-base-content/50 text-xs">{{ $t('dnsDomainUpstreamServerHint') }}</p>
        </div>
        <div class="flex flex-col gap-1">
          <label class="text-xs font-medium">{{ $t('dnsDomainUpstreamNote') }}</label>
          <input
            v-model="draft.note"
            type="text"
            class="input input-sm w-full"
            maxlength="200"
            :placeholder="$t('dnsDomainUpstreamNotePlaceholder')"
          >
        </div>
      </div>
      <template #footer>
        <div class="flex gap-2">
          <button
            type="button"
            class="btn btn-sm"
            @click="showEditor = false"
          >
            {{ $t('cancel') }}
          </button>
          <button
            type="button"
            class="btn btn-primary btn-sm"
            :disabled="saving"
            @click="saveDraft"
          >
            <span
              v-if="saving"
              class="loading loading-spinner loading-xs"
            />
            {{ $t('subscriptionSave') }}
          </button>
        </div>
      </template>
    </DialogWrapper>

    <DialogWrapper
      v-model="showDelete"
      :title="$t('dnsDomainUpstreamDeleteTitle')"
    >
      <div class="flex flex-col gap-4">
        <p class="text-sm">{{ $t('dnsDomainUpstreamDeleteConfirm', { domain: pendingDelete ? domainText(pendingDelete) : '' }) }}</p>
      </div>
      <template #footer>
        <button
          type="button"
          class="btn btn-sm"
          @click="showDelete = false"
        >
          {{ $t('cancel') }}
        </button>
        <button
          type="button"
          class="btn btn-error btn-sm"
          :disabled="saving"
          @click="confirmDelete"
        >
          <span
            v-if="saving"
            class="loading loading-spinner loading-xs"
          />
          {{ $t('delete') }}
        </button>
      </template>
    </DialogWrapper>
  </div>
</template>

<script setup lang="ts">
import type { OpenboxDnsBootstrap, OpenboxDnsDomainUpstreamRule, OpenboxProfile } from '@/api/openbox'
import DialogWrapper from '@/components/common/DialogWrapper.vue'
import DnsProtocolSelect from '@/components/common/DnsProtocolSelect.vue'
import NumberStepper from '@/components/common/NumberStepper.vue'
import TagInput from '@/components/common/TagInput.vue'
import { refreshServiceStatus, serviceStatus } from '@/composables/kernelService'
import { dnsDefaultPort, dnsProtocolName, isDnsHost, isDnsIp } from '@/helper/dnsProtocol'
import {
  dohUrl,
  isValidPort,
  needsDnsBootstrap,
  parseDohInput,
  parseDohUrl,
  parseDotInput,
  parseEndpointUrl,
  parseTlsUrl,
  resolveDohEndpoint,
  stripBrackets,
  type DohPath,
} from '@/helper/dohAddress'
import { dismissNotification, showNotification } from '@/helper/notification'
import { PencilSquareIcon, PlusIcon, TrashIcon } from '@heroicons/vue/24/outline'
import { useI18n } from 'vue-i18n'
import { computed, nextTick, ref, watch } from 'vue'

const props = defineProps<{
  profile: OpenboxProfile
  patchProfile: (patch: Record<string, unknown>) => Promise<OpenboxProfile>
  patchProfileWithResult?: (patch: Record<string, unknown>) => Promise<{ profile: OpenboxProfile; applied?: { pendingRestart?: { pending: boolean; reasons?: string[]; details?: string[] } } }>
  busy?: boolean
}>()

// 单条规则的域名上限,与上游面板一致
const MAX_DOMAINS = 64
// 域名之间可以写逗号、顿号、空格或换行(与上游同一个口径,提示文案也是这么写的)
const DOMAIN_SEPARATOR = /[,，、\s]+/
const rules = computed<OpenboxDnsDomainUpstreamRule[]>(() => props.profile.dns?.domainUpstreams?.rules ?? [])
// 总开关:上游用的是 `enabled === true`(不是 `!== false`)——档案里没有这个键(null)时算**关闭**,
// 面板显示「已关闭」。写成 `!== false` 会把「没配过」当成「已启用(无规则)」,与上游不一致。
const enabled = computed(() => props.profile.dns?.domainUpstreams?.enabled === true)
const saving = ref(false)

// 生效状态徽标(对齐上游 511):不只看档案里的开关,还要看内核此刻的状态与是否有启用规则。
// 优先级与上游一致:
//   1. 内核在跑且「指定域名 DNS」属于待重启变更 → 「待重启生效」(warning)
//   2. 开关关着 → dfDisabled
//   3. 开关开着但内核没在跑 → 「未运行」
//   4. 开关开着且有启用的规则 → 有服务状态时 dfEnabled,否则 dnsDomainUpstreamBadgeEnabled
//   5. 开关开着但一条启用的规则都没有 → 「已启用(无规则)」
const hasEnabledRule = computed(() => rules.value.some((r) => r.enabled !== false))
const pendingDomainUpstream = (pending?: { pending?: boolean; details?: string[]; reasons?: string[] } | null) => {
  if (!pending?.pending) return false
  const details = pending.details || []
  return details.length > 0 ? details.includes('dns_domain_upstreams') : (pending.reasons || []).includes('dns')
}
const enabledBadge = computed<{ key: string; cls: string }>(() => {
  const st = serviceStatus.value
  if (st?.core?.running && pendingDomainUpstream(st.pendingRestart)) {
    return { key: 'dnsDomainUpstreamBadgePendingRestart', cls: 'badge-warning' }
  }
  if (!enabled.value) return { key: 'dfDisabled', cls: '' }
  if (st && !st.core?.running) {
    return { key: 'dnsDomainUpstreamBadgeStopped', cls: '' }
  }
  if (hasEnabledRule.value) {
    return st ? { key: 'dfEnabled', cls: 'badge-success' } : { key: 'dnsDomainUpstreamBadgeEnabled', cls: '' }
  }
  return { key: 'dnsDomainUpstreamBadgeNoRules', cls: '' }
})

const { t } = useI18n()
const domainText = (rule: OpenboxDnsDomainUpstreamRule) => (rule.domains ?? []).slice(0, 2).join(', ')
const matchTypeLabelKey = (rule: OpenboxDnsDomainUpstreamRule) =>
  rule.matchType === 'domainSuffix' || (!rule.matchType && (rule.domains ?? []).some((d) => d.startsWith('*.')))
    ? 'routingPolicyDomainSuffix'
    : 'routingPolicyDomain'
const serverText = (rule: OpenboxDnsDomainUpstreamRule) => {
  const protocol = (rule.protocol || (rule.server?.startsWith('https://') ? 'https' : rule.server?.startsWith('tls://') ? 'tls' : 'udp')) as Draft['protocol']
  const label = dnsProtocolName(protocol)
  const port = isValidPort(rule.port) ? rule.port : dnsDefaultPort(protocol)
  if (protocol === 'https') return `${label} ${rule.server}`
  const host = (rule.server ?? '').includes(':') && !rule.server.startsWith('[') ? `[${rule.server}]` : rule.server
  return port === dnsDefaultPort(protocol) && protocol === 'udp' ? `${label} ${host}` : `${label} ${host}:${port}`
}

const notifySaveError = (err: unknown) =>
  showNotification({
    content: 'routingSaveFailed',
    params: { message: err instanceof Error ? err.message : String(err) },
    key: 'dns-domain-upstream-save',
    type: 'alert-error',
  })
const notifyValidate = (content: string, params?: Record<string, string>) =>
  showNotification({ content, ...(params ? { params } : {}), key: 'dns-domain-upstream-validate', type: 'alert-error' })

// 整份 rules 一次写回(数组整体替换);服务端校验不过会报错回来
const persist = async (next: OpenboxDnsDomainUpstreamRule[], nextEnabled = enabled.value) => {
  saving.value = true
  try {
    const patch = { dns: { domainUpstreams: { enabled: nextEnabled, rules: next } } }
    let applied: { pendingRestart?: { pending: boolean; reasons?: string[]; details?: string[] } } | undefined
    if (props.patchProfileWithResult) {
      applied = (await props.patchProfileWithResult(patch)).applied
    } else {
      await props.patchProfile(patch)
    }
    if (applied?.pendingRestart) {
      if (serviceStatus.value) {
        serviceStatus.value = { ...serviceStatus.value, pendingRestart: applied.pendingRestart as typeof serviceStatus.value.pendingRestart }
      } else {
        void refreshServiceStatus()
      }
    }
    const st = serviceStatus.value
    const running = st ? st.core.running : true
    const pending = applied?.pendingRestart
      ? pendingDomainUpstream(applied.pendingRestart)
      : !!st?.core?.running && pendingDomainUpstream(st?.pendingRestart)
    if (running && pending) {
      dismissNotification('dns-domain-upstream-save')
      showNotification({ content: 'dnsDomainUpstreamSavedRestart', key: 'restart-pending', type: 'alert-warning', timeout: 8000 })
    } else {
      if (applied?.pendingRestart && !applied.pendingRestart.pending) dismissNotification('restart-pending')
      showNotification({ content: 'dnsDomainUpstreamSaved', key: 'dns-domain-upstream-save', type: 'alert-success' })
    }
    return true
  } catch (err) {
    notifySaveError(err)
    return false
  } finally {
    saving.value = false
  }
}

const toggleRule = (rule: OpenboxDnsDomainUpstreamRule, on: boolean) =>
  persist(rules.value.map((r) => (r.id === rule.id ? { ...r, enabled: on } : r)))
const toggleMaster = (event: Event) => persist(rules.value, (event.target as HTMLInputElement).checked)

// ---- 编辑弹窗 ----
interface Draft {
  id: string
  matchType: 'domain' | 'domainSuffix'
  domains: string[]
  server: string
  protocol: 'udp' | 'tcp' | 'tls' | 'https'
  port: number
  // DoH 地址里的路径,保存时原样带回
  dohPath?: DohPath
  // DoT / DoH 的地址是域名时,解析这个域名用的 DNS(引导 DNS)
  bootstrapProtocol: 'udp' | 'tcp'
  bootstrapServer: string
  bootstrapPort: number
  origBootstrapServer: string
  note: string
}
const MAX_RULES = 200
const showEditor = ref(false)
const editing = ref<OpenboxDnsDomainUpstreamRule | null>(null)
const draft = ref<Draft | null>(null)
// 域名标签输入:还没回车提交的那半行文字放在 pending 里,保存前由 commit() 收进标签
const domainsInput = ref<InstanceType<typeof TagInput> | null>(null)
const domainsPending = ref('')
// 打开弹窗 / 粘贴整条地址时,程序自己改了协议:这时协议变化不该再触发「换默认端口」
let syncing = false
const releaseSync = () => {
  void nextTick(() => {
    syncing = false
  })
}

const openEditor = (rule: OpenboxDnsDomainUpstreamRule | null) => {
  editing.value = rule
  const protocol = (rule?.protocol || (rule?.server?.startsWith('https://') ? 'https' : rule?.server?.startsWith('tls://') ? 'tls' : 'udp')) as Draft['protocol']
  const bootstrap = rule?.bootstrap
  const bootstrapServer = bootstrap?.server && bootstrap.server !== 'wan' ? stripBrackets(bootstrap.server).toLowerCase() : ''
  const allSuffix = !!(rule?.domains?.length && rule.domains.every((x) => x.startsWith('*.')))
  const matchType: Draft['matchType'] = rule?.matchType === 'domain' || rule?.matchType === 'domainSuffix' ? rule.matchType : allSuffix ? 'domainSuffix' : 'domain'
  syncing = true
  draft.value = {
    id: rule?.id || '',
    matchType,
    domains: rule ? rule.domains.map((x) => (matchType === 'domainSuffix' ? x.replace(/^\*\./, '') : x)) : [],
    protocol,
    server: rule?.server || '',
    port: isValidPort(rule?.port) ? rule.port : dnsDefaultPort(protocol),
    dohPath: protocol === 'https' && rule?.server ? parseDohUrl(rule.server)?.dohPath : undefined,
    bootstrapProtocol: bootstrap?.protocol === 'tcp' ? 'tcp' : 'udp',
    bootstrapServer,
    bootstrapPort: isValidPort(bootstrap?.port) ? bootstrap.port : 53,
    origBootstrapServer: bootstrapServer,
    note: rule?.note || '',
  }
  domainsPending.value = ''
  showEditor.value = true
  releaseSync()
}

// 换协议:框里是另一种协议的完整地址就拆成主机;端口还是上一个协议的默认值(或不合法)就换成新协议的默认值
watch(
  () => draft.value?.protocol,
  (next, prev) => {
    const d = draft.value
    if (syncing || !d || !next || !prev || next === prev) return
    const text = d.server.trim()
    if (next !== 'https' && /^https:\/\//i.test(text)) {
      const doh = parseDohUrl(text)
      if (doh) {
        d.dohPath = doh.dohPath
        d.server = doh.server
      }
    } else if (next !== 'tls' && /^tls:\/\//i.test(text)) {
      const dot = parseTlsUrl(text, Number(d.port))
      if (dot) d.server = dot.server
    }
    if (d.port === dnsDefaultPort(prev) || !isValidPort(d.port)) d.port = dnsDefaultPort(next)
  },
)

const serverPlaceholder = computed(() => {
  const protocol = draft.value?.protocol || 'udp'
  return protocol === 'https' || protocol === 'tls' ? 'dns.example.net' : t('subscriptionNodeDnsIpPlaceholder')
})
const showBootstrap = computed(() => {
  const d = draft.value
  return d ? needsDnsBootstrap(d.protocol, d.server, Number(d.port), d.dohPath) : false
})
// 框里敲 / 粘贴了完整的 https:// 或 tls:// 地址:认出协议、主机、端口(DoH 的路径另存)
const onServerInput = () => {
  const d = draft.value
  if (!d) return
  const parsed = parseEndpointUrl(d.server)
  if (!parsed) return
  syncing = true
  if (parsed.protocol === 'https') {
    d.protocol = 'https'
    d.dohPath = parsed.address.dohPath
    d.server = dohUrl(parsed.address) || d.server.trim()
    d.port = parsed.address.port
  } else {
    d.protocol = 'tls'
    d.server = parsed.address.server
    d.port = parsed.address.port
  }
  releaseSync()
}
// 离开地址框:DoT 拆出 host:port,DoH 拆出主机、端口、路径
const onServerBlur = () => {
  const d = draft.value
  if (!d) return
  if (d.protocol === 'tls') {
    const dot = parseDotInput(d.server, Number(d.port))
    if (dot) {
      d.server = dot.server
      if (dot.explicitPort) d.port = dot.port
    }
  } else if (d.protocol === 'https') {
    const doh = parseDohInput(d.server, Number(d.port))
    if (doh) {
      d.dohPath = doh.dohPath
      d.server = dohUrl(doh) || d.server.trim()
      d.port = doh.port
    }
  }
}

// 域名:去空白、转小写、去末尾的点;后缀形态去掉开头的 *. / .;带 * 的不要;每段 ≤63
const LABEL_RE = /^[a-z0-9_][a-z0-9_-]*$/i
const normalizeHost = (raw: string, matchType: Draft['matchType']) => {
  let h = raw.trim().toLowerCase().replace(/\.+$/, '')
  if (matchType === 'domainSuffix') {
    if (h.startsWith('*.')) h = h.slice(2)
    else if (h.startsWith('.')) h = h.slice(1)
  }
  if (!h || h.includes('*')) return ''
  let host = h
  try {
    host = new URL(`http://${h}`).hostname.toLowerCase()
  } catch {
    return ''
  }
  for (const label of host.split('.')) {
    if (!label || label.length > 63 || !LABEL_RE.test(label) || label.endsWith('-')) return ''
  }
  return host
}

type ResolvedUpstream =
  | { ok: false; key: string }
  | { ok: true; protocol: Draft['protocol']; server: string; port: number; bootstrap: OpenboxDnsBootstrap | null }
// 保存前整理地址:认出完整地址里的协议,校验主机和端口,DoH / DoT 是域名时再校验引导 DNS
const resolveUpstream = (d: Draft): ResolvedUpstream => {
  let protocol = d.protocol
  let server = d.server.trim()
  let port = isValidPort(d.port) ? d.port : dnsDefaultPort(protocol)
  if (!server) return { ok: false, key: 'dnsUpstreamInvalid' }
  if (server.toLowerCase() === 'wan') return { ok: false, key: 'dnsDomainUpstreamNoWan' }
  const endpoint = parseEndpointUrl(server)
  if (endpoint) {
    protocol = endpoint.protocol
    if (endpoint.protocol === 'tls') {
      server = endpoint.address.server
      port = endpoint.address.port
    } else {
      server = dohUrl(endpoint.address) || server
      port = endpoint.address.port
    }
  }
  if (protocol === 'https') {
    const doh = resolveDohEndpoint(server, port, d.dohPath)
    const url = doh ? dohUrl(doh) : ''
    if (!doh || !url) return { ok: false, key: 'dnsUpstreamInvalidDohHost' }
    server = url
    port = doh.port
  } else if (protocol === 'tls') {
    const dot = parseDotInput(server, port) ?? parseTlsUrl(server, port)
    if (dot) {
      server = dot.server
      if (dot.explicitPort) port = dot.port
    }
    const host = stripBrackets(server).toLowerCase()
    if (!host || host === 'wan' || !isDnsHost(host)) return { ok: false, key: 'dnsUpstreamInvalidDotHost' }
    server = host
  } else {
    const host = stripBrackets(server).toLowerCase()
    if (!isDnsIp(host)) return { ok: false, key: 'subscriptionNodeDnsInvalidIp' }
    server = host
  }
  if (!isValidPort(port)) return { ok: false, key: 'dnsUpstreamInvalidPort' }
  let bootstrap: OpenboxDnsBootstrap | null = null
  if (needsDnsBootstrap(protocol, server, port, d.dohPath)) {
    if (!d.bootstrapServer.trim()) return { ok: false, key: 'subscriptionNodeDnsNeedBootstrap' }
    const host = stripBrackets(d.bootstrapServer.trim()).toLowerCase()
    if (!isDnsIp(host)) return { ok: false, key: 'subscriptionNodeDnsInvalidBootstrap' }
    // 没改过引导 DNS 的地址就沿用原来的协议和端口,改了就按 UDP 53
    const same = host === d.origBootstrapServer
    bootstrap = { server: host, protocol: same ? d.bootstrapProtocol : 'udp', port: same && isValidPort(d.bootstrapPort) ? d.bootstrapPort : 53 }
  }
  return { ok: true, protocol, server, port, bootstrap }
}

const saveDraft = async () => {
  const d = draft.value
  if (!d || saving.value) return
  domainsInput.value?.commit()
  const domains: string[] = []
  for (const item of d.domains) {
    if (d.matchType === 'domain' && item.includes('*')) {
      notifyValidate('dnsDomainUpstreamBadExactDomain')
      return
    }
    const h = normalizeHost(item, d.matchType)
    if (!h) {
      notifyValidate('dnsDomainUpstreamBadDomains', { max: String(MAX_DOMAINS) })
      return
    }
    if (!domains.includes(h)) domains.push(h)
  }
  if (!domains.length || domains.length > MAX_DOMAINS) {
    notifyValidate('dnsDomainUpstreamBadDomains', { max: String(MAX_DOMAINS) })
    return
  }
  if (!editing.value && rules.value.length >= MAX_RULES) {
    notifyValidate('routingSaveFailed', { message: `<= ${MAX_RULES}` })
    return
  }
  const resolved = resolveUpstream(d)
  if (!resolved.ok) {
    notifyValidate(resolved.key)
    return
  }
  const rule: OpenboxDnsDomainUpstreamRule = {
    id: d.id || `du-${Date.now().toString(36)}`,
    enabled: editing.value ? editing.value.enabled !== false : true,
    matchType: d.matchType,
    domains,
    protocol: resolved.protocol,
    server: resolved.server,
    port: resolved.port,
    ...(resolved.bootstrap ? { bootstrap: resolved.bootstrap } : {}),
    ...(d.note.trim() ? { note: d.note.trim() } : {}),
  }
  const next = editing.value ? rules.value.map((r) => (r.id === editing.value?.id ? rule : r)) : [...rules.value, rule]
  if (await persist(next)) showEditor.value = false
}

// ---- 删除 ----
const showDelete = ref(false)
const pendingDelete = ref<OpenboxDnsDomainUpstreamRule | null>(null)
const askDelete = (rule: OpenboxDnsDomainUpstreamRule) => {
  pendingDelete.value = rule
  showDelete.value = true
}
const confirmDelete = async () => {
  const rule = pendingDelete.value
  if (!rule) return
  if (await persist(rules.value.filter((r) => r.id !== rule.id))) {
    showDelete.value = false
    pendingDelete.value = null
  }
}
</script>
