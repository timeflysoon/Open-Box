<template>
  <DialogWrapper
    v-model="isOpen"
    :title="$t('connectionEditTargetRouting')"
  >
    <div class="flex flex-col gap-[var(--app-card-space)] text-sm">
      <div class="flex items-center gap-2">
        <label
          class="shrink-0"
          for="connection-routing-target"
          >{{ $t('connectionTarget') }}</label
        >
        <input
          id="connection-routing-target"
          v-model="input"
          class="input input-sm min-w-0 flex-1"
          autocomplete="off"
          spellcheck="false"
          :disabled="saving || pending.length > 0"
          @input="detectType(($event.target as HTMLInputElement).value)"
        />
        <select
          class="select select-sm w-auto shrink-0"
          :aria-label="$t('connectionTarget')"
          :value="type"
          :disabled="saving || pending.length > 0"
          @change="changeType"
        >
          <option
            v-for="item in typeOptions"
            :key="item"
            :value="item"
          >
            {{ $t(TYPE_LABELS[item]) }}
          </option>
        </select>
      </div>

      <section class="flex flex-col gap-2">
        <h3>{{ $t('connectionTargetRoutingMatches') }}</h3>
        <p class="text-sm text-base-content/60">{{ $t('connectionTargetRoutingMatchOrder') }}</p>
        <p
          v-if="loading"
          class="text-base-content/65 text-xs"
          role="status"
        >
          {{ $t('connectionTargetRoutingLoading') }}
        </p>
        <template v-else-if="lookup">
          <ul
            v-if="shownMatches.length"
            class="divide-base-content/10 divide-y"
          >
            <li
              v-for="(match, index) in shownMatches"
              :key="index"
              class="flex items-center gap-2 py-1"
            >
              <ConnectionRoutingIcon
                class="size-4 shrink-0"
                :policy="match.name"
              />
              <div class="min-w-0 flex-1">
                <div class="truncate">
                  {{ match.name }}<template v-if="match.outbound"> → {{ outboundDisplayName(match.outbound) }}</template>
                </div>
                <div class="text-base-content/65 truncate text-xs">
                  {{ typeLabel(match.type) }} · {{ match.value }}
                </div>
              </div>
              <button
                v-tip="$t(match.removable ? 'connectionTargetRoutingRemove' : 'connectionTargetRoutingReadOnly')"
                type="button"
                class="btn btn-ghost btn-sm btn-square hover:text-error"
                :disabled="!match.removable || saving"
                :aria-label="$t('connectionTargetRoutingRemove')"
                @click="remove(match)"
              >
                <TrashIcon
                  class="size-4"
                  aria-hidden="true"
                />
              </button>
            </li>
          </ul>
          <p
            v-else-if="!lookup.incomplete"
            class="text-base-content/65 text-xs"
          >
            {{ $t('connectionTargetRoutingNoMatches') }}
          </p>
          <p
            v-if="lookup.incomplete"
            class="text-base-content/65 text-xs"
          >
            {{ $t('connectionTargetRoutingIncomplete') }}
          </p>
        </template>
      </section>

      <div class="flex flex-col gap-2">
        <label :for="pickerId">{{ $t('connectionTargetRoutingPolicy') }}</label>
        <div class="flex items-center gap-2">
          <button
            :id="pickerId"
            ref="triggerRef"
            type="button"
            class="input input-sm min-w-0 flex-1 cursor-pointer gap-1.5 disabled:cursor-default"
            :disabled="pickerDisabled"
            aria-haspopup="listbox"
            :aria-expanded="open"
            :aria-controls="open ? `${pickerId}-options` : undefined"
            @click="onPickerToggle"
            @keydown.down.prevent="onOpenByKey"
          >
            <ConnectionRoutingIcon
              v-if="selected"
              class="size-4 shrink-0"
              :policy="selected.name"
            />
            <span class="min-w-0 flex-1 truncate text-start">
              {{ selected?.name ?? $t('connectionTargetRoutingNoSelection') }}
            </span>
            <ChevronDownIcon
              class="text-base-content/40 size-3.5 shrink-0"
              :class="{ 'rotate-180': open }"
              aria-hidden="true"
            />
          </button>
          <button
            type="button"
            class="btn btn-sm shrink-0"
            :disabled="!canAdd"
            @click="addPending"
          >
            {{ $t('connectionTargetRoutingAdd') }}
          </button>
          <Teleport to="#app-content">
            <div
              v-if="open"
              :id="`${pickerId}-options`"
              ref="panelRef"
              class="app-popover border-base-content/10 z-[1000] overflow-y-auto rounded-lg border p-1.5 text-sm shadow-lg"
              :style="style"
              role="listbox"
              :aria-label="$t('connectionTargetRoutingPolicy')"
              tabindex="-1"
              @keydown.esc.stop.prevent="closeAndFocus"
              @keydown.tab="closeAndFocus"
              @keydown.down.prevent="moveFocus(1)"
              @keydown.up.prevent="moveFocus(-1)"
            >
              <div
                role="option"
                aria-disabled="true"
                :aria-selected="!policyId"
                class="text-base-content/40 flex items-center gap-2 px-2 py-1.5"
              >
                <CheckIcon
                  class="size-4 shrink-0"
                  :class="{ invisible: policyId }"
                  aria-hidden="true"
                />
                {{ ' ' + $t('connectionTargetRoutingNoSelection') }}
              </div>
              <button
                v-for="policy in policies"
                :key="policy.id"
                type="button"
                role="option"
                tabindex="-1"
                class="enabled:hover:bg-base-200 focus-visible:bg-base-200 flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-start disabled:opacity-40 disabled:grayscale"
                :class="{ 'bg-base-200': policyId === policy.id }"
                :aria-selected="policyId === policy.id"
                :disabled="usedPolicyIds.has(policy.id)"
                @click="pick(policy.id)"
              >
                <CheckIcon
                  class="size-4 shrink-0"
                  :class="{ invisible: policyId !== policy.id }"
                  aria-hidden="true"
                />
                <ConnectionRoutingIcon
                  class="size-4 shrink-0"
                  :policy="policy.name"
                />
                <span class="min-w-0 flex-1 truncate">{{ policy.name }}</span>
              </button>
            </div>
          </Teleport>
        </div>
        <p class="text-base-content/65 text-xs">{{ $t('connectionTargetRoutingHint') }}</p>
      </div>
    </div>
    <template #footer>
      <button
        type="button"
        class="btn btn-sm"
        :disabled="saving"
        @click="isOpen = false"
      >
        {{ $t('cancel') }}
      </button>
      <button
        type="button"
        class="btn btn-sm btn-primary"
        :disabled="!canSave"
        @click="save"
      >
        {{ $t('save') }}
      </button>
    </template>
  </DialogWrapper>
</template>

<script setup lang="ts">
import {
  addTargetRouting,
  fetchTargetRouting,
  removeTargetRouting,
  type OpenboxTargetRoutingApplied,
  type OpenboxTargetRoutingLookup,
  type OpenboxTargetRoutingMatch,
} from '@/api/openbox'
import ConnectionRoutingIcon from '@/components/connections/ConnectionRoutingIcon.vue'
import { useAnchoredDropdown } from '@/composables/anchoredDropdown'
import { showNotification } from '@/helper/notification'
import { outboundDisplayName } from '@/store/proxies'
import { CheckIcon, ChevronDownIcon, TrashIcon } from '@heroicons/vue/24/outline'
import ipaddr from 'ipaddr.js'
import { computed, nextTick, ref, useId, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import DialogWrapper from '../common/DialogWrapper.vue'

// 连接的目标(域名或 IP)。非空就打开,关掉时清空
const target = defineModel<string>({ required: true })
const emit = defineEmits<{ changed: [] }>()
const { t } = useI18n()
const pickerId = useId()

const TYPE_LABELS: Record<string, string> = {
  domain: 'connectionTargetRoutingDomain',
  domain_suffix: 'connectionTargetRoutingSuffix',
  ip: 'connectionTargetRoutingIp',
  ip_cidr: 'connectionTargetRoutingCidr',
}
// 命中列表里的类型名:除了输入框那四种,规则里还有关键字、规则集链接
const typeLabel = (type: string) => {
  if (type in TYPE_LABELS) return t(TYPE_LABELS[type])
  if (type === 'domainSuffix') return t(TYPE_LABELS.domain_suffix)
  if (type === 'ipCidr') return t(TYPE_LABELS.ip_cidr)
  if (type === 'domainKeyword' || type === 'domain_keyword') return t('routingPolicyDomainKeyword')
  if (type === 'ruleUrl') return t('routingPolicyRuleUrl')
  return type
}
const isIPType = (value: string) => value === 'ip' || value === 'ip_cidr'

const input = ref('')
const type = ref('domain')
const typeOptions = computed(() =>
  isIPType(type.value) ? ['ip', 'ip_cidr'] : ['domain', 'domain_suffix'],
)

const lookup = ref<OpenboxTargetRoutingLookup>()
const policyId = ref('')
const pending = ref<string[]>([])
const { open, triggerRef, panelRef, style, toggle, close } = useAnchoredDropdown({ minWidth: 0 })
const loading = ref(false)
const saving = ref(false)
const notifyError = (message: string) =>
  showNotification({ content: message, raw: true, key: 'target-routing-error', type: 'alert-error' })
const refreshTick = ref(0)
let lastIP = ''
let lastCIDR = ''

const policies = computed(() => lookup.value?.policies.filter((policy) => policy.id) ?? [])
const selected = computed(() => policies.value.find((policy) => policy.id === policyId.value))

const TYPE_ORDER = ['domain', 'domain_suffix', 'domain_keyword', 'ip_cidr']

// 命中列表 + 这次还没保存的新增项,新增项按「分流组先后、同组内规则类型先后」插到该在的位置
const shownMatches = computed(() => {
  const list = [...(lookup.value?.matches ?? [])]
  const addition = lookup.value?.addition

  if (!addition) return list

  const order = new Map(policies.value.map(({ id }, index) => [id, index]))
  const typeIndex = TYPE_ORDER.indexOf(addition.type)

  for (const id of pending.value) {
    const policy = policies.value.find((item) => item.id === id)

    if (!policy) continue

    const at = list.findIndex((match) => {
      if (match.source !== 'policy' && match.source !== 'ruleset') return false

      const matchOrder = order.get(match.policyId ?? '') ?? Infinity
      const newOrder = order.get(id) ?? Infinity

      return (
        matchOrder > newOrder ||
        (matchOrder === newOrder &&
          match.source === 'policy' &&
          TYPE_ORDER.indexOf(match.type) > typeIndex)
      )
    })

    list.splice(at < 0 ? list.length : at, 0, {
      source: 'policy',
      name: policy.name,
      policyId: id,
      ...addition,
      removable: true,
    })
  }

  return list
})
const usedPolicyIds = computed(
  () => new Set(shownMatches.value.map((match) => match.policyId).filter(Boolean) as string[]),
)
const pickerDisabled = computed(
  () => !lookup.value || !policies.value.length || saving.value || loading.value,
)
const canAdd = computed(
  () =>
    !!selected.value &&
    !!lookup.value?.addition &&
    !pickerDisabled.value &&
    !usedPolicyIds.value.has(policyId.value),
)
const canSave = computed(
  () => !!lookup.value && pending.value.length > 0 && !saving.value && !loading.value,
)

const focusPanel = async () => {
  await nextTick()
  const panel = panelRef.value
  const targetEl =
    panel?.querySelector<HTMLElement>('button[aria-selected="true"]:enabled') ??
    panel?.querySelector<HTMLElement>('button:enabled') ??
    panel
  targetEl?.focus()
}
const onPickerToggle = async () => {
  toggle()
  if (open.value) await focusPanel()
}
const onOpenByKey = async () => {
  if (open.value) return
  toggle()
  await focusPanel()
}
const moveFocus = (step: number) => {
  const panel = panelRef.value
  if (!panel) return
  const buttons = Array.from(panel.querySelectorAll<HTMLElement>('button:enabled'))
  if (!buttons.length) return
  const index = buttons.indexOf(document.activeElement as HTMLElement)
  buttons[(index + step + buttons.length) % buttons.length]?.focus()
}
const closeAndFocus = () => {
  close()
  triggerRef.value?.focus()
}
const pick = (id: string) => {
  if (usedPolicyIds.value.has(id)) return
  policyId.value = id
  closeAndFocus()
}
const isOpen = computed({
  get: () => !!target.value,
  set: (openValue) => {
    if (!openValue && !saving.value) target.value = ''
  },
})

watch(
  () => isOpen.value && !pickerDisabled.value,
  (invalid) => {
    if (!invalid) close()
  },
)

const addPending = () => {
  if (!canAdd.value) return
  pending.value = [...pending.value, policyId.value]
  policyId.value = ''
}

const validIPv4 = (value: string) => ipaddr.IPv4.isValidFourPartDecimal(value)
const validIPv6 = (value: string) => !value.includes('%') && ipaddr.IPv6.isValid(value)
const stripBrackets = (value: string) => value.trim().replace(/^\[(.*)\]$/, '$1')

const detectType = (value: string) => {
  const text = value.trim()

  if (!text) return

  const host = stripBrackets(text.split('/')[0])

  if (validIPv4(host) || validIPv6(host)) type.value = text.includes('/') ? 'ip_cidr' : 'ip'
  else if (isIPType(type.value)) type.value = 'domain'
}

const changeType = (event: Event) => {
  const value = (event.target as HTMLSelectElement).value
  const text = stripBrackets(input.value)

  if (value === 'ip_cidr' && (validIPv4(text) || validIPv6(text))) {
    lastIP = text
    lastCIDR = validIPv4(text)
      ? `${ipaddr.IPv4.networkAddressFromCIDR(`${text}/24`)}/24`
      : `${ipaddr.IPv6.networkAddressFromCIDR(`${text}/64`)}/64`
    input.value = lastCIDR
  } else if (value === 'ip') {
    input.value = text === lastCIDR ? lastIP : text.split('/')[0]
  }
  type.value = value
}

watch(
  target,
  (value) => {
    pending.value = []
    input.value = value
    type.value = 'domain'
    lastIP = lastCIDR = ''
    detectType(value)
  },
  { flush: 'sync' },
)

const errorText = (err: unknown) => {
  const status = (err as { status?: number } | null)?.status

  if (status === 404) return t('connectionTargetRoutingUnsupported')
  if (status === 400 && !saving.value) return t('connectionTargetRoutingInvalid')

  return err instanceof Error ? err.message : String(err)
}

watch([target, input, type, refreshTick], ([original, text, kind], _old, onCleanup) => {
  lookup.value = undefined
  policyId.value = ''
  loading.value = !!(original && text.trim())

  if (!loading.value) return

  const controller = new AbortController()
  const timer = setTimeout(async () => {
    try {
      const result = await fetchTargetRouting(text.trim(), kind, original, controller.signal)

      if (!controller.signal.aborted) lookup.value = result
    } catch (err) {
      if (!controller.signal.aborted) notifyError(errorText(err))
    } finally {
      if (!controller.signal.aborted) loading.value = false
    }
  }, 180)

  onCleanup(() => {
    clearTimeout(timer)
    controller.abort()
  })
})

const finish = async (
  run: () => Promise<{ applied?: OpenboxTargetRoutingApplied }>,
  shouldClose: boolean,
) => {
  saving.value = true
  try {
    const { applied } = await run()
    const deferred =
      !applied?.ok ||
      applied.pendingRestart?.pending ||
      (applied.skipped && applied.skipped !== 'unchanged')

    showNotification({
      content: deferred ? 'connectionTargetRoutingDeferred' : 'connectionTargetRoutingSaved',
      type: deferred ? 'alert-warning' : 'alert-success',
    })
    if (shouldClose) target.value = ''
    else refreshTick.value++
    emit('changed')
  } catch (err) {
    notifyError(errorText(err))
  } finally {
    saving.value = false
  }
}

const save = () => {
  if (canSave.value)
    void finish(() => addTargetRouting(input.value.trim(), type.value, pending.value), true)
}

const remove = (match: OpenboxTargetRoutingMatch) => {
  if (!match.removable || saving.value) return

  const addition = lookup.value?.addition

  if (
    match.source === 'policy' &&
    match.policyId &&
    pending.value.includes(match.policyId) &&
    match.type === addition?.type &&
    match.value === addition?.value
  ) {
    pending.value = pending.value.filter((id) => id !== match.policyId)

    return
  }
  void finish(() => removeTargetRouting(match), false)
}
</script>
