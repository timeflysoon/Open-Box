<template>
  <!-- 带搜索的图标/国家选择器。不用原生 <select>:它既放不下国旗,也没法打字筛选。
       面板 Teleport 到 #app-content 并用 fixed 定位(见 composables/anchoredDropdown.ts)
       ——留在原地会被弹窗的 overflow 裁掉,只露出上面一小截。 -->
  <div :class="iconOnly ? 'w-auto shrink-0' : 'w-full'">
    <div
      ref="triggerRef"
      tabindex="0"
      role="button"
      class="input input-sm hover:border-base-content/30 flex cursor-pointer items-center gap-1.5"
      :class="iconOnly ? 'w-16 justify-center px-2' : 'w-full'"
      @click="toggle"
      @keydown.enter.prevent="toggle"
    >
      <CountryFlag
        :code="modelValue || placeholderFlag"
        :size="iconOnly ? 20 : 16"
        :title="label"
      />
      <span
        v-if="!iconOnly"
        class="min-w-0 flex-1 truncate text-left"
        :class="{ 'text-base-content/40': !label }"
      >
        {{ label || placeholder }}
      </span>
      <ChevronDownIcon class="text-base-content/40 h-3.5 w-3.5 shrink-0" />
    </div>
    <Teleport to="#app-content">
      <div
        v-if="open"
        ref="panelRef"
        class="app-popover border-base-content/10 z-[1000] flex flex-col rounded-lg border p-2 shadow-lg"
        :style="style"
      >
        <!-- 搜索框用全局那个 TextInput(带清除按钮),和别处的搜索长一样。
             给了 fill-name 时右侧多一个「带入名称」按钮:把名称填进搜索框,省得手打。 -->
        <div
          v-if="hasFillName"
          class="join w-full"
        >
          <TextInput
            v-model="keyword"
            class="join-item min-w-0 flex-1"
            :placeholder="searchPlaceholder"
            clearable
          />
          <button
            type="button"
            class="btn btn-sm join-item shrink-0 font-normal"
            :disabled="!fillNameValue"
            @click.stop="fillFromName"
          >
            {{ $t('iconFillName') }}
          </button>
        </div>
        <TextInput
          v-else
          v-model="keyword"
          :placeholder="searchPlaceholder"
          clearable
        />
        <!-- 分类:图标一多就得分,不然找个公司要在几十面国旗里翻。
           只有真给了公司图标的地方才显示这一行(比如地区关键词那边就只能选国家)。
           后两栏是联网搜索第三方图标库(igoutu / iconify),选中即下载到本地。 -->
        <div
          v-if="brands"
          role="tablist"
          v-segmented
          class="tabs-box tabs tabs-xs mt-1 w-full"
        >
          <a
            v-for="tab in CATEGORY_TABS"
            :key="tab.key"
            role="tab"
            :class="['tab flex-1', category === tab.key && 'tab-active']"
            :aria-label="tab.key === 'igoutu' ? $t('iconIgoutuAllOnlineHeader') : tab.key === 'iconify' ? $t('iconIconifyAllOnlineHeader') : undefined"
            @click.stop="category = tab.key"
          >
            {{ $t(tab.labelKey) }}
          </a>
        </div>

        <ul class="mt-1 min-h-0 flex-1 overflow-y-auto">
          <!-- ============ 在线图标库(igoutu / iconify) ============ -->
          <template v-if="online">
            <!-- 已经下载到本地的:排在最上面,顺手能删 -->
            <template v-if="downloadedOptions.length">
              <li class="text-base-content/45 flex items-center gap-1.5 px-2 pt-1 pb-0.5 text-[11px]">
                <span class="truncate">{{ $t('iconIgoutuDownloaded') }}</span>
                <span class="ml-auto shrink-0">{{ downloadedOptions.length }}</span>
              </li>
              <li
                v-for="d in downloadedOptions"
                :key="d.id"
              >
                <div
                  class="hover:bg-base-200 flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-sm"
                  :class="{ 'bg-base-200': d.code === modelValue }"
                >
                  <button
                    type="button"
                    class="flex min-w-0 flex-1 items-center gap-2 text-left"
                    :data-active="d.code === modelValue"
                    @click="choose(d.code)"
                  >
                    <CountryFlag
                      :code="d.code"
                      :size="16"
                    />
                    <span class="truncate">{{ d.label }}</span>
                  </button>
                  <button
                    type="button"
                    class="btn btn-ghost btn-xs btn-square shrink-0"
                    :class="
                      deleteBlocked(d)
                        ? 'text-base-content/25 cursor-not-allowed'
                        : 'text-base-content/40 hover:text-error'
                    "
                    :aria-disabled="deleteBlocked(d) ? 'true' : undefined"
                    :title="deleteTip(d)"
                    :disabled="deletingId === d.id"
                    @click.stop="removeDownloaded(d)"
                  >
                    <TrashIcon class="h-3.5 w-3.5" />
                  </button>
                </div>
              </li>
            </template>

            <!-- 在线结果:标题 + 命中总数。标题用通用的「在线结果」,页签上再用带库名的
                 完整说法(igoutu 在线结果 / iconify 在线结果)给读屏 -->
            <li class="text-base-content/45 flex items-center gap-1.5 px-2 pt-1.5 pb-0.5 text-[11px]">
              <span class="truncate">{{ online ? $t('iconIgoutuOnlineResults') : '' }}</span>
              <span
                v-if="searched && !searching && !searchError && resultTotal > 0"
                class="ml-auto shrink-0"
              >
                {{ $t('iconIgoutuTotalCount', { count: String(resultTotal) }) }}
              </span>
            </li>
            <li
              v-if="searching"
              class="text-base-content/50 px-2 py-3 text-center text-xs"
            >
              {{ $t(searchingKey) }}
            </li>
            <li
              v-else-if="searchError"
              class="text-error px-2 py-3 text-center text-xs"
            >
              {{ $t(searchFailedKey, { error: searchError }) }}
            </li>
            <li
              v-else-if="!keyword.trim()"
              class="text-base-content/50 px-2 py-3 text-center text-xs"
            >
              {{ $t(onlineEmptyHintKey) }}
            </li>
            <li
              v-else-if="!onlineItems.length"
              class="text-base-content/50 px-2 py-3 text-center text-xs"
            >
              {{ $t(onlineEmptyKey) }}
            </li>
            <li
              v-else
              class="px-1 py-1"
            >
              <div class="grid grid-cols-6 gap-1">
                <button
                  v-for="item in onlineItems"
                  :key="item.id"
                  type="button"
                  class="hover:bg-base-200 relative flex aspect-square items-center justify-center rounded-md"
                  :class="item.code === modelValue && 'bg-base-200'"
                  :title="item.name"
                  :disabled="downloadingId === item.id"
                  @click="pickOnline(item)"
                >
                  <img
                    :src="item.previewUrl"
                    :alt="item.name"
                    class="pointer-events-none h-7 w-7 object-contain"
                    loading="lazy"
                  />
                  <!-- 正在下载 / 已下载的角标 -->
                  <span
                    v-if="downloadingId === item.id"
                    class="loading loading-spinner loading-xs absolute right-0.5 bottom-0.5"
                  />
                  <span
                    v-else-if="item.downloaded"
                    class="bg-base-content/70 absolute right-0.5 bottom-0.5 h-1.5 w-1.5 rounded-full"
                  />
                </button>
              </div>
            </li>
            <!-- 来源署名:和上游一样链到图标站本身 -->
            <li class="text-base-content/40 flex justify-end px-2 pt-1 text-[11px]">
              <a
                :href="onlineHome"
                target="_blank"
                rel="noopener noreferrer"
                class="hover:text-base-content/70 transition-colors"
                @click.stop
              >
                {{ category }}
              </a>
            </li>
          </template>

          <!-- ============ 内置图标 ============ -->
          <template v-else>
            <li
              v-for="b in brandOptions"
              :key="b.value"
            >
              <button
                type="button"
                class="hover:bg-base-200 flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left text-sm"
                :class="{ 'bg-base-200': b.value === modelValue }"
                :data-active="b.value === modelValue"
                @click="choose(b.value)"
              >
                <CountryFlag
                  :code="b.value"
                  :size="16"
                />
                <span class="truncate">{{ b.label }}</span>
              </button>
            </li>
            <li
              v-for="m in miscOptions"
              :key="m.value"
            >
              <button
                type="button"
                class="hover:bg-base-200 flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left text-sm"
                :class="{ 'bg-base-200': m.value === modelValue }"
                :data-active="m.value === modelValue"
                @click="choose(m.value)"
              >
                <CountryFlag
                  :code="m.value"
                  :size="16"
                />
                <span class="truncate">{{ m.label }}</span>
              </button>
            </li>
            <!-- 可清空时给一条「无」:图标是可选的,选错了得有路退回去 -->
            <!-- 地球图标排在国旗前面:跨地区的组(所有-自动、回国)配国旗都不对,
               这几个才是它们该用的。 -->
            <li
              v-for="g in globeOptions"
              :key="g.value"
            >
              <button
                type="button"
                class="hover:bg-base-200 flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left text-sm"
                :class="{ 'bg-base-200': g.value === modelValue }"
                :data-active="g.value === modelValue"
                @click="choose(g.value)"
              >
                <CountryFlag
                  :code="g.value"
                  :size="16"
                />
                <span class="truncate">{{ g.label }}</span>
              </button>
            </li>
            <!-- 本地下载的第三方图标也列进来,不然选过之后想再选一次得先打开联网那一栏 -->
            <li
              v-for="d in localDownloadedOptions"
              :key="d.id"
            >
              <button
                type="button"
                class="hover:bg-base-200 flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left text-sm"
                :class="{ 'bg-base-200': d.code === modelValue }"
                :data-active="d.code === modelValue"
                @click="choose(d.code)"
              >
                <CountryFlag
                  :code="d.code"
                  :size="16"
                />
                <span class="truncate">{{ d.label }}</span>
              </button>
            </li>
            <li v-if="clearable">
              <button
                type="button"
                class="hover:bg-base-200 text-base-content/60 flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left text-sm"
                :class="{ 'bg-base-200': !modelValue }"
                @click="choose('')"
              >
                {{ $t('groupIconNone') }}
              </button>
            </li>
            <li
              v-for="c in filtered"
              :key="c.code"
            >
              <button
                type="button"
                class="hover:bg-base-200 flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left text-sm"
                :class="{ 'bg-base-200': c.code === modelValue }"
                :data-active="c.code === modelValue"
                @click="choose(c.code)"
              >
                <CountryFlag
                  :code="c.code"
                  :size="16"
                />
                <span class="truncate">{{ c.label }}</span>
              </button>
            </li>
            <li
              v-if="!filtered.length && !brandOptions.length && !globeOptions.length && !miscOptions.length && !localDownloadedOptions.length"
              class="text-base-content/50 px-2 py-3 text-center text-xs"
            >
              {{ $t('subscriptionRenameCountryNoMatch') }}
            </li>
          </template>
        </ul>
      </div>
    </Teleport>
  </div>
</template>

<script setup lang="ts">
import CountryFlag from '@/components/common/CountryFlag.vue'
import TextInput from '@/components/common/TextInput.vue'
import {
  downloadIconifyIcon,
  downloadIgoutuIcon,
  type OnlineIcon,
  searchIconifyIcons,
  searchIgoutuIcons,
} from '@/api/icons'
import { useAnchoredDropdown } from '@/composables/anchoredDropdown'
import { BRANDS, BRAND_PREFIX, brandName, findBrand } from '@/constant/brands'
import {
  COUNTRIES,
  GLOBE_ICONS,
  countryName,
  findCountry,
  globeIconKey,
} from '@/constant/countries'
import { MISC_ICONS, MISC_PREFIX, findMiscIcon, miscIconName } from '@/constant/misc-icons'
import { showNotification } from '@/helper/notification'
import { loadCustomIcons, removeCustomIconEverywhere, upsertCustomIcon, customIcons } from '@/store/customIcons'
import { ChevronDownIcon, TrashIcon } from '@heroicons/vue/24/outline'
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'

const props = defineProps<{
  // ISO 3166-1 alpha-2;空/未定义 = 还没选(老记录里这个字段可能压根没有)
  modelValue?: string
  // 还没选国家时显示的文字(老档案里手写的地区名就放在这儿,不会被悄悄清掉)
  placeholder?: string
  // 列表顶上多给一条「无」,用来清空选择
  clearable?: boolean
  // 列出地球图标(节点组用;地区关键词那边必须选真国家)
  globes?: boolean
  // 列出公司/服务图标(策略、节点组用)。给了它才会出现「全部/地区/公司/其他/igoutu/iconify」分类
  brands?: boolean
  // 只给这些国家可选(按给定顺序,不再按名字排)。调用方用它把范围收窄到
  // "当前节点里真有的国家"——给一个选了也没用的选项没有意义。
  only?: string[]
  // 只显示图标、不显示名称(路由器标识里的图标选择器用)
  iconOnly?: boolean
  // 没选时,占位文字前面显示的图标代码
  placeholderFlag?: string
  // 512:给了就在搜索框右侧显示「带入名称」按钮，点了把名称填进搜索框（空名称时禁用）
  fillName?: string
}>()

const emit = defineEmits<{ 'update:modelValue': [string] }>()

const { t, locale } = useI18n()
const keyword = ref('')
const hasFillName = computed(() => props.fillName !== undefined)
const fillNameValue = computed(() => (props.fillName || '').trim())

const { open, triggerRef, panelRef, style, toggle, close } = useAnchoredDropdown({
  // 多了两栏联网搜索,窗口宽一点才排得下六个页签
  minWidth: props.brands ? 384 : 256,
  maxHeight: props.brands ? 360 : 320,
})

type Category = 'all' | 'regions' | 'brands' | 'misc' | 'igoutu' | 'iconify'
const CATEGORY_TABS: { key: Category; labelKey: string }[] = [
  { key: 'all', labelKey: 'iconCategoryAll' },
  { key: 'regions', labelKey: 'iconCategoryRegions' },
  { key: 'brands', labelKey: 'iconCategoryBrands' },
  { key: 'misc', labelKey: 'iconCategoryMisc' },
  { key: 'igoutu', labelKey: 'iconCategoryIgoutu' },
  { key: 'iconify', labelKey: 'iconCategoryIconify' },
]
const category = ref<Category>('all')

// igoutu / iconify 这两栏不是本地目录,是联网搜索:选中就下载到本地(见 pickOnline)
const online = computed(() => category.value === 'igoutu' || category.value === 'iconify')
const keywordKey = computed(() => (category.value === 'iconify' ? 'iconify' : 'igoutu'))
const searchPlaceholder = computed(() => {
  if (category.value === 'igoutu') return t('iconIgoutuSearchPlaceholder')
  if (category.value === 'iconify') return t('iconIconifySearchPlaceholder')
  return t('subscriptionRenameCountrySearch')
})
const searchingKey = computed(() => (keywordKey.value === 'iconify' ? 'iconIconifySearching' : 'iconIgoutuSearching'))
const searchFailedKey = computed(() =>
  keywordKey.value === 'iconify' ? 'iconIconifySearchFailed' : 'iconIgoutuSearchFailed',
)
const onlineEmptyHintKey = computed(() =>
  keywordKey.value === 'iconify' ? 'iconIconifyEmptyHint' : 'iconIgoutuEmptyHint',
)
const onlineEmptyKey = computed(() => (keywordKey.value === 'iconify' ? 'iconIconifyNoMatch' : 'iconIgoutuNoMatch'))
const onlineHome = computed(() =>
  keywordKey.value === 'iconify' ? 'https://icon-sets.iconify.design' : 'https://igoutu.cn',
)

const label = computed(() => {
  if (props.modelValue && props.modelValue.startsWith('globe:'))
    return t(globeIconKey(props.modelValue))
  const brand = findBrand(props.modelValue)
  if (brand) return brandName(brand, locale.value)
  const misc = findMiscIcon(props.modelValue)
  if (misc) return miscIconName(misc, locale.value)
  const custom = customIcons.value.find((i) => i.code === props.modelValue)
  if (custom) return custom.name
  const c = findCountry(props.modelValue || '')
  return c ? countryName(c, locale.value) : ''
})

const matches = (kw: string, ...fields: string[]) =>
  !kw || fields.some((f) => f.toLowerCase().includes(kw))

const options = computed(() => {
  if (props.only) {
    // 保持调用方给的顺序:那个顺序本身带着信息(比如按节点数从多到少)
    return props.only
      .map((code) => findCountry(code))
      .filter((c): c is NonNullable<typeof c> => Boolean(c))
      .map((c) => ({ code: c.code, label: countryName(c, locale.value) }))
  }
  return COUNTRIES.map((c) => ({ code: c.code, label: countryName(c, locale.value) })).sort(
    (a, b) => a.label.localeCompare(b.label, locale.value),
  )
})

// 代码和名字都能搜:输 "jp" 和输 "日本" 都该找到日本
// 地球图标只在明确要的地方给(节点组图标);地区关键词那边必须是真国家,不能选地球。
// 「其他」那一栏:交通、运动、花草、建筑、家居、性别这些通用图标。
// 和公司图标同一个开关——它们都是"给这个组挑个记号",不是地区绑定。
const miscOptions = computed(() => {
  if (!props.brands || category.value === 'regions' || category.value === 'brands') return []
  const kw = keyword.value.trim().toLowerCase()
  return MISC_ICONS.filter((i) => matches(kw, i.zh, i.en, i.id, ...i.keywords)).map((i) => ({
    value: `${MISC_PREFIX}${i.id}`,
    label: miscIconName(i, locale.value),
  }))
})

const globeOptions = computed(() => {
  if (!props.globes || category.value === 'brands' || category.value === 'misc') return []
  const kw = keyword.value.trim().toLowerCase()
  return GLOBE_ICONS.map((value) => ({ value, label: t(globeIconKey(value)) })).filter((g) =>
    matches(kw, g.label),
  )
})

// 公司图标:中英文名和关键词一起参与检索——输「奈飞」「netflix」「nf」都该找到它。
const brandOptions = computed(() => {
  if (!props.brands || category.value === 'regions' || category.value === 'misc') return []
  const kw = keyword.value.trim().toLowerCase()
  return BRANDS.filter((b) => matches(kw, b.zh, b.en, b.id, ...b.keywords)).map((b) => ({
    value: `${BRAND_PREFIX}${b.id}`,
    label: brandName(b, locale.value),
  }))
})

// 「全部」那栏里把下载过的第三方图标也带上(只在搜索词为空或命中时列),
// 免得为了再选一次还得切到联网那一栏
const localDownloadedOptions = computed(() => {
  if (online.value) return []
  if (category.value === 'regions' || category.value === 'brands' || category.value === 'misc') return []
  const kw = keyword.value.trim().toLowerCase()
  return customIcons.value
    .filter((i) => matches(kw, i.name, i.enName, i.id, ...(i.keywords || [])))
    .map((i) => ({ id: i.id, code: i.code, label: i.name }))
})

const filtered = computed(() => {
  if (category.value === 'brands' || category.value === 'misc') return []
  const kw = keyword.value.trim().toLowerCase()
  if (!kw) return options.value
  return options.value.filter((c) =>
    matches(kw, c.label, c.code, ...(findCountry(c.code)?.keywords || [])),
  )
})

// ---------------------------------------------------------------- 联网搜索

const onlineItems = ref<OnlineIcon[]>([])
const resultTotal = ref(0)
const searched = ref('')
const searching = ref(false)
const searchError = ref('')
const downloadingId = ref('')
const deletingId = ref('')
let controller: AbortController | null = null
let debounceTimer: number | undefined

const scope = computed(() => (category.value === 'iconify' ? 'iconify' : 'igoutu'))

// 已下载的(本地)里挑出当前这一栏的来源,再按搜索词过滤
const downloadedOptions = computed(() => {
  if (!online.value) return []
  const kw = keyword.value.trim().toLowerCase()
  return customIcons.value
    .filter((i) => i.source === scope.value)
    .filter((i) => matches(kw, i.name, i.enName, i.id, ...(i.keywords || [])))
    .map((i) => ({
      id: i.id,
      code: i.code,
      label: i.name,
      inUse: i.inUse,
      refCount: i.refCount,
      refs: i.refs || [],
    }))
})

type DownloadedOption = { id: string; code: string; label: string; inUse: boolean; refCount: number; refs: string[] }

const deleteBlocked = (d: DownloadedOption) => d.inUse || d.code === props.modelValue
const deleteTip = (d: DownloadedOption) => {
  if (d.code === props.modelValue) return t('iconIgoutuDeleteBlockedSelected')
  if (!d.inUse) return t('iconIgoutuDeleteTip')
  const refs = (d.refs || []).slice(0, 2).join(locale.value.startsWith('zh') ? '、' : ', ')
  if (d.refCount > 2 && refs) {
    return t('iconIgoutuDeleteBlockedInUseMore', { refs, count: String(d.refCount) })
  }
  if (refs) return t('iconIgoutuDeleteBlockedInUse', { refs })
  return t('iconIgoutuDeleteBlockedGeneric')
}

const runSearch = async () => {
  controller?.abort()
  searchError.value = ''
  const kw = keyword.value.trim()
  if (!online.value || !kw) {
    onlineItems.value = []
    resultTotal.value = 0
    searched.value = ''
    searching.value = false
    return
  }
  const ctrl = new AbortController()
  controller = ctrl
  searching.value = true
  try {
    const result =
      scope.value === 'iconify'
        ? await searchIconifyIcons(kw, { limit: 32, signal: ctrl.signal })
        : await searchIgoutuIcons(kw, { amount: 30, signal: ctrl.signal })
    if (ctrl.signal.aborted) return
    onlineItems.value = result.items
    resultTotal.value = result.total
    searched.value = result.query || kw
  } catch (e) {
    if (ctrl.signal.aborted) return
    onlineItems.value = []
    resultTotal.value = 0
    searchError.value = e instanceof Error ? e.message : String(e)
  } finally {
    if (!ctrl.signal.aborted) searching.value = false
  }
}

const scheduleSearch = () => {
  window.clearTimeout(debounceTimer)
  // 输入框每敲一个字就发一次请求太浪费,攒一下再发
  debounceTimer = window.setTimeout(() => void runSearch(), 350)
}

// 「带入名称」:把名称填进搜索框；联网页签里立即搜（不走 350ms 防抖），和上游一致。
// 关键词已经等于名称时再点一次，联网页签里重跑一次搜索。
let fillSearchImmediate = false
const fillFromName = () => {
  const name = fillNameValue.value
  if (!name) return
  if (keyword.value === name) {
    if (open.value && props.brands && online.value) void runSearch()
    return
  }
  if (online.value) fillSearchImmediate = true
  keyword.value = name
}

watch([category, keyword, open], () => {
  if (!open.value) return
  if (!online.value) {
    controller?.abort()
    searching.value = false
    onlineItems.value = []
    resultTotal.value = 0
    searched.value = ''
    return
  }
  if (fillSearchImmediate) {
    fillSearchImmediate = false
    window.clearTimeout(debounceTimer)
    void runSearch()
    return
  }
  // 切到联网那一栏、或者改了关键词:都重新搜
  if (!keyword.value.trim()) {
    void runSearch()
    return
  }
  scheduleSearch()
})

// 打开面板时把本地图标表刷一遍(别的窗口 / 别的页签可能刚下载过)
watch(open, (value) => {
  if (value) void loadCustomIcons({ force: true })
})

// 当前选中的是下载过的第三方图标时,先把本地图标表读进来,否则只显示一个兜底图
if (/^custom:/i.test(String(props.modelValue || ''))) void loadCustomIcons()

onBeforeUnmount(() => {
  window.clearTimeout(debounceTimer)
  controller?.abort()
})

// 选中在线结果:下载到本地,再回填短码。下载失败就提示,不改变当前选择。
const pickOnline = async (item: OnlineIcon) => {
  if (downloadingId.value) return
  downloadingId.value = item.id
  try {
    const result =
      scope.value === 'iconify'
        ? await downloadIconifyIcon(item, keyword.value)
        : await downloadIgoutuIcon(item, keyword.value)
    upsertCustomIcon(result.icon)
    const index = onlineItems.value.findIndex((i) => i.id === item.id)
    if (index >= 0) onlineItems.value[index] = { ...onlineItems.value[index], downloaded: true }
    showNotification({ content: 'iconIgoutuDownloadSuccess', params: { name: result.icon.name }, type: 'alert-success' })
    choose(result.icon.code)
  } catch (e) {
    showNotification({
      content: 'iconIgoutuDownloadFailed',
      params: { error: e instanceof Error ? e.message : String(e) },
      type: 'alert-error',
      timeout: 6000,
    })
  } finally {
    downloadingId.value = ''
  }
}

const removeDownloaded = async (d: DownloadedOption) => {
  if (deletingId.value || deleteBlocked(d)) return
  deletingId.value = d.id
  try {
    await removeCustomIconEverywhere(d.code)
    showNotification({ content: 'iconIgoutuDeleteSuccess', params: { name: d.label }, type: 'alert-success' })
    const index = onlineItems.value.findIndex((i) => i.code === d.code)
    if (index >= 0) onlineItems.value[index] = { ...onlineItems.value[index], downloaded: false }
  } catch (e) {
    const blockedRefs = (e as { refs?: string[] })?.refs || []
    showNotification({
      content: 'iconIgoutuDeleteFailed',
      params: { error: blockedRefs.length ? blockedRefs.slice(0, 2).join('、') : e instanceof Error ? e.message : String(e) },
      type: 'alert-error',
      timeout: 6000,
    })
  } finally {
    deletingId.value = ''
  }
}

const choose = (code: string) => {
  emit('update:modelValue', code)
  keyword.value = ''
  category.value = 'all'
  close()
}
</script>
