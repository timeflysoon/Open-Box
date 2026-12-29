<template>
  <!-- 新建 / 编辑一条终端分流规则:名称、终端(IP 或网段 / MAC 标签输入,也可从已知终端里选)、出口 -->
  <DialogWrapper
    v-model="isOpen"
    :title="$t(route ? 'clientRouteEditTitle' : 'clientRouteAddTitle')"
    box-class="w-full max-w-xl"
  >
    <div class="app-card-gap flex flex-col text-sm">
      <div class="flex flex-col gap-1">
        <label class="text-xs font-medium">{{ $t('clientRouteNameLabel') }}</label>
        <input
          v-model="form.name"
          type="text"
          class="input input-sm w-full"
          :placeholder="$t('clientRouteNamePlaceholder')"
        />
      </div>

      <div class="flex flex-col gap-1">
        <div class="flex items-center justify-between gap-2">
          <label class="text-xs font-medium">{{ $t('clientRouteSourcesLabel') }}</label>
          <div
            role="tablist"
            v-segmented
            class="tabs-box tabs tabs-xs"
          >
            <a
              v-for="tab in MATCH_TABS"
              :key="tab.value"
              role="tab"
              :class="['tab', form.match === tab.value && 'tab-active']"
              @click="form.match = tab.value"
            >
              {{ $t(tab.label) }}
            </a>
          </div>
        </div>
        <TagInput
          v-if="form.match === 'ip'"
          ref="addressInput"
          key="ip"
          v-model="form.sources"
          :label="$t('clientRouteMatchIp')"
          :separator="ADDRESS_SEPARATOR"
          :placeholder="$t('clientRouteSourcesPlaceholder')"
        />
        <TagInput
          v-else
          ref="addressInput"
          key="mac"
          v-model="form.macs"
          :label="$t('clientRouteMatchMac')"
          :separator="ADDRESS_SEPARATOR"
          :placeholder="$t('clientRouteMacsPlaceholder')"
        />
        <p class="text-base-content/50 text-xs">
          {{ $t(form.match === 'ip' ? 'clientRouteMatchIpHint' : 'clientRouteMatchMacHint') }}
        </p>
        <!-- 从已知终端添加:带搜索的浮层(DHCP 租约 + 近期流量里的来源 IP),点一项加进上面的
             终端框,已加的打勾,可以连续加多项;点外面关闭。 -->
        <div class="flex items-center gap-2">
          <span class="text-base-content/60 shrink-0 text-xs">{{ $t('clientRouteKnownLabel') }}</span>
          <div
            ref="knownTriggerRef"
            role="button"
            tabindex="0"
            class="input input-sm hover:border-base-content/30 flex min-w-0 flex-1 cursor-pointer items-center gap-1.5"
            @click="knownToggle"
            @keydown.enter.prevent="knownToggle"
          >
            <span class="text-base-content/40 min-w-0 flex-1 truncate text-left">{{ $t('clientRouteKnownPlaceholder') }}</span>
            <ChevronDownIcon class="text-base-content/40 h-3.5 w-3.5 shrink-0" />
          </div>
          <Teleport to="#app-content">
            <div
              v-if="knownOpen"
              ref="knownPanelRef"
              class="app-popover border-base-content/10 z-[1000] flex flex-col gap-2 rounded-lg border p-2 shadow-lg"
              :style="knownStyle"
            >
              <TextInput
                v-model="knownKeyword"
                :placeholder="$t('outboundPickerSearch')"
                clearable
              />
              <ul class="min-h-0 flex-1 overflow-y-auto text-sm">
                <li
                  v-for="c in visibleKnown"
                  :key="c.ip"
                >
                  <button
                    type="button"
                    class="hover:bg-base-200 flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left"
                    @click="addKnown(c)"
                  >
                    <CheckIcon
                      class="h-4 w-4 shrink-0"
                      :class="hasPicked(c) ? 'text-success' : 'invisible'"
                    />
                    <span class="shrink-0 font-mono text-xs">{{ c.ip }}</span>
                    <span class="text-base-content/60 min-w-0 flex-1 truncate text-xs">{{ getDeviceName(c.ip, c.name) }}</span>
                    <span
                      v-if="c.mac"
                      class="text-base-content/40 shrink-0 font-mono text-xs"
                    >{{ c.mac }}</span>
                  </button>
                </li>
                <li
                  v-if="!visibleKnown.length"
                  class="text-base-content/50 px-2 py-3 text-center text-xs"
                >
                  {{ $t('outboundPickerNoMatch') }}
                </li>
              </ul>
            </div>
          </Teleport>
        </div>
      </div>

      <!-- 这些终端怎么处理:下拉三选一,当前选项的说明写在下面 -->
      <div class="flex flex-col gap-2">
        <label class="flex flex-col gap-1">
          <span class="text-xs font-medium">{{ $t('clientRouteModeLabel') }}</span>
          <select
            v-model="form.mode"
            class="select select-sm w-full"
          >
            <option
              v-for="m in MODES"
              :key="m.value"
              :value="m.value"
            >
              {{ $t(m.label) }}
            </option>
          </select>
        </label>
        <p
          v-if="modeHint"
          class="text-base-content/60 text-xs"
        >
          {{ $t(modeHint) }}
        </p>
      </div>

      <div
        v-if="form.mode === 'route'"
        class="flex flex-col gap-1"
      >
        <div class="flex items-center justify-between gap-2">
          <label class="text-xs font-medium">{{ $t('clientRouteOutboundLabel') }}</label>
          <button
            type="button"
            class="btn btn-ghost btn-xs shrink-0 gap-1 font-normal"
            :aria-controls="dnsPanelId"
            :aria-expanded="dnsOpen"
            @click="dnsOpen = !dnsOpen"
          >
            {{ $t('clientRouteDnsLabel') }}
            <ChevronDownIcon
              class="h-3.5 w-3.5 transition-transform"
              :class="{ 'rotate-180': dnsOpen }"
              aria-hidden="true"
            />
          </button>
        </div>
        <OutboundPicker
          v-model="form.outbound"
          :options="options"
          :placeholder="$t('outboundPickerPlaceholder')"
        />
        <p class="text-base-content/50 text-xs">{{ $t('clientRouteHint') }}</p>
        <div
          v-show="dnsOpen"
          :id="dnsPanelId"
          class="flex flex-col gap-1"
        >
          <div class="flex items-center justify-between gap-2">
            <label class="text-xs font-medium">{{ $t('clientRouteDnsLabel') }}</label>
            <!-- 例外 G:不提供「添加 DNS」按钮(customDnsAdd),保持单条 DNS -->
          </div>
          <CustomDnsFields :draft="dnsDraft" />
          <p class="text-base-content/50 text-xs">{{ $t('clientRouteDnsHint') }}</p>
        </div>
      </div>
    </div>

    <template #footer>
      <div class="flex justify-end gap-2">
        <button
          type="button"
          class="btn btn-sm"
          @click="isOpen = false"
        >
          {{ $t('cancel') }}
        </button>
        <button
          type="button"
          class="btn btn-primary btn-sm"
          @click="submit"
        >
          {{ $t('save') }}
        </button>
      </div>
    </template>
  </DialogWrapper>
</template>

<script setup lang="ts">
import type { OpenboxClientRoute } from '@/api/openbox'
import CustomDnsFields from '@/components/common/CustomDnsFields.vue'
import DialogWrapper from '@/components/common/DialogWrapper.vue'
import OutboundPicker, { type OutboundPickerOptions } from '@/components/common/OutboundPicker.vue'
import TagInput from '@/components/common/TagInput.vue'
import TextInput from '@/components/common/TextInput.vue'
import { useAnchoredDropdown } from '@/composables/anchoredDropdown'
import { createDnsDraft, dnsDraftError, dnsDraftValue } from '@/helper/customDns'
import { showNotification } from '@/helper/notification'
import { getDeviceName } from '@/helper/sourceip'
import { ADDRESS_SEPARATOR } from '@/helper/tagInput'
import { CheckIcon, ChevronDownIcon } from '@heroicons/vue/24/outline'
import { computed, reactive, ref, useId, watch } from 'vue'

const props = defineProps<{
  modelValue: boolean
  route: OpenboxClientRoute | null
  knownClients: Array<{ ip: string; name: string; mac?: string }>
  options: OutboundPickerOptions
}>()

const emit = defineEmits<{
  'update:modelValue': [value: boolean]
  saved: [route: OpenboxClientRoute]
}>()

const isOpen = computed({
  get: () => props.modelValue,
  set: (v: boolean) => emit('update:modelValue', v),
})

const newId = () => `c${Date.now().toString(36)}${Math.floor(Math.random() * 1e6).toString(36)}`
type ClientMatch = 'ip' | 'mac'
type ClientMode = 'route' | 'bypass' | 'admit'
const form = reactive({
  id: newId(),
  enabled: true,
  name: '',
  match: 'ip' as ClientMatch,
  mode: 'route' as ClientMode,
  sources: [] as string[],
  outbound: '',
  macs: [] as string[],
})
// 终端输入框:保存前把还没回车的那一段也收成标签
const addressInput = ref<{ commit: () => void } | null>(null)

// 终端按 IP / 网段认,还是按 MAC 认(编辑框里二选一)
const MATCH_TABS: { value: ClientMatch; label: string }[] = [
  { value: 'ip', label: 'clientRouteMatchIp' },
  { value: 'mac', label: 'clientRouteMatchMac' },
]
// 这些终端怎么处理:进内核走指定出站 / 不进内核(黑名单)/ 只让这些进内核(白名单)
const MODES: { value: ClientMode; label: string; hint: string }[] = [
  { value: 'route', label: 'clientRouteModeRoute', hint: 'clientRouteModeRouteHint' },
  { value: 'bypass', label: 'clientRouteBypassLabel', hint: 'clientRouteBypassHint' },
  { value: 'admit', label: 'clientRouteAdmitLabel', hint: 'clientRouteAdmitHint' },
]

// 自定义 DNS:这些终端的 DNS 查询用这台服务器。默认收起,已设置过就展开;校验没过也会展开
const dnsDraft = ref(createDnsDraft())
const dnsOpen = ref(false)
const dnsPanelId = `client-route-dns-${useId()}`

const modeHint = computed(() => MODES.find((m) => m.value === form.mode)?.hint)

watch(
  () => props.modelValue,
  (open) => {
    if (!open) return
    const r = props.route
    form.id = r?.id || newId()
    form.enabled = r ? r.enabled !== false : true
    form.name = r?.name || ''
    form.sources = [...(r?.sources || [])]
    form.outbound = r?.outbound || ''
    form.mode = r?.admit ? 'admit' : r?.bypass ? 'bypass' : 'route'
    form.match = r?.match === 'ip' || r?.match === 'mac' ? r.match : (r?.bypass || r?.admit) && r?.macs?.length ? 'mac' : 'ip'
    form.macs = [...(r?.macs || [])]
    dnsDraft.value = createDnsDraft(r?.dns)
    dnsOpen.value = false
  },
)

const hasSource = (ip: string) => form.sources.includes(ip) || form.sources.includes(`${ip}/32`)
const macLines = () => form.macs.map((x) => x.trim().toLowerCase()).filter(Boolean)
const hasPicked = (c: { ip: string; mac?: string }) =>
  form.match === 'mac' ? Boolean(c.mac) && macLines().includes((c.mac || '').toLowerCase()) : hasSource(c.ip)
// 从已知终端加:按 IP 认的加 IP,按 MAC 认的加租约里的 MAC
const addKnown = (c: { ip: string; mac?: string }) => {
  if (hasPicked(c)) return
  if (form.match === 'mac') {
    const mac = (c.mac || '').toLowerCase()
    if (mac) form.macs = [...macLines(), mac]
    return
  }
  if (c.ip) form.sources = [...form.sources, c.ip]
}

// 已知终端的浮层
const {
  open: knownOpen,
  triggerRef: knownTriggerRef,
  panelRef: knownPanelRef,
  style: knownStyle,
  toggle: knownToggle,
  close: knownClose,
} = useAnchoredDropdown({ minWidth: 320, maxHeight: 300 })
const knownKeyword = ref('')
watch(knownOpen, (v) => {
  if (v) knownKeyword.value = ''
})
watch(isOpen, (v) => {
  if (!v) knownClose()
})
const visibleKnown = computed(() => {
  const kw = knownKeyword.value.trim().toLowerCase()
  return props.knownClients
    .filter((c) => form.match === 'ip' || !!c.mac)
    .filter(
      (c) =>
        !kw ||
        c.ip.includes(kw) ||
        getDeviceName(c.ip, c.name).toLowerCase().includes(kw) ||
        (c.mac || '').toLowerCase().includes(kw),
    )
})

// 和 server/engine/client-routes.mjs 同一套判断:裸 IP 或带前缀的网段
const IPV4 = /^(25[0-5]|2[0-4]\d|1\d\d|[1-9]?\d)(\.(25[0-5]|2[0-4]\d|1\d\d|[1-9]?\d)){3}$/
const isIpOrCidr = (raw: string) => {
  const [addr, prefix, ...rest] = raw.split('/')
  if (rest.length) return false
  const v4 = IPV4.test(addr)
  const v6 = !v4 && /^[0-9a-f:]+$/i.test(addr) && addr.includes(':') && addr.split('::').length <= 2
  if (!v4 && !v6) return false
  if (prefix === undefined) return true
  if (!/^\d+$/.test(prefix)) return false
  const n = Number(prefix)
  return n >= 0 && n <= (v4 ? 32 : 128)
}

const fail = (content: string, params?: Record<string, string>) => {
  showNotification({ content, params, type: 'alert-error' })
}

// 和 server/engine/client-routes.mjs 的 normalizeMac 同一套:六组十六进制,冒号或横线
const MAC = /^([0-9a-f]{2}[:-]){5}[0-9a-f]{2}$/i
const submit = () => {
  addressInput.value?.commit()
  const name = form.name.trim()
  if (!name) return fail('clientRouteErrName')
  let sources: string[] = []
  let macs: string[] = []
  if (form.match === 'ip') {
    sources = [...new Set(form.sources.map((x) => x.trim()).filter(Boolean))]
    if (!sources.length) return fail('clientRouteErrNoSources')
    const bad = sources.find((x) => !isIpOrCidr(x))
    if (bad) return fail('clientRouteErrSources', { value: bad })
  } else {
    macs = [...new Set(macLines().map((m) => m.replace(/-/g, ':')))]
    if (!macs.length) return fail('clientRouteErrNoMacs')
    const badMac = macs.find((m) => !MAC.test(m))
    if (badMac) return fail('clientRouteErrMacs', { value: badMac })
  }
  const base = { id: form.id, enabled: form.enabled, name, match: form.match, sources, macs }
  if (form.mode !== 'route') {
    emit('saved', { ...base, outbound: '', ...(form.mode === 'admit' ? { admit: true } : { bypass: true }) })
  } else {
    if (!form.outbound) return fail('clientRouteErrOutbound')
    const dnsError = dnsDraftError(dnsDraft.value)
    if (dnsError) {
      dnsOpen.value = true
      return fail(dnsError)
    }
    const dns = dnsDraftValue(dnsDraft.value)
    emit('saved', { ...base, outbound: form.outbound, ...(dns ? { dns } : {}) })
  }
  isOpen.value = false
}
</script>
