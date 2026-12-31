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
        <button
          v-if="!isIPType(type)"
          type="button"
          data-extract-suffix
          class="btn btn-ghost btn-xs text-base-content/70 hover:text-base-content shrink-0 px-2 font-normal"
          :disabled="!canExtractSuffix"
          @mousedown.prevent
          @click="extractSuffix"
        >
          {{ $t('connectionTargetRoutingExtractSuffix') }}
        </button>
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
              <ConnectionRoutingTestButton
                :name="match.outbound ? outboundDisplayName(match.outbound) : match.name"
                :endpoint="testLabel"
                :state="stateFor(match)"
                :disabled="saving"
                @test="test(match)"
              />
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
        </template>
      </section>

      <div class="flex flex-col gap-2">
        <div class="flex items-center gap-2">
          <label
            class="shrink-0"
            :for="pickerId"
            >{{ $t('connectionTargetRoutingPolicy') }}</label
          >
          <span
            v-if="testLabel"
            v-tip="testLabel"
            class="text-base-content/60 min-w-0 flex-1 truncate text-end text-xs"
            >{{ testLabel }}</span
          >
        </div>
        <button
          :id="pickerId"
          ref="triggerRef"
          type="button"
          class="input input-sm w-full min-w-0 cursor-pointer gap-1.5 disabled:cursor-default"
          :disabled="pickerDisabled"
          aria-haspopup="dialog"
          :aria-expanded="open"
          :aria-controls="open ? `${pickerId}-options` : undefined"
          @click="onPickerToggle"
          @keydown.down.prevent="onOpenByKey"
        >
          <span class="min-w-0 flex-1 truncate text-start">
            {{ $t('connectionTargetRoutingNoSelection') }}
          </span>
          <ChevronDownIcon
            class="text-base-content/40 size-3.5 shrink-0"
            :class="{ 'rotate-180': open }"
            aria-hidden="true"
          />
        </button>
        <Teleport to="#app-content">
          <div
            v-if="open"
            :id="`${pickerId}-options`"
            ref="panelRef"
            class="app-popover border-base-content/10 z-[1000] flex flex-col rounded-lg border p-1.5 text-sm shadow-lg"
            :style="style"
            role="dialog"
            :aria-label="$t('connectionTargetRoutingPolicy')"
            tabindex="-1"
            @keydown.esc.stop.prevent="closeAndFocus"
            @keydown.tab="moveTab"
            @keydown.right.prevent="moveSibling(1)"
            @keydown.left.prevent="moveSibling(-1)"
            @keydown.down.prevent="moveFocus(1)"
            @keydown.up.prevent="moveFocus(-1)"
          >
            <div
              class="grid min-h-0 grid-cols-[minmax(0,1fr)_auto_auto] scroll-pt-10 gap-x-1 overflow-y-auto pe-1"
            >
              <div
                class="app-popover sticky top-0 z-10 col-span-full grid h-10 grid-cols-subgrid items-center"
              >
                <span class="text-base-content/60 min-w-0 truncate px-2">
                  {{ $t('connectionTargetRoutingNoSelection') }}
                </span>
                <LatencyPill
                  v-tip="$t('connectionTargetRoutingTestAll')"
                  class="justify-self-center"
                  data-action="all"
                  tabindex="-1"
                  :loading="testingAll"
                  :disabled="!testLabel || saving"
                  :test-label="$t('connectionTargetRoutingTestAll')"
                  @click="testAll(policies)"
                />
              </div>
              <ul class="col-span-full grid grid-cols-subgrid">
                <li
                  v-for="(policy, policyIndex) in policies"
                  :key="policy.id"
                  class="hover:bg-base-200 focus-within:bg-base-200 col-span-full grid grid-cols-subgrid items-center rounded-md"
                >
                  <label
                    :for="`${pickerId}-add-${policyIndex}`"
                    class="flex min-w-0 flex-1 items-center gap-2 px-2 py-1.5"
                    :class="canAddPolicy(policy.id) ? 'cursor-pointer' : 'opacity-40 grayscale'"
                  >
                    <ConnectionRoutingIcon
                      class="size-4 shrink-0"
                      :policy="policy.name"
                    />
                    <span class="min-w-0 flex-1 truncate">{{ policy.name }}</span>
                  </label>
                  <ConnectionRoutingTestButton
                    class="justify-self-center"
                    data-action="test"
                    tabindex="-1"
                    :name="policy.name"
                    :endpoint="testLabel"
                    :state="stateFor(policy)"
                    :disabled="saving"
                    @test="test(policy)"
                  />
                  <button
                    :id="`${pickerId}-add-${policyIndex}`"
                    data-action="add"
                    type="button"
                    tabindex="-1"
                    class="btn btn-ghost btn-sm btn-square shrink-0"
                    :disabled="!canAddPolicy(policy.id)"
                    :aria-label="`${$t(usedPolicyIds.has(policy.id) ? 'connectionTargetRoutingAdded' : 'connectionTargetRoutingAdd')} · ${policy.name}`"
                    @click="addPending(policy.id)"
                  >
                    <CheckIcon
                      v-if="usedPolicyIds.has(policy.id)"
                      class="size-4"
                      aria-hidden="true"
                    />
                    <PlusIcon
                      v-else
                      class="size-4"
                      aria-hidden="true"
                    />
                  </button>
                </li>
              </ul>
            </div>
          </div>
        </Teleport>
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
import LatencyPill from '@/components/common/LatencyPill.vue'
import ConnectionRoutingIcon from '@/components/connections/ConnectionRoutingIcon.vue'
import ConnectionRoutingTestButton from '@/components/connections/ConnectionRoutingTestButton.vue'
import { useAnchoredDropdown } from '@/composables/anchoredDropdown'
import { useTargetRoutingProbe } from '@/composables/useTargetRoutingProbe'
import { dismissNotification, showNotification } from '@/helper/notification'
import { formatRuleTag } from '@/helper/ruleFormat'
import { outboundDisplayName } from '@/store/proxies'
import { CheckIcon, ChevronDownIcon, PlusIcon, TrashIcon } from '@heroicons/vue/24/outline'
import ipaddr from 'ipaddr.js'
import { computed, nextTick, ref, useId, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import DialogWrapper from '../common/DialogWrapper.vue'

const props = defineProps<{ port?: number | string | null }>()

// 连接的目标(域名或 IP)。非空就打开,关掉时清空
const target = defineModel<string>({ required: true })
const emit = defineEmits<{ changed: [] }>()
const { t } = useI18n()
const pickerId = useId()
const INCOMPLETE_KEY = 'target-routing-incomplete'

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
const pending = ref<string[]>([])
const { open, triggerRef, panelRef, style, toggle, close } = useAnchoredDropdown({ minWidth: 0 })
const loading = ref(false)
const saving = ref(false)
const notifyError = (message: string) =>
  showNotification({ content: message, raw: true, key: 'target-routing-error', type: 'alert-error' })
const refreshTick = ref(0)
let lastIP = ''
let lastCIDR = ''

const {
  testLabel,
  stateFor,
  test,
  testAll,
  testingAll,
} = useTargetRoutingProbe(lookup, () => props.port)

const policies = computed(() => lookup.value?.policies.filter((policy) => policy.id) ?? [])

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
const canAddPolicy = (id: string) =>
  !!lookup.value?.addition && !pickerDisabled.value && !usedPolicyIds.value.has(id)
const canSave = computed(
  () => !!lookup.value && pending.value.length > 0 && !saving.value && !loading.value,
)

const focusPanel = async () => {
  await nextTick()
  const panel = panelRef.value
  const targetEl =
    panel?.querySelector<HTMLElement>('button:enabled') ?? panel
  targetEl?.focus({ preventScroll: true })
}
const onPickerToggle = async () => {
  toggle()
  if (!open.value) return
  await nextTick()
  await focusPanel()
}
const onOpenByKey = async () => {
  if (open.value) return
  toggle()
  await focusPanel()
}
const closeAndFocus = () => {
  close()
  triggerRef.value?.focus()
}
const moveFocus = (step: number) => {
  const panel = panelRef.value
  const active = document.activeElement
  const action = active?.getAttribute('data-action') === 'add' ? 'add' : 'test'
  const buttons = Array.from(
    panel?.querySelectorAll<HTMLElement>(
      `button[data-action="all"]:enabled, button[data-action="${action}"]:enabled`,
    ) ?? [],
  )
  if (!buttons.length) return
  const index = buttons.indexOf(active as HTMLElement)
  buttons[(index + step + buttons.length) % buttons.length]?.focus()
}
const moveSibling = (step: number) => {
  const active = document.activeElement
  const next = step > 0 ? active?.nextElementSibling : active?.previousElementSibling
  if (next instanceof HTMLButtonElement && !next.disabled) next.focus()
}
const moveTab = (event: KeyboardEvent) => {
  const panel = panelRef.value
  const buttons = Array.from(panel?.querySelectorAll<HTMLElement>('button:enabled') ?? [])
  const index = buttons.indexOf(document.activeElement as HTMLElement)
  const next = buttons[index + (event.shiftKey ? -1 : 1)]
  if (!next) {
    closeAndFocus()
    return
  }
  event.preventDefault()
  next.focus()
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

const addPending = (id: string) => {
  if (!canAddPolicy(id)) return
  const policy = policies.value.find((item) => item.id === id)
  if (!policy) return
  if (!stateFor(policy)) void test(policy)
  pending.value = [...pending.value, id]
  closeAndFocus()
}

const validIPv4 = (value: string) => ipaddr.IPv4.isValidFourPartDecimal(value)
const validIPv6 = (value: string) => !value.includes('%') && ipaddr.IPv6.isValid(value)
const stripBrackets = (value: string) => value.trim().replace(/^\[(.*)\]$/, '$1')
const extractSuffixValue = computed(() => {
  const text = input.value.trim()
  if (!text || isIPType(type.value)) return ''
  const candidate = formatRuleTag('domainSuffix', text)
  return !candidate || validIPv4(candidate) || validIPv6(candidate) ? '' : candidate
})
const canExtractSuffix = computed(() => {
  if (saving.value || pending.value.length > 0) return false
  const text = input.value.trim()
  const candidate = extractSuffixValue.value
  return !!text && !!candidate && (candidate !== text || type.value !== 'domain_suffix')
})
const extractSuffix = () => {
  if (!canExtractSuffix.value) return
  input.value = extractSuffixValue.value
  type.value = 'domain_suffix'
  nextTick(() => document.getElementById('connection-routing-target')?.focus())
}

const detectType = (value: string) => {
  const text = value.trim()

  if (!text) return

  const host = stripBrackets(text.split('/')[0])

  if (validIPv4(host) || validIPv6(host)) type.value = text.includes('/') ? 'ip_cidr' : 'ip'
  else if (/^\*?\./.test(text)) type.value = 'domain_suffix'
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
  dismissNotification(INCOMPLETE_KEY)
  loading.value = !!(original && text.trim())

  if (!loading.value) return

  const controller = new AbortController()
  const timer = setTimeout(async () => {
    try {
      const result = await fetchTargetRouting(text.trim(), kind, original, controller.signal)

      if (!controller.signal.aborted) {
        lookup.value = result
        if (result.incomplete) {
          showNotification({
            content: 'connectionTargetRoutingIncomplete',
            key: INCOMPLETE_KEY,
            type: 'alert-warning',
          })
        } else {
          dismissNotification(INCOMPLETE_KEY)
        }
      }
    } catch (err) {
      if (!controller.signal.aborted) notifyError(errorText(err))
    } finally {
      if (!controller.signal.aborted) loading.value = false
    }
  }, 180)

  onCleanup(() => {
    clearTimeout(timer)
    controller.abort()
    dismissNotification(INCOMPLETE_KEY)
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
