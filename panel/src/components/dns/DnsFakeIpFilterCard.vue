<template>
  <!-- 不进 FakeIP 的域名(mihomo fake-ip-filter,仅 Mihomo)。条目是 rule 模式写法,一行一条原样写进配置,存在档案 dns.fakeIpFilter。
       与「指定域名 DNS」是两件事:那张决定用哪个上游解析,这张决定发不发假 IP;与「域名过滤」也无关(那张是拦截)。 -->
  <!-- sing-box 内核下整张卡片锁死不可操作(inert:鼠标、键盘焦点、读屏都碰不到),开关显示关闭;不置灰。
       这份配置只有 Mihomo 会渲染,sing-box 的装配里根本没有 fake-ip-filter,后台不会跑任何东西;
       条目与设置原样留在档案里,切回 Mihomo 后恢复原开关状态。 -->
  <div
    class="card bg-base-100 border-base-300/60 border"
    :class="notMihomo && 'pointer-events-none select-none'"
    :inert="notMihomo || undefined"
  >
    <div class="card-body gap-3 p-4 text-sm">
      <div class="flex items-start gap-3">
        <input
          type="checkbox"
          class="toggle toggle-sm mt-0.5 shrink-0"
          :aria-label="$t('dnsFakeIpFilterTitle')"
          :checked="enabled && !notMihomo"
          :disabled="saving"
          @change="toggleMaster"
        >
        <div class="flex min-w-0 flex-1 flex-col gap-1">
          <div class="flex flex-wrap items-center gap-2">
            <h2 class="text-base font-semibold">{{ $t('dnsFakeIpFilterTitle') }}</h2>
            <span class="text-base-content/50 font-mono text-xs">fake-ip-filter</span>
            <span
              v-if="badge"
              class="badge badge-sm"
              :class="badge.cls"
            >{{ $t(badge.key) }}</span>
          </div>
          <p class="text-base-content/60 text-xs leading-relaxed">{{ $t('dnsFakeIpFilterDescription') }}</p>
        </div>
      </div>

      <!-- 模式切换 + 模式说明 + 按行选择。模式切换与名单一起等「保存」提交。 -->
      <div class="flex flex-wrap items-center gap-2">
        <div
          role="tablist"
          v-segmented
          class="tabs-box tabs tabs-xs"
        >
          <a
            v-for="m in MODES"
            :key="m"
            role="tab"
            class="tab"
            :class="[mode === m && 'tab-active', saving && 'tab-disabled']"
            :aria-selected="mode === m"
            @click="!saving && onModePick(m)"
          >
            {{ $t(MODE_LABEL_KEYS[m]) }}
          </a>
        </div>
        <HelpTrigger
          aria-haspopup="dialog"
          :aria-label="$t('dnsFakeIpFilterHelpLabel', { title: $t('dnsFakeIpFilterTitle') })"
          @click="openHelp"
        />
        <div class="ml-auto flex flex-wrap items-center justify-end gap-1">
          <p class="text-base-content/60 text-xs leading-relaxed">
            {{ $t('dnsFakeIpFilterSummary', { count: effectiveCount, state: $t(working ? 'dnsFakeIpFilterStateActive' : 'dnsFakeIpFilterStateInactive'), mode: $t(modeLabelKey) }) }}
          </p>
          <button
            type="button"
            class="btn btn-ghost btn-xs"
            :disabled="!selectableLines.length"
            @click="selectAllLines"
          >
            {{ $t('groupSelectAll') }}
          </button>
          <button
            type="button"
            class="btn btn-ghost btn-xs"
            :disabled="!selectableLines.length"
            @click="invertLines"
          >
            {{ $t('groupInvert') }}
          </button>
          <button
            type="button"
            class="btn btn-ghost btn-xs"
            :disabled="!selectedLines.size"
            @click="clearLines"
          >
            {{ $t('groupSelectNone') }}
          </button>
          <button
            v-if="selectedLines.size"
            type="button"
            class="btn btn-ghost btn-xs hover:text-error"
            :disabled="saving"
            @click="deleteSelectedLines"
          >
            {{ $t('dnsFakeIpFilterDeleteSelected', { count: selectedLines.size }) }}
          </button>
        </div>
      </div>

      <!-- FakeIP 没开时给出提示,条目仍可编辑并保留;内核不是 Mihomo 时整张卡片锁死。 -->
      <div class="flex flex-col gap-2">
        <p
          v-if="!fakeIpOn && !notMihomo"
          class="text-warning text-xs"
        >{{ $t('dnsFakeIpFilterNeedFakeIp') }}</p>

        <div class="border-base-300/60 bg-base-200/40 flex h-64 w-full min-w-0 flex-col overflow-hidden rounded-lg border">
          <div class="flex min-h-0 min-w-0 flex-1">
            <div
              class="text-base-content/40 border-base-300/60 relative w-10 shrink-0 select-none overflow-hidden border-r"
            >
              <!-- 行号也高亮:光标行号对不上文本,看不出来哪一行错。点行号切换该行的选中状态。 -->
              <div
                class="absolute inset-x-0 top-0 px-2 py-2 text-right font-mono text-xs leading-5"
                :style="{ transform: `translateY(${-scrollTop}px)` }"
              >
                <div
                  v-for="n in lineCountTotal"
                  :key="n"
                  class="cursor-pointer"
                  :class="[
                    (badLineSet.has(n) || selectedLines.has(n)) && 'rounded-sm',
                    badLineSet.has(n) ? 'text-error font-medium' : [wideSet.has(n) && 'text-info font-medium', selectedLines.has(n) && 'text-base-content'],
                  ]"
                  :style="lineBgStyle(n)"
                  @click="toggleLine(n)"
                >{{ n }}</div>
              </div>
            </div>
            <div class="relative h-full min-w-0 flex-1">
              <!-- 错误行高亮层:绝对定位、不接受鼠标,只画底色。
                   行高必须与 textarea 完全一致(text-xs + leading-5 = 20px),否则底色会错位。 -->
              <!-- 外层只负责裁剪(固定不动),内层随滚动平移。
                   不能把裁剪和平移放在同一个元素上:裁剪框会跟着上移,滚过第一屏后下面的行就整行没有底色。 -->
              <div
                v-if="badLines.length || selectedLines.size"
                class="pointer-events-none absolute inset-0 overflow-hidden"
                aria-hidden="true"
              >
                <div
                  class="px-2 py-2 font-mono text-xs leading-5"
                  :style="{ transform: `translateY(${-scrollTop}px)` }"
                >
                  <div
                    v-for="n in lineCountTotal"
                    :key="n"
                    :style="lineBgStyle(n)"
                  >&nbsp;</div>
                </div>
              </div>
              <textarea
                ref="textareaRef"
                v-model="draft"
                class="relative h-full w-full min-w-0 resize-none bg-transparent px-2 py-2 font-mono text-xs leading-5 whitespace-pre outline-none"
                wrap="off"
                spellcheck="false"
                autocomplete="off"
                :aria-label="$t('dnsFakeIpFilterTitle')"
                :placeholder="$t(placeholderKey)"
                @input="errors = []"
                @scroll="onScroll"
              />
            </div>
          </div>

          <!-- 输入框内的最底行:有错误才出现,正文区让出这一行,不遮挡内容与光标。 -->
          <div
            v-if="hasErrors"
            class="border-base-300/60 bg-base-100/60 relative flex h-8 shrink-0 items-center gap-1 border-t px-2 text-xs"
            aria-live="polite"
          >
            <ExclamationTriangleIcon
              class="text-error h-4 w-4 shrink-0"
              aria-hidden="true"
            />
            <button
              ref="errorCountRef"
              type="button"
              class="text-error hover:bg-error/10 shrink-0 -mx-1 cursor-pointer rounded px-1 text-xs whitespace-nowrap underline decoration-dotted underline-offset-2 hover:decoration-solid"
              aria-haspopup="dialog"
              :aria-expanded="errorDetailsOpen"
              @click="errorDetailsOpen = !errorDetailsOpen"
            >
              {{ errorCountLabel }}
            </button>
            <span
              class="text-error min-w-0 flex-1 truncate leading-5"
              :title="currentErrorText"
            >{{ currentErrorText }}</span>
            <span
              v-if="lineIssues.length > 1"
              class="flex shrink-0 items-center"
            >
              <button
                type="button"
                class="btn btn-ghost btn-xs btn-square"
                :aria-label="$t('dnsFakeIpFilterErrorPrev')"
                @click="prevError"
              >
                <ChevronLeftIcon class="h-4 w-4" />
              </button>
              <span
                class="text-base-content/60 min-w-7 shrink-0 px-0.5 text-center text-xs tabular-nums"
                aria-hidden="true"
              >{{ currentErrorIndex + 1 }}/{{ lineIssues.length }}</span>
              <button
                type="button"
                class="btn btn-ghost btn-xs btn-square"
                :aria-label="$t('dnsFakeIpFilterErrorNext')"
                @click="nextError"
              >
                <ChevronRightIcon class="h-4 w-4" />
              </button>
            </span>

            <div
              v-if="errorDetailsOpen"
              ref="errorPopoverRef"
              class="app-plain-table border-base-300 bg-base-100 absolute right-0 bottom-full z-30 mb-2 w-full max-w-xl rounded-xl border p-3 text-xs shadow-lg backdrop-blur-sm"
              role="dialog"
              :aria-label="$t('dnsFakeIpFilterErrorsTitle')"
            >
              <div class="mb-2 flex items-center justify-between gap-2">
                <span class="font-semibold">{{ $t('dnsFakeIpFilterErrorsTitle') }}</span>
                <button
                  type="button"
                  class="btn btn-ghost btn-xs"
                  @click="errorDetailsOpen = false"
                >
                  {{ $t('close') }}
                </button>
              </div>
              <table class="table-xs table w-full table-fixed">
                <colgroup>
                  <col>
                  <col class="w-14">
                  <col class="w-32">
                </colgroup>
                <thead>
                  <tr class="border-base-content/10 text-base-content/60 border-b">
                    <th scope="col" class="py-1 text-start font-medium">{{ $t('dnsFakeIpFilterErrorReason') }}</th>
                    <th scope="col" class="px-1 py-1 text-end font-medium">{{ $t('dnsFakeIpFilterErrorCount') }}</th>
                    <th scope="col" class="px-1 py-1 text-end font-medium">{{ $t('dnsFakeIpFilterErrorLines') }}</th>
                  </tr>
                </thead>
                <tbody>
                  <tr
                    v-for="(group, i) in errorGroups"
                    :key="i"
                    class="border-base-content/10 align-top border-b last:border-0"
                  >
                    <td class="py-1.5 pe-2 break-words">{{ group.message }}</td>
                    <td class="px-1 py-1.5 text-end tabular-nums">{{ group.count }}</td>
                    <td class="px-1 py-1.5">
                      <template v-if="group.ranges.length">
                        <template
                          v-for="(range, ri) in group.ranges.slice(0, MAX_ERROR_RANGES)"
                          :key="`${range.start}-${range.end}`"
                        >
                          <span v-if="ri" class="text-base-content/50">{{ lineListSeparator }}</span>
                          <button
                            type="button"
                            class="text-primary cursor-pointer tabular-nums hover:underline"
                            @click="jumpToErrorLine(range.start)"
                          >{{ rangeText(range) }}</button>
                        </template>
                        <span v-if="group.ranges.length > MAX_ERROR_RANGES" class="text-base-content/50">
                          {{ $t('dnsFakeIpFilterErrorEtc') }}
                        </span>
                      </template>
                      <span v-else class="text-base-content/50">—</span>
                    </td>
                  </tr>
                </tbody>
              </table>
            </div>
          </div>
        </div>

        <div class="flex items-center gap-2">
          <!-- 转换只对规则模式有效:集合模式的输入原样交给内核,没有可转的东西。 -->
          <button
            type="button"
            class="btn btn-ghost btn-sm shrink-0"
            :disabled="mode !== 'rule'"
            @click="showConvert = true"
          >
            {{ $t('dnsFakeIpFilterConvertButton') }}
          </button>
          <div class="ml-auto flex shrink-0 items-center gap-2">
            <span
              class="text-xs tabular-nums"
              :class="overLimit ? 'text-error' : 'text-base-content/50'"
            >{{ lineCount }} / {{ FAKE_IP_FILTER_MAX_LINES }}</span>
            <button
              type="button"
              class="btn btn-primary btn-sm"
              :disabled="saving || !dirty || overLimit || hasLineErrors"
              @click="save"
            >
              <span
                v-if="saving"
                class="loading loading-spinner loading-xs"
              />
              {{ $t('subscriptionSave') }}
            </button>
          </div>
        </div>
      </div>
    </div>

    <DnsFakeIpFilterHelpDialog v-model="helpOpen" />
    <DnsFakeIpFilterConvertDialog
      v-model="showConvert"
      @append="appendLines"
    />
  </div>
</template>

<script setup lang="ts">
import type { OpenboxProfile } from '@/api/openbox'
import HelpTrigger from '@/components/common/HelpTrigger.vue'
import { ChevronLeftIcon, ChevronRightIcon, ExclamationTriangleIcon } from '@heroicons/vue/24/outline'
import { serviceStatus } from '@/composables/kernelService'
import {
  FAKE_IP_FILTER_MAX_LINES,
  checkFakeIpFilterLines,
  countEffectiveEntries,
  dedupeLines,
  extractLineErrors,
  linesToEntries,
  wideLineSet,
} from '@/helper/fakeIpFilter'
import { showNotification } from '@/helper/notification'
import { DARK_THEME, theme } from '@/store/settings'
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import DnsFakeIpFilterConvertDialog from './DnsFakeIpFilterConvertDialog.vue'
import DnsFakeIpFilterHelpDialog from './DnsFakeIpFilterHelpDialog.vue'

const props = defineProps<{
  profile: OpenboxProfile
  patchProfile: (patch: Record<string, unknown>) => Promise<OpenboxProfile>
}>()
const { t, locale } = useI18n()

type Mode = 'blacklist' | 'whitelist' | 'rule'

// 总开关:与指定域名 DNS 一致,档案里没有这个键算关闭
const enabled = computed(() => props.profile.dns?.fakeIpFilter?.enabled === true)
// 模式:新建档案默认第一个「黑名单模式」;老档案没写 mode 但存了旧 entries(rule 写法)时仍按 rule,避免整批报错。
const savedMode = computed<Mode>(() => {
  const f = props.profile.dns?.fakeIpFilter
  const m = f?.mode
  if (m === 'blacklist' || m === 'whitelist' || m === 'rule') return m
  const hasLegacyEntries =
    (f?.entries?.length ?? 0) > 0 ||
    Object.values(f?.entriesByMode ?? {}).some((list) => Array.isArray(list) && list.length > 0)
  return hasLegacyEntries ? 'rule' : 'blacklist'
})
// 三种模式各存各的名单(档案 dns.fakeIpFilter.entriesByMode)。
// 语法互不通用:集合模式是一行一个域名,规则模式是「类型,值,动作」,
// 共用一份会让切模式时整片报错(180 行域名丢进规则模式就是 180 条错误)。
type ModeMap = Record<Mode, string[]>
const byMode = computed<ModeMap>(() => {
  const f = props.profile.dns?.fakeIpFilter
  const src = (f?.entriesByMode ?? {}) as Partial<ModeMap>
  const legacy = f?.entries ?? []
  // 老档案只有一份 entries,它属于档案当时的 mode。
  // 注意用「非空才取」而不是 `??`:默认值给的是三格空数组 []，
  // `??` 只在 null/undefined 时回落，空数组会把老档案的内容整个挡掉。
  const pick = (m: Mode) => {
    const own = src[m]
    if (Array.isArray(own) && own.length > 0) return own
    if (savedMode.value === m && legacy.length > 0) return legacy
    return own ?? []
  }
  return {
    blacklist: pick('blacklist'),
    whitelist: pick('whitelist'),
    rule: pick('rule'),
  }
})
// 当前模式自己那份(已保存的)
const saved = computed(() => byMode.value[mode.value] ?? [])
const mode = ref<Mode>(savedMode.value)
// 模式切换与名单一起等「保存」提交,这里直接跟随档案即可
watch(savedMode, (m) => {
  mode.value = m
})
const MODES: Mode[] = ['blacklist', 'whitelist', 'rule']
const MODE_LABEL_KEYS: Record<Mode, string> = {
  blacklist: 'dnsFakeIpFilterModeBlacklist',
  whitelist: 'dnsFakeIpFilterModeWhitelist',
  rule: 'dnsFakeIpFilterModeRule',
}
// 占位符要跟当前模式一致:黑名单/白名单是一行一个域名,规则模式才是三段式。
const placeholderKey = computed(
  () => (mode.value === 'rule' ? 'dnsFakeIpFilterPlaceholder' : 'dnsFakeIpFilterPlaceholderList'),
)
const modeLabelKey = computed(() => MODE_LABEL_KEYS[mode.value])
const fakeIpOn = computed(() => props.profile.dns?.fakeIpForProxy === true)
// 内核能力:只有 Mihomo 渲染这份条目;读不到服务状态时先不当成 sing-box,免得一进页面就闪一下灰
const notMihomo = computed(() => serviceStatus.value?.core?.kernel === 'sing-box')
// 真正会写进配置:开关开着、FakeIP 开着、内核是 Mihomo
const working = computed(() => enabled.value && fakeIpOn.value && !notMihomo.value)

// 换行符常量:直接写 '\n' 在模板字符串里很容被误写成真实换行
const NL = String.fromCharCode(10)
// 三种模式各自一份草稿:切模式时看到的是那个模式自己的内容,互不干扰。
const drafts = ref<Record<Mode, string>>({ blacklist: '', whitelist: '', rule: '' })
const draft = computed({
  get: () => drafts.value[mode.value] ?? '',
  set: (v: string) => {
    drafts.value = { ...drafts.value, [mode.value]: v }
  },
})
const errors = ref<string[]>([])
const saving = ref(false)
const showConvert = ref(false)
const helpOpen = ref(false)
let helpTrigger: HTMLElement | null = null
const openHelp = (e: Event) => {
  helpTrigger = e.currentTarget as HTMLElement
  helpOpen.value = true
}
// 关弹窗后把焦点还给点开它的问号按钮
watch(helpOpen, (open) => {
  if (!open) nextTick(() => helpTrigger?.focus({ preventScroll: true }))
})
const scrollTop = ref(0)

// 只有当前模式的输入内容与已保存名单不同才算改动;单纯切换模式不点亮「保存」。
const dirty = computed(() => linesToEntries(draft.value).join(NL) !== saved.value.join(NL))
// 每个模式第一次显示时用档案填一次;之后只有该模式没改动时才跟随档案,
// 避免覆盖用户正在写的内容。
// (旧写法用 `if (!dirty) 回填`,首次 draft 为空、saved 有数据时 dirty 已是 true,
//  于是永远不填——那就是「保存成功、刷新后却看不到内容」的原因。)
const hydrated = ref<Record<Mode, boolean>>({ blacklist: false, whitelist: false, rule: false })
watch(
  [saved, mode],
  ([entries, m]) => {
    if (!hydrated.value[m]) {
      drafts.value = { ...drafts.value, [m]: entries.join(NL) }
      hydrated.value = { ...hydrated.value, [m]: true }
      return
    }
    if (!dirty.value) drafts.value = { ...drafts.value, [m]: entries.join(NL) }
  },
  { immediate: true },
)

const effectiveCount = computed(() => countEffectiveEntries(saved.value))
const lineCount = computed(() => linesToEntries(draft.value).length)
const overLimit = computed(() => lineCount.value > FAKE_IP_FILTER_MAX_LINES)

// 逐行校验:输入时就能看到哪一行有问题,不用点保存才报。
// 与后端 internal/fakeipfilter 同口径(见 helper 里 checkFakeIpFilterLines 的注释)。
const lineErrors = computed(() => checkFakeIpFilterLines(draft.value, mode.value))
const hasLineErrors = computed(() => lineErrors.value.length > 0)
// 错误行的底色沿用全局 error 色,深浅主题自动适配。
const errorLineBg = computed(() =>
  theme.value === DARK_THEME
    ? 'color-mix(in oklab, var(--color-error) 24%, transparent)'
    : 'color-mix(in oklab, var(--color-error) 12%, transparent)',
)
// 有问题的行号集合,给高亮层与行号柱用
const badLines = computed(() => lineErrors.value.map((e) => e.line))
const badLineSet = computed(() => new Set(badLines.value))
// 「范围略宽」的行(DOMAIN-WILDCARD 含 *):在行号上标成 info 色。
// 注意只标颜色、不动位置:rule 自上而下先命中先生效,顺序不能改。
// textarea 是纯文本,没法给单行文字上色,所以标在行号上。
const wideSet = computed(() => wideLineSet(draft.value, mode.value))
// 总行数(含最后一个空行),高亮层要按这个数量画行
const lineCountTotal = computed(() => Math.max(draft.value.split(String.fromCharCode(10)).length, 1))

// 错误模型:每行只保留一个原因(客户端校验已按 格式→类型→值→动作);服务端报错行也只取第一条。
interface LineIssue {
  line: number
  message: string
}
interface LineRange {
  start: number
  end: number
}
interface ErrorGroup {
  message: string
  count: number
  lines: number[]
  ranges: LineRange[]
}
// 这两条来自前端/后端的固定文案,显示时按当前语言呈现并统一中文全角标点。
const formatLineErrorMessage = (raw: string): string => {
  const message = raw.trim()
  if (
    message === '域名中不能含空格,请用 . 连接(如 Mijia Cloud 应写成 Mijia.Cloud)' ||
    message === '域名中不能含空格，请用 . 连接（如 Mijia Cloud 应写成 Mijia.Cloud）'
  ) {
    return t('dnsFakeIpFilterErrorDomainSpace')
  }
  return message
}
const parseServerLineError = (part: string): LineIssue | null => {
  const text = part.trim()
  if (!text.startsWith('第')) return null
  const idx = text.indexOf('行')
  if (idx < 2) return null
  const line = Number(text.slice(1, idx).trim())
  if (!Number.isInteger(line) || line <= 0) return null
  const rest = text.slice(idx + 1).trim()
  if (!rest || (rest[0] !== ':' && rest[0] !== '：')) return null
  const message = rest.slice(1).trim()
  return message ? { line, message: formatLineErrorMessage(message) } : null
}
const lineIssues = computed<LineIssue[]>(() => {
  const map = new Map<number, string>()
  for (const e of lineErrors.value) if (!map.has(e.line)) map.set(e.line, formatLineErrorMessage(e.message))
  for (const raw of errors.value) {
    for (const part of raw.split(String.fromCharCode(10))) {
      const parsed = parseServerLineError(part)
      if (parsed && !map.has(parsed.line)) map.set(parsed.line, parsed.message)
    }
  }
  return [...map.entries()].map(([line, message]) => ({ line, message })).sort((a, b) => a.line - b.line)
})
const unlinedErrors = computed<string[]>(() => {
  const out: string[] = []
  for (const raw of errors.value) {
    for (const part of raw.split(String.fromCharCode(10))) {
      const text = part.trim()
      if (text && !parseServerLineError(text)) out.push(text)
    }
  }
  return out
})
const toLineRanges = (lines: number[]): LineRange[] => {
  const out: LineRange[] = []
  for (const line of lines) {
    const last = out[out.length - 1]
    if (last && line === last.end + 1) last.end = line
    else out.push({ start: line, end: line })
  }
  return out
}
const errorGroups = computed<ErrorGroup[]>(() => {
  const groups: ErrorGroup[] = []
  const add = (rawMessage: string, line?: number) => {
    const message = rawMessage.trim()
    if (!message) return
    let group = groups.find((g) => g.message === message)
    if (!group) {
      group = { message, count: 0, lines: [], ranges: [] }
      groups.push(group)
    }
    group.count++
    if (line !== undefined && !group.lines.includes(line)) group.lines.push(line)
  }
  for (const issue of lineIssues.value) add(issue.message, issue.line)
  for (const message of unlinedErrors.value) add(message)
  for (const group of groups) {
    group.lines.sort((a, b) => a - b)
    group.ranges = toLineRanges(group.lines)
  }
  return groups.sort(
    (a, b) =>
      b.count - a.count ||
      (a.lines[0] ?? Number.MAX_SAFE_INTEGER) - (b.lines[0] ?? Number.MAX_SAFE_INTEGER),
  )
})
const hasErrors = computed(() => errorGroups.value.length > 0)
const totalErrorCount = computed(() => errorGroups.value.reduce((sum, g) => sum + g.count, 0))
const currentErrorIndex = ref(0)
const currentLineIssue = computed(() => lineIssues.value[currentErrorIndex.value] ?? null)
const lineListSeparator = computed(() => (locale.value === 'en-US' ? ', ' : '、'))
const errorCountLabel = computed(() => {
  const base = t('dnsFakeIpFilterErrorLinesCount', { count: totalErrorCount.value })
  return errorGroups.value.length > 1
    ? `${base}${t('dnsFakeIpFilterErrorTypes', { count: errorGroups.value.length })}`
    : base
})
const currentErrorText = computed(() => {
  const issue = currentLineIssue.value
  if (issue) return t('dnsFakeIpFilterErrorCurrent', { line: issue.line, message: issue.message })
  const first = unlinedErrors.value[0]
  return first ? `· ${first}` : ''
})
const rangeText = (range: LineRange) =>
  range.start === range.end ? String(range.start) : `${range.start}–${range.end}`
const MAX_ERROR_RANGES = 5
watch(lineIssues, (list, oldList) => {
  if (!list.length || !oldList?.length) {
    currentErrorIndex.value = 0
    return
  }
  const oldLine = oldList[Math.min(currentErrorIndex.value, oldList.length - 1)]?.line
  const nextIndex = oldLine === undefined ? -1 : list.findIndex((issue) => issue.line >= oldLine)
  currentErrorIndex.value = nextIndex >= 0 ? nextIndex : list.length - 1
})
// 跳到编辑框对应行:聚焦、光标落到行首并滚动到视野中间。
const jumpToLine = (line: number) => {
  const el = textareaRef.value
  if (!el) return
  const lines = draft.value.split(String.fromCharCode(10))
  const target = Math.max(1, Math.min(line, Math.max(lines.length, 1)))
  let start = 0
  for (let i = 0; i < target - 1; i++) start += (lines[i]?.length ?? 0) + 1
  const lineHeight = 20
  const top = Math.max(0, (target - 1) * lineHeight - el.clientHeight / 2 + lineHeight)
  el.focus({ preventScroll: true })
  el.setSelectionRange(start, start)
  el.scrollTop = top
  scrollTop.value = el.scrollTop
}
const selectError = (index: number) => {
  const list = lineIssues.value
  if (!list.length) return
  const next = ((index % list.length) + list.length) % list.length
  currentErrorIndex.value = next
  jumpToLine(list[next].line)
}
const prevError = () => selectError(currentErrorIndex.value - 1)
const nextError = () => selectError(currentErrorIndex.value + 1)
const jumpToErrorLine = (line: number) => {
  const index = lineIssues.value.findIndex((issue) => issue.line === line)
  if (index >= 0) currentErrorIndex.value = index
  errorDetailsOpen.value = false
  jumpToLine(line)
}

// ---- 错误详情浮层 ----
const errorDetailsOpen = ref(false)
const errorCountRef = ref<HTMLElement | null>(null)
const errorPopoverRef = ref<HTMLElement | null>(null)
const textareaRef = ref<HTMLTextAreaElement | null>(null)
watch(hasErrors, async (has) => {
  if (!has) {
    errorDetailsOpen.value = false
    return
  }
  // 输入框让出一行后,确保正在编辑的光标仍在可视区里。
  await nextTick()
  const el = textareaRef.value
  if (!el || document.activeElement !== el) return
  const lineNo = el.value.slice(0, el.selectionStart).split(String.fromCharCode(10)).length
  const lineTop = (lineNo - 1) * 20
  const lineBottom = lineTop + 20
  const pad = 8
  if (lineTop < el.scrollTop + pad) el.scrollTop = Math.max(0, lineTop - pad)
  else if (lineBottom > el.scrollTop + el.clientHeight - pad) el.scrollTop = lineBottom - el.clientHeight + pad
  scrollTop.value = el.scrollTop
})
watch(mode, () => {
  errorDetailsOpen.value = false
})
const onDocumentPointerDown = (e: Event) => {
  if (!errorDetailsOpen.value) return
  const target = e.target as Node | null
  if (target && (errorPopoverRef.value?.contains(target) || errorCountRef.value?.contains(target))) return
  errorDetailsOpen.value = false
}
const onDocumentKeydown = (e: KeyboardEvent) => {
  if (errorDetailsOpen.value && e.key === 'Escape') errorDetailsOpen.value = false
}
onMounted(() => {
  document.addEventListener('pointerdown', onDocumentPointerDown, true)
  document.addEventListener('keydown', onDocumentKeydown, true)
})
onBeforeUnmount(() => {
  document.removeEventListener('pointerdown', onDocumentPointerDown, true)
  document.removeEventListener('keydown', onDocumentKeydown, true)
})

// ---- 按行选择(全选 / 反选 / 清空选择)----
// 选中的是行号集合。只有非空行可选(空行没有内容,选了也没意义)。
// 文本一变行号就会错位,所以草稿或模式变化时清空选择。
const selectedLines = ref<Set<number>>(new Set())
const selectableLines = computed(() => {
  const out: number[] = []
  draft.value.split(/\r?\n/).forEach((raw, i) => {
    if (raw.trim() !== '') out.push(i + 1)
  })
  return out
})
const selectAllLines = () => {
  selectedLines.value = new Set(selectableLines.value)
}
const invertLines = () => {
  selectedLines.value = new Set(selectableLines.value.filter((n) => !selectedLines.value.has(n)))
}
const clearLines = () => {
  selectedLines.value = new Set()
}
const toggleLine = (n: number) => {
  if (!selectableLines.value.includes(n)) return
  const next = new Set(selectedLines.value)
  if (next.has(n)) next.delete(n)
  else next.add(n)
  selectedLines.value = next
}
const deleteSelectedLines = () => {
  if (!selectedLines.value.size) return
  const kept = draft.value.split(/\r?\n/).filter((_, i) => !selectedLines.value.has(i + 1))
  draft.value = kept.join(NL)
}
watch([draft, mode], clearLines)
// 选中行的底色取主题主色的淡色,跟随深浅主题;错误行底色优先(错误比选中更需要被看到)
const SELECTED_LINE_BG = 'color-mix(in oklab, var(--color-primary) 18%, transparent)'
const lineBgStyle = (n: number) => {
  if (badLineSet.value.has(n)) return { background: errorLineBg.value }
  if (selectedLines.value.has(n)) return { background: SELECTED_LINE_BG }
  return undefined
}
const onScroll = (event: Event) => {
  scrollTop.value = (event.target as HTMLTextAreaElement).scrollTop
}

// 这张卡的「待重启」由保存提示与重启按钮的角标负责,不再单独出胶囊。
const pendingRestartNow = computed(() => {
  const st = serviceStatus.value
  const pending = st?.pendingRestart
  if (!st?.core?.running || !pending?.pending) return false
  return pending.details?.length
    ? pending.details.includes('dns_fakeip')
    : (pending.reasons ?? []).includes('dns')
})

// 生效状态徽标:只保留有信息量的几种(需要 FakeIP / 内核未运行 / 已启用)。
// 「已关闭」「已启用(无条目)」「待重启生效」与开关、条目数、重启弹窗重复,不再显示。
const badge = computed<{ key: string; cls: string } | null>(() => {
  // sing-box 下整张卡片锁死、开关显示关闭，不再显示「仅 Mihomo」徽标。
  if (notMihomo.value) return null
  if (!enabled.value) return null
  if (!fakeIpOn.value) return { key: 'dnsFakeIpFilterBadgeNeedFakeIp', cls: '' }
  if (pendingRestartNow.value) return null
  const st = serviceStatus.value
  if (st && !st.core?.running) return { key: 'dnsDomainUpstreamBadgeStopped', cls: '' }
  if (!effectiveCount.value) return null
  return { key: 'dnsFakeIpFilterBadgeEnabled', cls: 'badge-success' }
})

const persist = async (
  nextEnabled: boolean,
  entries: string[],
  nextMode = mode.value,
  removed = 0,
) => {
  saving.value = true
  errors.value = []
  try {
    // 只写当前模式那一格,另两格原样带上(后端是深合并,但数组是整体替换,
    // 少带一格就会把那格清空)。
    await props.patchProfile({
      dns: {
        fakeIpFilter: {
          enabled: nextEnabled,
          mode: nextMode,
          entriesByMode: { ...byMode.value, [nextMode]: entries },
          // 旧字段必须显式清空:后端是深合并,不清就一直留着老名单,
          // 而校验优先看 entriesByMode、渲染也可能读到旧值,两边打架。
          entries: [],
        },
      },
    })
    const restartNeeded = pendingRestartNow.value
    // 保存时去掉了重复行:并进同一条提示里说,不再另弹一条(一次保存两条通知很吵)。
    // 键名写成完整字符串、不拼接,全文搜索才找得到
    const content =
      removed > 0
        ? restartNeeded ? 'dnsFakeIpFilterSavedDedupedRestart' : 'dnsFakeIpFilterSavedDeduped'
        : restartNeeded ? 'dnsFakeIpFilterSavedRestart' : 'dnsFakeIpFilterSaved'
    showNotification({
      content,
      params: { count: String(removed) },
      type: restartNeeded ? 'alert-warning' : 'alert-success',
    })
    return true
  } catch (err) {
    errors.value = extractLineErrors(err instanceof Error ? err.message : String(err))
    return false
  } finally {
    saving.value = false
  }
}

// 开关只改开关,条目用已保存的那份,不把没保存的草稿一起提交
const toggleMaster = async (event: Event) => {
  const input = event.target as HTMLInputElement
  const next = input.checked
  if (!(await persist(next, saved.value))) input.checked = !next
}

const save = async () => {
  if (saving.value || overLimit.value) return
  // 保存前也去重:用户手动粘贴时同样会带进重复行(三个模式都一样)。
  // 保留第一次出现的位置,删掉后面的重复行,顺序不变。
  const { lines: deduped, removed } = dedupeLines(draft.value)
  const entries = linesToEntries(deduped.join(NL))
  if (await persist(enabled.value, entries, mode.value, removed)) {
    draft.value = entries.join(NL)
  }
}

// 切换模式只改本地显示,不落盘;模式和当前模式的名单一起等「保存」提交。
// 这样只切换下拉框不会触发「待重启」提示。
const onModePick = (raw: string) => {
  const next: Mode = raw === 'whitelist' || raw === 'rule' ? raw : 'blacklist'
  // 只切本地模式,不落盘、不弹「待重启」。模式与当前模式的名单一起,
  // 等用户点「保存」时再提交;没点保存就切换,等于什么都没改。
  mode.value = next
}

// 转换弹窗追加的行:接在文本框末尾,然后整体去重。
// 必须去重:重复点「从 blacklist 写法转换」会把同一份名单再追加一遍
// (140 → 280),而这些重复行永远匹配不到,只是把行数撑大一倍。
const appendLines = (incoming: string[]) => {
  if (!incoming.length) return
  const base = draft.value.replace(/\s+$/, '')
  const merged = (base ? `${base}${NL}` : '') + incoming.join(NL)
  const { lines: deduped, removed } = dedupeLines(merged)
  draft.value = deduped.join(NL)
  errors.value = []
  if (removed > 0) {
    showNotification({ content: 'dnsFakeIpFilterAppendDeduped', params: { count: String(removed) }, type: 'alert-info' })
  }
}
</script>
