<template>
  <!-- 地区组编辑弹窗:名称与地区 / 规则 / DNS 三个页签 -->
  <DialogWrapper
    v-model="isOpen"
    :title="$t(group ? 'shareRegionsEditTitle' : 'shareRegionsAddTitle')"
    box-class="w-full max-w-4xl"
    mobile-fullscreen
  >
    <!-- 页签和规则页的提示行都放工具栏槽,和上游 v0.1.500 一样:同一个 app-card-gap 容器,与下面内容区只隔一个卡片间距 -->
    <template #toolbar>
      <div
        v-if="form"
        class="app-card-gap flex flex-col text-sm"
      >
        <div
          role="tablist"
          v-segmented
          class="tabs-box tabs tabs-xs w-fit"
        >
          <a
            v-for="item in TABS"
            :key="item.key"
            role="tab"
            class="tab"
            :class="tab === item.key && 'tab-active'"
            @click="tab = item.key"
          >
            {{ $t(item.label) }}
          </a>
        </div>
        <div v-show="tab === 'rules'">
          <div class="flex items-center justify-between gap-2">
            <p class="text-base-content/50 text-xs">
              {{
                $t(
                  form.rules.length || lanSubnets.length
                    ? 'shareRegionsRulesHint'
                    : 'shareRegionsNoRules',
                )
              }}
            </p>
            <div class="app-inline-gap flex shrink-0 items-center">
              <button
                type="button"
                class="btn btn-ghost btn-xs"
                :disabled="form.rules.length >= SHARE_REGION_LIMITS.rulesPerGroup"
                @click="showImport = true"
              >
                {{ $t('routingPolicyRuleImport') }}
              </button>
              <button
                type="button"
                class="btn btn-ghost btn-xs"
                :disabled="form.rules.length >= SHARE_REGION_LIMITS.rulesPerGroup"
                @click="addRule"
              >
                <PlusIcon class="h-3.5 w-3.5" />
                {{ $t('routingPolicyRuleAdd') }}
              </button>
            </div>
          </div>
        </div>
      </div>
    </template>

    <div
      v-if="form"
      class="app-card-gap flex flex-col text-sm"
    >
      <!-- 名称与地区 -->
      <div
        v-show="tab === 'name'"
        class="app-card-gap flex flex-col"
      >
        <div class="flex flex-col gap-1">
          <label class="text-xs font-medium">{{ $t('shareRegionsNameLabel') }}</label>
          <input
            v-model="form.name"
            type="text"
            class="input input-sm w-full"
            :maxlength="SHARE_REGION_LIMITS.nameMax"
            :placeholder="$t('shareRegionsNamePlaceholder')"
          />
        </div>
        <div class="flex flex-col gap-1">
          <label class="text-xs font-medium">{{ $t('shareRegionsDescriptionLabel') }}</label>
          <textarea
            v-model="form.description"
            rows="2"
            class="textarea textarea-sm w-full"
            :maxlength="SHARE_REGION_LIMITS.descriptionMax"
            :placeholder="$t('shareRegionsDescriptionPlaceholder')"
          />
        </div>

        <div class="flex flex-col gap-1">
          <div class="flex items-center gap-2">
            <label class="text-xs font-medium">{{ $t('shareRegionsRegionsLabel') }}</label>
            <div
              role="tablist"
              v-segmented
              class="tabs-box tabs tabs-xs"
            >
              <a
                role="tab"
                class="tab"
                :class="form.regionMatch === 'inside' && 'tab-active'"
                @click="setMatch('inside')"
              >
                {{ $t('shareRegionsMatchInside') }}
              </a>
              <a
                role="tab"
                class="tab"
                :class="form.regionMatch === 'outside' && 'tab-active'"
                @click="setMatch('outside')"
              >
                {{ $t('shareRegionsMatchOutside') }}
              </a>
            </div>
            <div class="ml-auto w-40">
              <CountrySelect
                model-value=""
                :placeholder="$t('shareRegionsAddRegion')"
                :only="availableRegions"
                @update:model-value="addRegion"
              />
            </div>
          </div>
          <div
            class="border-base-content/10 flex max-h-48 min-h-11 flex-wrap content-start items-center gap-1.5 overflow-y-auto rounded-lg border p-2"
          >
            <p
              v-if="!form.regions.length"
              class="text-base-content/50 w-full text-center text-xs"
            >
              {{ $t('shareRegionsNoRegion') }}
            </p>
            <span
              v-for="c in form.regions"
              :key="c"
              class="badge badge-outline gap-1 pr-1"
            >
              <CountryFlag
                :code="c"
                :size="14"
              />
              <span>{{ regionName(c) }}</span>
              <button
                type="button"
                class="hover:text-error rounded-full p-0.5"
                :aria-label="$t('delete')"
                @click="removeRegion(c)"
              >
                <XMarkIcon class="h-3 w-3" />
              </button>
            </span>
          </div>
          <p class="text-base-content/50 text-xs">
            {{
              $t(
                form.regionMatch === 'outside'
                  ? 'shareRegionsRegionsHintOutside'
                  : 'shareRegionsRegionsHint',
              )
            }}
          </p>
        </div>

        <div class="flex flex-col gap-1">
          <label class="flex w-fit cursor-pointer items-center gap-3">
            <input
              v-model="form.isDefault"
              type="checkbox"
              class="toggle toggle-sm"
              :disabled="group?.default === true"
            />
            <span>{{ $t('shareRegionsDefaultLabel') }}</span>
          </label>
          <p class="text-base-content/50 text-xs">{{ $t('shareRegionsDefaultHint') }}</p>
        </div>
      </div>

      <!-- 规则 -->
      <div
        v-if="visitedTabs.has('rules')"
        v-show="tab === 'rules'"
        class="app-card-gap flex flex-col"
      >
        <div class="flex flex-col gap-2">
          <!-- 路由器自动加的「家里局域网 → 经路由器」,只读(规则里已经有同一网段就不重复显示) -->
          <div
            v-for="subnet in lanRows"
            :key="subnet"
            class="flex flex-wrap items-center gap-2 sm:flex-nowrap"
          >
            <LockClosedIcon
              v-tip="$t('shareRegionsLanRuleTip')"
              class="text-base-content/40 h-4 w-4 shrink-0 outline-none"
            />
            <select
              class="select select-sm w-36 shrink-0 max-sm:w-auto max-sm:min-w-0 max-sm:grow max-sm:basis-[35%]"
              disabled
            >
              <option>{{ $t('routingPolicyIpCidr') }}</option>
            </select>
            <div
              class="flex min-w-0 flex-1 items-center gap-1.5 max-sm:order-3 max-sm:grow max-sm:basis-[60%]"
            >
              <input
                :value="subnet"
                type="text"
                class="input input-sm min-w-0 flex-1 font-mono text-xs"
                disabled
              />
              <button
                type="button"
                data-rule-format
                class="btn btn-ghost btn-xs shrink-0"
                disabled
              >
                {{ $t('routingPolicyRuleFormat') }}
              </button>
            </div>
            <select
              class="select select-sm w-32 shrink-0 max-sm:order-1 max-sm:w-auto max-sm:min-w-0 max-sm:grow max-sm:basis-[40%]"
              disabled
            >
              <option>{{ $t('shareRegionsActionProxy') }}</option>
            </select>
            <span class="w-8 shrink-0 max-sm:order-2" />
          </div>

          <Draggable
            v-if="form.rules.length"
            v-model="form.rules"
            :animation="150"
            :force-fallback="true"
            :fallback-tolerance="5"
            :fallback-on-body="true"
            handle=".drag-handle"
            ghost-class="opacity-40"
            item-key="key"
            class="flex flex-col gap-2"
          >
            <template #item="{ element, index }">
              <div class="flex flex-wrap items-center gap-2 sm:flex-nowrap">
                <Bars3Icon class="drag-handle text-base-content/40 h-4 w-4 shrink-0 cursor-move" />
                <select
                  v-model="element.type"
                  class="select select-sm w-36 shrink-0 max-sm:w-auto max-sm:min-w-0 max-sm:grow max-sm:basis-[35%]"
                >
                  <option
                    v-for="rt in RULE_TYPES"
                    :key="rt.type"
                    :value="rt.type"
                  >
                    {{ $t(rt.labelKey) }}
                  </option>
                </select>
                <div
                  class="flex min-w-0 flex-1 items-center gap-1.5 max-sm:order-3 max-sm:grow max-sm:basis-[60%]"
                >
                  <GeoRuleValue
                    v-if="element.type === 'geosite' || element.type === 'geoip'"
                    v-model="element.value"
                    :kind="element.type"
                    :placeholder="$t('routingPolicyRuleGeoPlaceholder')"
                    :exclude="excludeOf(index)"
                  />
                  <RuleUrlValue
                    v-else-if="element.type === 'ruleUrl'"
                    v-model="element.value"
                    :placeholder="$t('routingPolicyRuleUrlPlaceholder')"
                  />
                  <template v-else>
                    <!-- 域名 / 关键词 / IP 段:标签输入(回车、逗号、空格拆成标签),值仍以逗号拼在 element.value 里 -->
                    <TagInput
                      :key="element.type"
                      :ref="(el: unknown) => setTagInput(element.key, el)"
                      class="min-w-0 flex-1"
                      :model-value="splitTags(element.value, ADDRESS_SEPARATOR)"
                      :label="$t(placeholderOf(element.type))"
                      :placeholder="$t(placeholderOf(element.type))"
                      :separator="ADDRESS_SEPARATOR"
                      @update:model-value="(tags: string[]) => (element.value = tags.join(','))"
                    />
                    <button
                      type="button"
                      data-rule-format
                      class="btn btn-ghost btn-xs shrink-0"
                      :disabled="!canFormatRule(element.type)"
                      @click="formatRule(element)"
                    >
                      {{ $t('routingPolicyRuleFormat') }}
                    </button>
                  </template>
                </div>
                <select
                  v-model="element.action"
                  class="select select-sm w-32 shrink-0 max-sm:order-1 max-sm:w-auto max-sm:min-w-0 max-sm:grow max-sm:basis-[40%]"
                >
                  <option
                    v-for="a in ACTIONS"
                    :key="a.value"
                    :value="a.value"
                  >
                    {{ $t(a.labelKey) }}
                  </option>
                </select>
                <button
                  type="button"
                  class="btn btn-ghost btn-square btn-sm hover:text-error max-sm:order-2"
                  :aria-label="$t('delete')"
                  @click="form.rules.splice(index, 1)"
                >
                  <TrashIcon class="h-4 w-4" />
                </button>
              </div>
            </template>
          </Draggable>
        </div>

        <div class="flex flex-col gap-1">
          <label class="text-xs font-medium">{{ $t('shareRegionsCatchAllLabel') }}</label>
          <select
            v-model="form.catchAll"
            class="select select-sm w-full md:w-1/2"
          >
            <option
              v-for="a in ACTIONS"
              :key="a.value"
              :value="a.value"
            >
              {{ $t(a.labelKey) }}
            </option>
          </select>
        </div>

        <RuleImportDialog
          v-model="showImport"
          :max="importMax"
          hint-key="shareRegionsRuleImportHint"
          @import="onImport"
        />
      </div>

      <!-- DNS:直连 / 代理各一行(设计和路由器「DNS 设置」页的 DNS 上游一致),含中国大陆的组代理侧不能用系统 DNS -->
      <div
        v-if="visitedTabs.has('dns')"
        v-show="tab === 'dns'"
      >
        <ShareRegionDnsList
          v-model="form.dns"
          :in-cn="inCn"
          hide-title
        />
      </div>
    </div>

    <!-- 底栏:取消 / 保存固定在内容区下面,与 v0.1.331 一致 -->
    <template #footer>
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
        :disabled="saving"
        @click="submit"
      >
        <span
          v-if="saving"
          class="loading loading-spinner loading-xs"
        />
        {{ $t('save') }}
      </button>
    </template>
  </DialogWrapper>
</template>

<script setup lang="ts">
import {
  SHARE_REGION_LIMITS,
  type OpenboxShareGroupDns,
  type OpenboxShareRegionGroup,
  type OpenboxShareRule,
  type OpenboxShareRuleType,
} from '@/api/clientApp'
import RuleImportDialog from '@/components/clientapp/RuleImportDialog.vue'
import ShareRegionDnsList from '@/components/clientapp/ShareRegionDnsList.vue'
import CountryFlag from '@/components/common/CountryFlag.vue'
import CountrySelect from '@/components/common/CountrySelect.vue'
import DialogWrapper from '@/components/common/DialogWrapper.vue'
import TagInput from '@/components/common/TagInput.vue'
import GeoRuleValue from '@/components/routing/GeoRuleValue.vue'
import RuleUrlValue from '@/components/routing/RuleUrlValue.vue'
import { COUNTRIES, countryName, findCountry } from '@/constant/countries'
import { WAN_UPSTREAM, regionDnsDefaults } from '@/constant/shareRegionDns'
import { showNotification } from '@/helper/notification'
import { canFormatRule, formatRuleTags } from '@/helper/ruleFormat'
import { ADDRESS_SEPARATOR, splitTags } from '@/helper/tagInput'
import {
  Bars3Icon,
  LockClosedIcon,
  PlusIcon,
  TrashIcon,
  XMarkIcon,
} from '@heroicons/vue/24/outline'
import * as ipaddr from 'ipaddr.js'
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import Draggable from 'vuedraggable'

type Tab = 'name' | 'rules' | 'dns'
// 规则行要一个稳定的 key 给拖动排序用:类型和值都会被改,不能拿它们当 key
type RuleRow = OpenboxShareRule & { key: number }
type Form = {
  id: string
  name: string
  description: string
  regions: string[]
  regionMatch: 'inside' | 'outside'
  isDefault: boolean
  rules: RuleRow[]
  catchAll: 'direct' | 'proxy'
  dns: OpenboxShareGroupDns
}
let ruleKeySeed = 0

const props = defineProps<{
  modelValue: boolean
  // null = 新建
  group: OpenboxShareRegionGroup | null
  groups: OpenboxShareRegionGroup[]
  defaults: OpenboxShareRegionGroup[]
  lanSubnets: string[]
  saving: boolean
}>()
const emit = defineEmits<{
  'update:modelValue': [value: boolean]
  saved: [group: OpenboxShareRegionGroup]
}>()

const { locale } = useI18n()

const isOpen = computed({
  get: () => props.modelValue,
  set: (v: boolean) => emit('update:modelValue', v),
})

const TABS: { key: Tab; label: string }[] = [
  { key: 'name', label: 'cfName' },
  { key: 'rules', label: 'rules' },
  { key: 'dns', label: 'shareRegionsDnsTitle' },
]

const clone = <T,>(value: T): T => JSON.parse(JSON.stringify(value)) as T

const form = ref<Form | null>(null)
const tab = ref<Tab>('name')
// 和上游一样按访问懒挂载页签,访问过的页签只隐藏不销毁(切走再回来输入草稿还在)
const visitedTabs = ref(new Set<Tab>(['name']))
watch(tab, (value) => {
  visitedTabs.value.add(value)
})

const newId = () => {
  const used = new Set(props.groups.map((g) => g.id))
  for (;;) {
    const id = `g${Math.random().toString(36).slice(2, 8)}`
    if (!used.has(id)) return id
  }
}

watch(
  () => props.modelValue,
  (open) => {
    if (!open) return
    tab.value = 'name'
    visitedTabs.value = new Set(['name'])
    const g = props.group
    form.value = g
      ? {
          id: g.id,
          name: g.name,
          description: g.description ?? '',
          regions: [...g.regions],
          regionMatch: g.regionMatch === 'outside' ? 'outside' : 'inside',
          isDefault: g.default === true,
          rules: clone(g.rules).map((r) => ({ ...r, key: ++ruleKeySeed })),
          catchAll: g.catchAll,
          dns: clone(g.dns),
        }
      : {
          id: newId(),
          name: '',
          description: '',
          regions: [],
          regionMatch: 'inside',
          isDefault: false,
          rules: [],
          catchAll: 'direct',
          dns: regionDnsDefaults('intl'),
        }
  },
  { immediate: true },
)

const regionName = (code: string) => {
  const c = findCountry(code)
  return c ? countryName(c, locale.value) : code
}

// 这一组含不含中国大陆:「在这些地区」里有 CN,或「在这些地区之外」里没有 CN
const inCnOf = (f: Form) =>
  f.regionMatch === 'outside' ? !f.regions.includes('CN') : f.regions.includes('CN')
const inCn = computed(() => (form.value ? inCnOf(form.value) : false))

// 别的组已经占了的地区:一个地区只能属于一组(后端也这么校验)。
// 选择器里直接不给这些,省得选完才在保存时被打回来。
const claimedRegions = computed(() => {
  const mine = form.value?.id
  return new Set(
    props.groups
      .filter((g) => g.id !== mine && g.regionMatch !== 'outside')
      .flatMap((g) => g.regions),
  )
})
// 可选的地区:去掉已经在这一组里的和别的组占着的,按当前语言的国家名排序
const availableRegions = computed(() => {
  const mine = new Set(form.value?.regions || [])
  const outside = form.value?.regionMatch === 'outside'
  return COUNTRIES.filter(
    (c) => !mine.has(c.code) && (outside || !claimedRegions.value.has(c.code)),
  )
    .sort((a, b) =>
      countryName(a, locale.value).localeCompare(countryName(b, locale.value), locale.value),
    )
    .map((c) => c.code)
})

// 地区一改,DNS 还是旧预设的就跟着换成新预设(用户自己改过的不动)
const syncDnsPreset = (was: boolean) => {
  const f = form.value
  if (!f) return
  const now = inCnOf(f)
  if (
    now !== was &&
    JSON.stringify(f.dns) === JSON.stringify(regionDnsDefaults(was ? 'cn' : 'intl'))
  ) {
    f.dns = regionDnsDefaults(now ? 'cn' : 'intl')
  }
}

const addRegion = (code: string) => {
  const f = form.value
  const upper = String(code || '')
    .trim()
    .toUpperCase()
  if (!f || !upper || f.regions.includes(upper)) return
  const was = inCnOf(f)
  f.regions.push(upper)
  syncDnsPreset(was)
}

const removeRegion = (code: string) => {
  const f = form.value
  if (!f) return
  const was = inCnOf(f)
  f.regions = f.regions.filter((c) => c !== code)
  syncDnsPreset(was)
}

const setMatch = (match: 'inside' | 'outside') => {
  const f = form.value
  if (!f || f.regionMatch === match) return
  const was = inCnOf(f)
  f.regionMatch = match
  syncDnsPreset(was)
}

// ---- 规则 ----

const RULE_TYPES: { type: OpenboxShareRuleType; labelKey: string; placeholderKey: string }[] = [
  {
    type: 'domainSuffix',
    labelKey: 'routingPolicyDomainSuffix',
    placeholderKey: 'routingPolicyRuleDomainSuffixPlaceholder',
  },
  {
    type: 'domain',
    labelKey: 'routingPolicyDomain',
    placeholderKey: 'routingPolicyRuleDomainPlaceholder',
  },
  {
    type: 'domainKeyword',
    labelKey: 'routingPolicyDomainKeyword',
    placeholderKey: 'routingPolicyRuleDomainKeywordPlaceholder',
  },
  {
    type: 'ipcidr',
    labelKey: 'routingPolicyIpCidr',
    placeholderKey: 'routingPolicyRuleIpCidrPlaceholder',
  },
  {
    type: 'geosite',
    labelKey: 'routingPolicyGeosite',
    placeholderKey: 'routingPolicyRuleGeoPlaceholder',
  },
  {
    type: 'geoip',
    labelKey: 'routingPolicyGeoip',
    placeholderKey: 'routingPolicyRuleGeoPlaceholder',
  },
  {
    type: 'ruleUrl',
    labelKey: 'routingPolicyRuleUrl',
    placeholderKey: 'routingPolicyRuleUrlPlaceholder',
  },
]
const ACTIONS: { value: 'direct' | 'proxy'; labelKey: string }[] = [
  { value: 'direct', labelKey: 'shareRegionsActionDirect' },
  { value: 'proxy', labelKey: 'shareRegionsActionProxy' },
]

const placeholderOf = (type: string) =>
  RULE_TYPES.find((r) => r.type === type)?.placeholderKey || 'routingPolicyRuleDomainPlaceholder'

// 新行沿用上一行的走向
const addRule = () => {
  const f = form.value
  if (!f) return
  const last = f.rules[f.rules.length - 1]
  f.rules.push({
    key: ++ruleKeySeed,
    type: 'domainSuffix',
    value: '',
    action: last?.action || 'direct',
  })
}

// 同一类型里别的行已经选过的值,选择器里不再给
const excludeOf = (index: number) => {
  const rules = form.value?.rules || []
  return rules.filter((r, i) => i !== index && r.type === rules[index]?.type).map((r) => r.value)
}

// 规则行的标签输入:还没回车提交的那半行文字放在各自的 pending 里,保存前统一 commit() 收进标签
const tagInputs = new Map<number, { commit: () => string[] }>()
const setTagInput = (key: number, el: unknown) => {
  if (el) tagInputs.set(key, el as { commit: () => string[] })
  else tagInputs.delete(key)
}

// 格式化:把这一行里的每个值按类型削一遍(URL → 域名、co.uk 不被削成 co.uk、去重)
const formatRule = (row: RuleRow) => {
  if (!canFormatRule(row.type)) return
  tagInputs.get(row.key)?.commit()
  const tags = splitTags(row.value, ADDRESS_SEPARATOR)
  if (tags.length) row.value = formatRuleTags(row.type, tags).join(',')
}

// 一行里可能塞了多个值(空格、逗号、顿号隔开):导入计数和保存都按拆开后的值算
const partsOf = (row: RuleRow) =>
  row.type === 'geosite' || row.type === 'geoip' || row.type === 'ruleUrl'
    ? [row.value.trim()].filter(Boolean)
    : splitTags(row.value, ADDRESS_SEPARATOR)

// 家里局域网网段:路由器自动加,只读。规则里已经写了同一网段就不重复显示
const normCidr = (raw: string) => {
  const v = raw.trim()
  return ipaddr.IPv4.isValidCIDRFourPartDecimal(v)
    ? `${ipaddr.IPv4.networkAddressFromCIDR(v).toString()}/${v.split('/')[1]}`
    : v
}
const lanRows = computed(() => {
  const have = new Set(
    (form.value?.rules || [])
      .filter((r) => r.type === 'ipcidr')
      .flatMap(partsOf)
      .map(normCidr),
  )
  return (props.lanSubnets || []).filter((s) => !have.has(normCidr(s)))
})

// 规则值校验(和后端 engine/share-regions.mjs 同一套,后端才是权威)
const GEO_RE = /^[a-z0-9!@._-]{1,80}$/
const DOMAIN_RE = /^[A-Za-z0-9*_.-]{1,253}$/
const URL_RE = /^https?:\/\/\S+$/i
const isIpOrCidr = (raw: string) =>
  ipaddr.IPv4.isValidFourPartDecimal(raw) ||
  ipaddr.IPv6.isValid(raw) ||
  ipaddr.IPv4.isValidCIDRFourPartDecimal(raw) ||
  ipaddr.IPv6.isValidCIDR(raw)
const ruleValueOk = (type: string, value: string) => {
  if (type === 'geosite' || type === 'geoip') return GEO_RE.test(value)
  if (type === 'ipcidr') return isIpOrCidr(value)
  if (type === 'ruleUrl')
    return URL_RE.test(value) && value.length <= SHARE_REGION_LIMITS.ruleUrlMax
  return DOMAIN_RE.test(value)
}

// ---- 导入规则(从规则集网址预览后追加明细)----

const showImport = ref(false)
const filledRules = () => (form.value?.rules || []).filter((r) => r.value.trim())
const importMax = computed(() =>
  Math.max(0, SHARE_REGION_LIMITS.rulesPerGroup - filledRules().flatMap(partsOf).length),
)
const IMPORT_TYPES: Record<string, OpenboxShareRuleType | undefined> = {
  domain: 'domain',
  domain_suffix: 'domainSuffix',
  domain_keyword: 'domainKeyword',
  ip_cidr: 'ipcidr',
}
const onImport = (entries: { type: string; value: string }[]) => {
  const f = form.value
  if (!f) return
  const kept = filledRules()
  // 走向沿用最后一行;一行都没有时,和「其余流量」相反(其余走哪边,导入的就走另一边)
  const action = kept[kept.length - 1]?.action || (f.catchAll === 'proxy' ? 'direct' : 'proxy')
  f.rules = [
    ...kept,
    ...entries.flatMap((e) => {
      const type = IMPORT_TYPES[e.type]
      return type ? [{ key: ++ruleKeySeed, type, value: e.value, action }] : []
    }),
  ]
}

// ---- 提交 ----

const submit = () => {
  const f = form.value
  if (!f || props.saving) return
  tagInputs.forEach((input) => input.commit())
  const name = f.name.trim()
  if (!name) {
    tab.value = 'name'
    showNotification({ content: 'shareRegionsErrName', type: 'alert-error' })
    return
  }
  if (f.regionMatch === 'outside' && !f.regions.length) {
    tab.value = 'name'
    showNotification({ content: 'shareRegionsErrOutsideEmpty', type: 'alert-error' })
    return
  }
  // 一个地区只能属于一组:「在这些地区」里不能出现别的组已经用过的
  if (f.regionMatch !== 'outside') {
    const taken = f.regions.find((c) => claimedRegions.value.has(c))
    if (taken) {
      tab.value = 'name'
      showNotification({
        content: 'shareRegionsErrRegionTaken',
        params: { region: regionName(taken) },
        type: 'alert-error',
      })
      return
    }
  }
  if (
    inCnOf(f) &&
    [f.dns.proxy, ...f.dns.proxyExtras.map((x) => x.server)].includes(WAN_UPSTREAM)
  ) {
    tab.value = 'dns'
    showNotification({ content: 'shareRegionsDnsSystemNotInCn', type: 'alert-error' })
    return
  }
  const rules = f.rules.flatMap((r) =>
    partsOf(r).map((value) => ({ type: r.type, value, action: r.action })),
  )
  const bad = rules.findIndex((r) => !ruleValueOk(r.type, r.value))
  if (bad >= 0) {
    tab.value = 'rules'
    showNotification({
      content: 'shareRegionsErrRule',
      params: { index: String(bad + 1), value: rules[bad].value },
      type: 'alert-error',
    })
    return
  }
  const group: OpenboxShareRegionGroup = {
    id: f.id,
    name,
    description: f.description.trim(),
    regions: [...f.regions],
    ...(f.regionMatch === 'outside' ? { regionMatch: 'outside' as const } : {}),
    ...(f.isDefault ? { default: true } : {}),
    rules,
    catchAll: f.catchAll,
    dns: f.dns,
  }
  emit('saved', group)
}
</script>
