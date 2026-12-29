<template>
  <div class="app-card-gap grid h-full min-h-0 flex-1 grid-rows-[minmax(0,max-content)_minmax(4rem,1fr)]">
    <!-- Nothing to preview yet -->
    <div
      v-if="!hasSource"
      class="border-base-content/15 text-base-content/50 flex flex-1 flex-col items-center justify-center gap-2 rounded-lg border border-dashed p-6 text-center text-sm"
    >
      <MagnifyingGlassIcon class="h-6 w-6" />
      {{ $t('subscriptionPreviewEmptyHint') }}
    </div>

    <template v-else>
      <!-- 加载中:有进度就写清「做到哪一步」,单条抓取没有确切百分比,画一条来回走的条 -->
      <template v-if="loading && !preview">
        <div class="text-base-content/60 flex flex-col items-center justify-center gap-2 py-6 text-sm">
          <span class="loading loading-spinner loading-xs" />
          <span>{{ progressText }}</span>
          <progress
            v-if="progressPercent !== null"
            class="progress progress-primary h-1 w-40"
            :value="progressPercent"
            max="100"
          />
          <progress
            v-else
            class="progress progress-primary h-1 w-40"
          />
        </div>
      </template>

      <p
        v-if="error"
        class="border-error/30 bg-error/10 text-error flex items-center gap-2 rounded-lg border px-3 py-2 text-sm"
      >
        <span class="min-w-0 flex-1">{{ error }}</span>
        <button
          type="button"
          class="btn btn-ghost btn-xs shrink-0"
          @click="emit('retry')"
        >
          {{ $t('subscriptionPreviewRetry') }}
        </button>
      </p>

      <template v-if="preview && !error">
        <!-- 有效 / 过滤 合并成同一张表的两个页签:它们是同一份订阅的两种去向,
             分成两个方框看要来回找,而且过滤那块原本挤在表格上面把表压得更矮。 -->
        <div class="flex min-h-0 flex-wrap items-center justify-between gap-2 overflow-y-auto overscroll-contain">
          <div
            role="tablist"
            v-segmented
            class="tabs-box tabs tabs-xs"
          >
            <a
              role="tab"
              :class="['tab', listTab === 'kept' && 'tab-active']"
              @click="listTab = 'kept'"
            >
              {{ $t('subscriptionPreviewTabKept', { count: preview.preview.length }) }}
            </a>
            <a
              role="tab"
              :class="['tab', listTab === 'excluded' && 'tab-active']"
              @click="listTab = 'excluded'"
            >
              {{ $t('subscriptionPreviewTabExcluded', { count: preview.excluded?.length || 0 }) }}
            </a>
            <a
              role="tab"
              :class="['tab', listTab === 'disabled' && 'tab-active']"
              @click="listTab = 'disabled'"
            >
              {{ $t('subscriptionPreviewTabDisabled', { count: preview.disabled?.length || 0 }) }}
            </a>
          </div>

          <!-- 手工改过的名字在表里看不出是手工的(它就是一个普通输入框),改完想回到
               规则算出来的名字,只能靠回忆原文一个字一个字敲回去。这个按钮把所有手工
               改名一次清掉;没改过任何一条时它是灰的,顺带也说明了"当前有没有手工名"。 -->
          <button
            v-if="listTab === 'kept'"
            type="button"
            class="btn btn-xs"
            :disabled="!overrideCount"
            @click="emit('resetOverrides')"
          >
            <ArrowUturnLeftIcon class="size-3.5" />
            {{ $t('subscriptionResetNames') }}
          </button>

          <button
            v-if="listTab === 'kept'"
            type="button"
            class="btn btn-xs"
            :disabled="testingAll || !preview.preview.length || !source"
            @click="testAll"
          >
            <span
              v-if="testingAll"
              class="loading loading-spinner loading-xs"
            />
            <BoltIcon
              v-else
              class="size-3.5"
            />
            {{ $t('subscriptionLatencyTestAll') }}
          </button>
        </div>

        <!-- The hero: original -> renamed mapping table -->
        <!-- app-plain-table:关掉连接表那层 tbody::before 毛玻璃,否则整张表的文字都会被糊掉 -->
        <div class="app-plain-table border-base-content/10 min-h-0 overflow-y-auto overscroll-contain rounded-lg border">
          <div
            v-if="rows.length === 0"
            class="text-base-content/50 p-4 text-center text-xs"
          >
            {{ $t('subscriptionPreviewNoNodes') }}
          </div>
          <div v-else>
            <!-- table-sm 而不是 table-xs:节点名是这张表的主要内容,xs 太小看不清 -->
            <table class="table table-sm table-pin-rows">
              <thead>
                <tr>
                  <th class="w-5/12 text-xs">{{ $t('subscriptionRenameOriginalColumn') }}</th>
                  <th class="text-xs">{{ $t('subscriptionRenameNewColumn') }}</th>
                </tr>
              </thead>
              <tbody>
                <tr
                  v-for="(entry, index) in rows"
                  :key="`${entry.originalTag}-${index}`"
                >
                  <td class="text-base-content/70 max-w-0 truncate pr-4 text-xs">
                    {{ entry.originalTag }}
                    <span
                      v-if="rateMap.get(entry.originalTag) != null"
                      class="badge badge-ghost badge-xs ml-1"
                    >{{ rateMap.get(entry.originalTag) }}×</span>
                  </td>
                  <td class="max-w-0 text-xs">
                    <!-- 过滤页签下这条根本不会导入,没有"新名"可言,也不该能改 -->
                    <span
                      v-if="listTab === 'excluded'"
                      class="text-base-content/40"
                    >
                      {{ $t('subscriptionPreviewNotImported') }}
                    </span>
                    <!-- 禁用页签:唯一有意义的操作就是把它放回来 -->
                    <span
                      v-else-if="listTab === 'disabled'"
                      class="app-inline-gap flex items-center"
                    >
                      <span class="text-base-content/40">{{ $t('subscriptionPreviewNotImported') }}</span>
                      <!-- ml-auto:让这颗图标落在和"有效"页那两颗图标同一条右边线上,
                           页签之间来回切时按钮不会跳位置。 -->
                      <button
                        type="button"
                        class="btn btn-ghost btn-square btn-sm ml-auto shrink-0 hover:text-success"
                        :aria-label="$t('subscriptionNodeEnable')"
                        v-tip="$t('subscriptionNodeEnable')"
                        @click="emit('toggleDisabled', { originalTag: entry.originalTag, disabled: false })"
                      >
                        <PowerIcon class="size-3.5" />
                      </button>
                    </span>
                    <span
                      v-else
                      class="app-inline-gap flex flex-wrap items-center gap-y-1"
                    >
                      <ArrowRightIcon class="text-base-content/30 size-2.5 shrink-0" />
                      <!-- 没在编辑这一行时,一律显示服务端算出来的最终名字:手工改过的
                           名字也可能被再加工(比如套上订阅名前缀),显示本地存的原始值
                           会和真正写进配置的名字对不上。
                           正在编辑的那一行用本地草稿,否则 450ms 后预览返回会把还在输入
                           的内容顶掉、光标也跳走。 -->
                      <input
                        type="text"
                        class="input input-sm max-w-[360px] min-w-32 flex-1 text-xs! font-medium"
                        :value="editingTag === entry.originalTag ? draft : entry.newTag"
                        @focus="startEdit(entry)"
                        @blur="editingTag = null"
                        @input="onRename(entry, ($event.target as HTMLInputElement).value)"
                      />
                      <span class="app-inline-gap ml-auto inline-flex shrink-0 items-center">
                        <!-- 测速结果:毫秒数按阈值着色;失败显示原因(悬停看详情);没测过留空占位 -->
                        <span
                          v-tip="latencyTitle(entry.originalTag, rowOccurrences[index] ?? 0)"
                          :class="[
                            'max-w-28 min-w-[6ch] truncate text-right text-[0.6875rem] tabular-nums',
                            latency[latencyKey(entry.originalTag, rowOccurrences[index] ?? 0)] && !latency[latencyKey(entry.originalTag, rowOccurrences[index] ?? 0)].ok ? 'text-error' : getColorForLatency(latency[latencyKey(entry.originalTag, rowOccurrences[index] ?? 0)]?.ms ?? 0),
                          ]"
                        >{{ latencyText(entry.originalTag, rowOccurrences[index] ?? 0) }}</span>
                        <button
                          type="button"
                          class="btn btn-ghost btn-square btn-sm text-success hover:text-error shrink-0"
                          :aria-label="$t('subscriptionNodeDisable')"
                          v-tip="$t('subscriptionNodeDisable')"
                          @click="emit('toggleDisabled', { originalTag: entry.originalTag, disabled: true })"
                        >
                          <PowerIcon class="size-3.5" />
                        </button>
                        <!-- 独立测速:点一下测这个节点,测完结果显示在左边 -->
                        <button
                          type="button"
                          class="btn btn-ghost btn-square btn-sm shrink-0"
                          :disabled="!source || testingAll || testing.has(latencyKey(entry.originalTag, rowOccurrences[index] ?? 0))"
                          :aria-label="`${$t('subscriptionLatencyTestOne')}: ${entry.originalTag}`"
                          v-tip="$t('subscriptionLatencyTestOne')"
                          @click.stop="testOne(entry.originalTag, rowOccurrences[index] ?? 0)"
                        >
                          <span
                            v-if="testingAll || testing.has(latencyKey(entry.originalTag, rowOccurrences[index] ?? 0))"
                            class="loading loading-spinner loading-xs"
                          />
                          <BoltIcon
                            v-else
                            class="size-3.5"
                          />
                        </button>
                        <!-- 分享:链接由服务端按来源重新解析后生成(含密码的节点配置不经浏览器),弹窗给链接和二维码 -->
                        <button
                          type="button"
                          class="btn btn-ghost btn-square btn-sm shrink-0"
                          :disabled="!source"
                          :aria-label="`${$t('subscriptionNodeShare')}: ${entry.originalTag}`"
                          v-tip="$t('subscriptionNodeShare')"
                          @click.stop="shareNode(entry, index)"
                        >
                          <ShareIcon class="size-3.5" />
                        </button>
                      </span>
                    </span>
                  </td>
                </tr>
              </tbody>
            </table>
          </div>
        </div>
      </template>
    </template>

    <SubscriptionNodeShareDialog
      v-model="shareOpen"
      :node-name="shareName"
      :link="shareLink"
      :loading="shareLoading"
      :error="shareError"
    />
  </div>
</template>

<script setup lang="ts">
import type { OpenboxLatencyResult, OpenboxRenameOptions, OpenboxSubscriptionNodeDns, OpenboxSubscriptionPreview, OpenboxSubscriptionUrlEntry, OpenboxSkippedNode, SubscriptionProgress } from '@/api/openbox'
import { shareSubscriptionNode, testNodeLatency } from '@/api/openbox'
import SubscriptionNodeShareDialog from '@/components/subscription/SubscriptionNodeShareDialog.vue'
import { TEST_URL } from '@/constant'
import { getColorForLatency } from '@/helper'
import { latencyReasonText } from '@/helper/latencyReason'
import { showNotification } from '@/helper/notification'
import { subscriptionProgressLabel, subscriptionProgressPercent } from '@/helper/subscriptionProgress'
import { speedtestTimeout, speedtestUrl } from '@/store/settings'
import {
  ArrowRightIcon,
  ArrowUturnLeftIcon,
  BoltIcon,
  MagnifyingGlassIcon,
  PowerIcon,
  ShareIcon,
} from '@heroicons/vue/24/outline'
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'

const props = defineProps<{
  hasSource: boolean
  loading: boolean
  error: string
  preview: OpenboxSubscriptionPreview | null
  overrides?: Record<string, string>
  // 测速要重新解析订阅,所以要把来源和当前规则一并带上
  source?: { url?: string; urls?: string[]; urlEntries?: OpenboxSubscriptionUrlEntry[]; directSubscription?: boolean; directWebsite?: boolean; proxyOutbound?: string; content?: string; name?: string; loginId?: string; userAgent?: string } | null
  // 预览面板里的测速 / 分享复用弹窗当前直连与代理出口设置;粘贴来源不传。
  directSubscription?: boolean
  directWebsite?: boolean
  proxyOutbound?: string
  // 执行测速 / 分享前的校验(如代理出口必填、已删除);返回 false 时不发请求。
  beforeSourceAction?: () => boolean
  renameOptions?: OpenboxRenameOptions
  // 这份订阅的节点域名专用解析;测速要按同样的解析重新拉订阅
  nodeDns?: OpenboxSubscriptionNodeDns | null
  // 正在进行的预览进度(ndjson 推回来的那一行);没有就是老后端,退回只转圈
  progress?: SubscriptionProgress | null
  // 多链接时后端不一定带 total,拿表单里的链接条数兜底
  totalHint?: number
}>()

const emit = defineEmits<{
  override: [{ originalTag: string; newTag: string }]
  resetOverrides: []
  toggleDisabled: [{ originalTag: string; disabled: boolean }]
  retry: []
}>()

// 复用同一份来源:把弹窗当前的直连开关和代理出口合并进去,测速 / 分享和预览 / 保存口径一致。
const requestSource = computed(() => {
  const src = props.source
  if (!src) return null
  return {
    ...src,
    ...(props.directSubscription !== undefined ? { directSubscription: props.directSubscription } : {}),
    ...(props.directWebsite !== undefined ? { directWebsite: props.directWebsite } : {}),
    ...(props.proxyOutbound ? { proxyOutbound: props.proxyOutbound } : {}),
  }
})
const canRunSourceAction = () => !props.beforeSourceAction || props.beforeSourceAction()

// 机场给的节点倍率(登录来源才有),按原名对齐
const rateMap = computed(() => new Map((props.preview?.nodes || []).map((node) => [node.originalTag, node.rate])))

const overrideCount = computed(() => Object.keys(props.overrides || {}).length)

const { t } = useI18n()
// 还没有任何进度行时显示上游的「加载中…」(subscriptionPreviewLoading);拿到第一条进度后
// 换成按阶段写清的句子,不再用笼统的一行。
const progressText = computed(() =>
  props.progress ? subscriptionProgressLabel(t, 'preview', props.progress, props.totalHint) : t('subscriptionPreviewLoading'),
)
const progressPercent = computed(() => subscriptionProgressPercent(props.progress, props.totalHint))
// 跳过的条目按原因写:插件内核没有 / 字段不合法 / 类型不认识
const skippedText = (item: OpenboxSkippedNode) => {
  if (item.reason === 'unsupported-plugin') return t('subscriptionSkippedPlugin', { name: item.name, plugin: item.detail || '' })
  if (item.reason === 'unsupported-transport') return t('subscriptionSkippedTransport', { name: item.name, type: item.type, detail: item.detail || '' })
  if (item.reason === 'invalid') return t('subscriptionSkippedInvalid', { name: item.name, type: item.type, detail: item.detail || '' })
  return t('subscriptionSkippedReason', { name: item.name, type: item.type })
}

// 跳过的节点不再占预览区一块:列表变了(且非空)就弹一条提示,最多列 5 个,剩下的写「另有 N 个」
const SKIPPED_PREVIEW_MAX = 5
watch(
  () => props.preview?.skipped,
  (next, prev) => {
    if (!next?.length || JSON.stringify(next) === JSON.stringify(prev)) return
    const lines = next.slice(0, SKIPPED_PREVIEW_MAX).map(skippedText)
    if (next.length > SKIPPED_PREVIEW_MAX) {
      lines.push(t('subscriptionSkippedPreviewMore', { count: next.length - SKIPPED_PREVIEW_MAX }))
    }
    showNotification({
      content: 'subscriptionSkippedSummary',
      params: { count: String(next.length), list: lines.join('\n') },
      type: 'alert-warning',
      timeout: 10000,
    })
  },
  { immediate: true },
)

const listTab = ref<'kept' | 'excluded' | 'disabled'>('kept')

// 两个页签共用同一张表:过滤那边没有"新名",originalTag 复用同一列即可。
const rows = computed(() => {
  if (listTab.value === 'excluded') {
    return (props.preview?.excluded || []).map((item) => ({ originalTag: item.name, newTag: '', regionCode: '' }))
  }
  if (listTab.value === 'disabled') {
    return (props.preview?.disabled || []).map((item) => ({ originalTag: item.name, newTag: '', regionCode: '' }))
  }
  return props.preview?.preview || []
})

// 节点延迟。526 按「原名 + 同名里的第几个」存:0 时键就是原名,其余用 \0 拼序号,
// 和改名覆盖的键互不干扰。
const latencyKey = (originalTag: string, occurrence = 0) =>
  occurrence ? `${originalTag}\0${occurrence}` : originalTag
const latency = ref<Record<string, OpenboxLatencyResult>>({})
const testing = ref(new Set<string>())
const testingAll = ref(false)

// 当前表里每个原名是第几次出现(和 526 的 teSparseProviderYxb 一致):预览可能含同名节点,
// 单个测速 / 一键测速都带 occurrences,否则同名的第二行永远只能测到第一个。
const rowOccurrences = computed(() => {
  const seen = new Map<string, number>()
  return rows.value.map((row) => {
    const n = seen.get(row.originalTag) || 0
    seen.set(row.originalTag, n + 1)
    return n
  })
})

// 预览测速用面板设置里的测速地址与超时(526 同样随请求带 testUrl / timeoutMs)
const previewTestOptions = () => ({
  testUrl: speedtestUrl.value || TEST_URL,
  timeoutMs: speedtestTimeout.value,
})

// 测速由服务端按节点完整配置真的拨号(sing-box tools fetch),所以这里只需要把
// 来源和要测的原名传过去——节点里含密码,没有理由为了测速让它们过一趟浏览器。

const latencyText = (originalTag: string, occurrence = 0) => {
  const r = latency.value[latencyKey(originalTag, occurrence)]
  if (!r) return ''
  return r.ok ? `${r.ms}ms` : latencyReasonText(r.reason)
}
// 悬停显示失败原因加服务端给的具体错误;成功和没测过都不出提示
const latencyTitle = (originalTag: string, occurrence = 0) => {
  const r = latency.value[latencyKey(originalTag, occurrence)]
  if (!r || r.ok) return ''
  return [latencyReasonText(r.reason), r.error].filter(Boolean).join(' ')
}
// 单个节点测速失败弹一条提示(名字用原名,与 526 一致);一键测速不逐条弹
const notifyLatencyFailed = (originalTag: string, reason?: string) => {
  showNotification({
    content: 'subscriptionLatencyNodeFailed',
    params: { name: originalTag, reason: latencyReasonText(reason || 'error') },
    type: 'alert-error',
  })
}
const testOne = async (originalTag: string, occurrence = 0) => {
  const src = requestSource.value
  const key = latencyKey(originalTag, occurrence)
  if (!src || testing.value.has(key) || !canRunSourceAction()) return
  testing.value = new Set(testing.value).add(key)
  try {
    const [result] = await testNodeLatency({ ...src, renameOptions: props.renameOptions, nodeDns: props.nodeDns, tags: [originalTag], occurrences: [occurrence], ...previewTestOptions() })
    latency.value = { ...latency.value, [key]: result }
    if (!result.ok) notifyLatencyFailed(originalTag, result.reason)
  } catch {
    latency.value = { ...latency.value, [key]: { ok: false, error: 'request failed' } }
    notifyLatencyFailed(originalTag, 'error')
  } finally {
    const next = new Set(testing.value)
    next.delete(key)
    testing.value = next
  }
}

// 一键测速:一次请求把全部目标交给服务端,由它按固定并发跑完。逐个发请求会让路由器
// 同时扛住几十条 HTTP 连接,得不偿失。
const testAll = async () => {
  const src = requestSource.value
  if (testingAll.value || !src || !canRunSourceAction()) return
  const list = props.preview?.preview || []
  const tags = list.map((row) => row.originalTag)
  if (!tags.length) return
  const seen = new Map<string, number>()
  const occurrences = list.map((row) => {
    const n = seen.get(row.originalTag) || 0
    seen.set(row.originalTag, n + 1)
    return n
  })

  testingAll.value = true
  try {
    const results = await testNodeLatency({ ...src, renameOptions: props.renameOptions, nodeDns: props.nodeDns, tags, occurrences, ...previewTestOptions() })
    const next = { ...latency.value }
    tags.forEach((tag, i) => { next[latencyKey(tag, occurrences[i])] = results[i] ?? { ok: false, reason: 'error' } })
    latency.value = next
  } catch {
    // 整批失败(比如面板本身不可达)不逐条标红:那会让人以为是节点全挂了
  } finally {
    testingAll.value = false
  }
}

// 改回模板算出来的名字就等于取消覆盖(交由父组件按空值删除),这样用户不必知道
// "怎么撤销"——把名字改回去就行。
const onRename = (entry: { originalTag: string; newTag: string }, value: string) => {
  draft.value = value
  emit('override', { originalTag: entry.originalTag, newTag: value === entry.newTag ? '' : value })
}

// 正在编辑的那一行(见输入框上的说明)
const editingTag = ref<string | null>(null)
const draft = ref('')
const startEdit = (entry: { originalTag: string; newTag: string }) => {
  editingTag.value = entry.originalTag
  draft.value = entry.newTag
}

// 节点分享。订阅里可能有重名节点,服务端按「原名 + 同名里的第几个」找到那一个;
// 第几个按当前表里的顺序数(这张表和服务端解析出的节点顺序一致)。
const shareOpen = ref(false)
const shareName = ref('')
const shareLink = ref('')
const shareLoading = ref(false)
const shareError = ref('')
let shareSeq = 0 // 连点两个节点时,只认最后一次的返回
let unmounted = false
onBeforeUnmount(() => {
  unmounted = true
})

const shareNode = async (entry: { originalTag: string; newTag: string }, index: number) => {
  const src = requestSource.value
  if (!src || !canRunSourceAction()) return
  const occurrence = rows.value.slice(0, index).filter((row) => row.originalTag === entry.originalTag).length
  // 正在改名的那一行,分享的是还没提交的草稿(和输入框里看到的一致)
  const shown = editingTag.value === entry.originalTag ? draft.value : entry.newTag
  const label = shown.trim() || entry.newTag || entry.originalTag
  const seq = ++shareSeq
  shareName.value = label
  shareLink.value = ''
  shareError.value = ''
  shareLoading.value = true
  shareOpen.value = true
  try {
    const result = await shareSubscriptionNode({
      ...src,
      renameOptions: props.renameOptions,
      nodeDns: props.nodeDns,
      originalTag: entry.originalTag,
      occurrence,
      newTag: label,
    })
    if (unmounted || seq !== shareSeq) return
    shareName.value = result.name || label
    shareLink.value = result.link
  } catch (error) {
    if (unmounted || seq !== shareSeq) return
    shareError.value = t('subscriptionNodeShareFailed', { message: error instanceof Error ? error.message : String(error) })
  } finally {
    if (!unmounted && seq === shareSeq) shareLoading.value = false
  }
}

</script>
