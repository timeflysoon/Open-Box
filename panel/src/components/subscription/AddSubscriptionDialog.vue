<template>
  <DialogWrapper
    v-model="isOpen"
    :title="$t(subscription ? 'subscriptionEditTitle' : 'subscriptionAddTitle')"
    box-class="w-full max-w-2xl"
    content-class="flex flex-col overflow-hidden!"
  >
    <!-- 两组页签放在 DialogWrapper 的 toolbar 插槽(和 v0.1.357 一样):固定在标题下面,内容多了只滚下面的内容区。
         内容区的三个分区共存于 DOM,用 v-show 而不是 v-if 切换。这一点是必须的:
         RenameRulesEditor 把地区/特征词典存在自己内部的 reactive 数组里,并且挂载时
         会 emit 一次初始值。用 v-if 的话每次切走再切回都会重建组件,用户刚编辑的规则
         直接丢失、还会把 renameOptions 悄悄改回初始值。 -->
    <template #toolbar>
      <div class="flex flex-wrap items-center justify-between gap-2">
        <!-- 左:来源模式。登录=用机场账号登录获取;订阅=填链接由服务端去抓;节点=直接粘贴一堆节点链接。
             修改已有订阅时锁死:一条订阅的来源是它的固有属性,允许中途切换只会得到一个两边都不完整的记录。
             要换来源就新建一条。 -->
        <div
          role="tablist"
          v-segmented
          class="tabs-box tabs tabs-xs"
          :class="isEditing && 'pointer-events-none opacity-60'"
          :aria-disabled="isEditing || undefined"
        >
          <a
            v-for="item in sourceModes"
            :key="item.key"
            role="tab"
            :class="['tab', sourceMode === item.key && 'tab-active']"
            @click="!isEditing && (sourceMode = item.key)"
          >
            {{ $t(item.label) }}
          </a>
        </div>

        <!-- 右:内容分区 -->
        <div
          role="tablist"
          v-segmented
          class="tabs-box tabs tabs-xs"
        >
          <a
            v-for="item in tabs"
            :key="item.key"
            role="tab"
            :class="['tab', activeTab === item.key && 'tab-active']"
            @click="activeTab = item.key"
          >
            {{ $t(item.label) }}<template v-if="item.key === 'nodes' && preview">
              ({{ preview.nodes.length }})</template>
          </a>
        </div>
      </div>
    </template>

    <div class="flex min-h-0 flex-1 flex-col">
      <div
        v-show="activeTab === 'source'"
        class="min-h-0 overflow-y-auto overscroll-contain"
      >
        <div class="app-card-gap flex flex-col">
          <div class="flex flex-col gap-1">
            <label class="text-xs font-medium">{{ $t('subscriptionNameLabel') }}</label>
            <input
              v-model="name"
              type="text"
              class="input input-sm w-full"
              :placeholder="$t('subscriptionNamePlaceholder')"
            />
          </div>

          <div
            v-if="sourceMode !== 'paste'"
            ref="urlRowsRef"
            class="flex flex-col gap-2"
          >
            <template v-if="sourceMode === 'url'">
              <div class="flex items-center justify-between gap-2">
                <label class="text-xs font-medium">{{ $t('subscriptionUrlLabel') }}</label>
                <button
                  type="button"
                  class="btn btn-ghost btn-xs"
                  @click="addUrlRow"
                >
                  <PlusIcon class="h-3.5 w-3.5" />
                  {{ $t('subscriptionUrlAdd') }}
                </button>
              </div>
              <!-- 一行一个地址:镜像、备用、几个机场合成一条都行,节点合在一起。只剩一行时不能删——至少要留一个输入框。 -->
              <div
                v-for="(entry, index) in urlEntries"
                :key="index"
                class="flex items-center gap-2"
              >
                <input
                  v-model="entry.url"
                  data-subscription-url
                  type="text"
                  class="input input-sm min-w-0 flex-1"
                  :class="!entry.enabled && 'text-base-content/50'"
                  placeholder="https://"
                  autocomplete="off"
                />
                <!-- 停用的链接留在列表里,但不拉取、也不进订阅直连 -->
                <button
                  type="button"
                  class="btn btn-ghost btn-square btn-sm shrink-0"
                  :class="entry.enabled ? 'text-success' : 'text-base-content/40'"
                  :disabled="!entry.url.trim()"
                  v-tip="$t(entry.enabled ? 'subscriptionUrlDisable' : 'subscriptionUrlEnable')"
                  :aria-label="$t(entry.enabled ? 'subscriptionUrlDisable' : 'subscriptionUrlEnable')"
                  @click="entry.enabled = !entry.enabled"
                >
                  <PowerIcon class="h-4 w-4" />
                </button>
                <button
                  type="button"
                  class="btn btn-ghost btn-square btn-sm"
                  :class="urlEntries.length === 1 ? 'text-base-content/30 cursor-not-allowed' : 'hover:text-error'"
                  :disabled="urlEntries.length === 1"
                  v-tip="$t('delete')"
                  :aria-label="$t('delete')"
                  @click="urlEntries.splice(index, 1)"
                >
                  <TrashIcon class="h-4 w-4" />
                </button>
              </div>
              <p class="text-base-content/50 text-xs">{{ $t('subscriptionUrlHint') }}</p>
            </template>

            <!-- 登录:Xboard / V2Board 账号。登录成功后服务端把账号存起来(密码不回传),
                 之后预览、保存都只带 loginId。 -->
            <form
              v-else
              class="app-card-gap flex flex-col"
              @submit.prevent="handleLogin"
            >
              <div class="app-card-gap grid grid-cols-1 sm:grid-cols-2">
                <label class="flex flex-col gap-1 text-xs font-medium">
                  {{ $t('subscriptionLoginUrl') }}
                  <input
                    ref="loginUrlRef"
                    v-model="loginForm.url"
                    type="text"
                    class="input input-sm w-full"
                    placeholder="https://"
                    :disabled="loggingIn"
                    autocomplete="url"
                  />
                </label>
                <label class="flex flex-col gap-1 text-xs font-medium">
                  UA
                  <input
                    v-model="loginForm.userAgent"
                    type="text"
                    class="input input-sm w-full"
                    :placeholder="$t('subscriptionLoginUaPlaceholder')"
                    :disabled="loggingIn"
                    autocomplete="off"
                    spellcheck="false"
                  />
                </label>
                <label class="flex flex-col gap-1 text-xs font-medium">
                  {{ $t('subscriptionLoginUsername') }}
                  <input
                    v-model="loginForm.username"
                    type="text"
                    class="input input-sm w-full"
                    :disabled="loggingIn"
                    autocomplete="username"
                    autocapitalize="none"
                    spellcheck="false"
                  />
                </label>
                <label class="flex flex-col gap-1 text-xs font-medium">
                  {{ $t('subscriptionLoginPassword') }}
                  <PasswordInput
                    v-model="loginForm.password"
                    class="w-full"
                    no-password-manager
                    :masked="loginPasswordMasked"
                    :masked-length="loginPasswordMaskedLength"
                    :on-reveal="revealLoginPassword"
                    :placeholder="loginId ? $t('subscriptionLoginPasswordSaved') : ''"
                    :disabled="loggingIn"
                    autocomplete="current-password"
                  />
                </label>
              </div>
              <div class="flex items-center justify-between gap-3">
                <p class="text-base-content/50 text-xs">{{ $t('subscriptionLoginHint') }}</p>
                <button
                  type="submit"
                  class="btn btn-sm shrink-0"
                  :disabled="!canLogin || loggingIn"
                >
                  <span
                    v-if="loggingIn"
                    class="loading loading-spinner loading-xs"
                  />
                  {{ $t('subscriptionLoginFetch') }}
                </button>
              </div>
              <dl
                v-if="account"
                class="bg-base-200/60 grid grid-cols-2 gap-x-4 gap-y-2 rounded-lg p-3 text-xs sm:grid-cols-3"
              >
                <div
                  v-for="item in accountRows"
                  :key="item.label"
                  class="min-w-0"
                >
                  <dt class="text-base-content/50">{{ $t(item.label) }}</dt>
                  <dd class="truncate font-medium">{{ item.value }}</dd>
                </div>
              </dl>
            </form>

            <!-- 定期更新:每隔几天、几点自动重新拉取。控件和后端设置里 Geo / 自身升级的计划一样。
                 右边是「订阅 DNS 解析」的展开开关,输入框在下面,三种来源模式共用 -->
            <div class="flex items-start app-inline-gap gap-y-2 pt-1">
              <div class="flex min-w-0 flex-1 flex-wrap items-center app-inline-gap gap-y-2">
                <span class="text-xs font-medium">{{ $t('subscriptionAutoUpdate') }}</span>
                <input
                  v-model="autoUpdate.enabled"
                  type="checkbox"
                  class="toggle toggle-sm"
                />
                <template v-if="autoUpdate.enabled">
                  <span class="text-base-content/70 text-sm">{{ $t('geoUpdateEvery') }}</span>
                  <select
                    v-model="autoUpdateInterval"
                    class="select select-sm w-28"
                  >
                    <option
                      v-for="h in AUTO_UPDATE_HOURS"
                      :key="`h${h}`"
                      :value="`h${h}`"
                    >{{ $t('geoUpdateHours', { hours: h }) }}</option>
                    <option
                      v-for="d in [1, 2, 3, 7, 14, 30]"
                      :key="`d${d}`"
                      :value="`d${d}`"
                    >{{ $t('geoUpdateDays', { days: d }) }}</option>
                  </select>
                  <select
                    v-if="autoUpdate.mode !== 'hours'"
                    v-model.number="autoUpdate.hour"
                    class="select select-sm w-24"
                  >
                    <option
                      v-for="h in 24"
                      :key="h - 1"
                      :value="h - 1"
                    >{{ String(h - 1).padStart(2, '0') }}:00</option>
                  </select>
                </template>
              </div>
              <button
                type="button"
                class="app-compact-action btn btn-ghost btn-xs shrink-0 font-normal"
                :aria-expanded="nodeDnsOpen"
                @click="nodeDnsOpen = !nodeDnsOpen"
              >
                {{ $t('subscriptionNodeDnsToggle') }}
                <ChevronDownIcon
                  class="transition-transform"
                  :class="nodeDnsOpen ? 'rotate-180' : ''"
                />
              </button>
            </div>
            <p
              v-if="autoUpdate.enabled"
              class="text-base-content/50 text-xs"
            >{{ $t(sourceMode === 'login' ? 'subscriptionAutoUpdateLoginHint' : 'subscriptionAutoUpdateHint') }}</p>
          </div>

          <div
            v-else
            class="flex flex-col gap-1"
          >
            <div class="flex items-center gap-2">
              <label class="text-xs font-medium">{{ $t('subscriptionContentLabel') }}</label>
              <button
                type="button"
                class="app-compact-action btn btn-ghost btn-xs ml-auto font-normal"
                :aria-expanded="nodeDnsOpen"
                @click="nodeDnsOpen = !nodeDnsOpen"
              >
                {{ $t('subscriptionNodeDnsToggle') }}
                <ChevronDownIcon
                  class="transition-transform"
                  :class="nodeDnsOpen ? 'rotate-180' : ''"
                />
              </button>
            </div>
            <textarea
              v-model="content"
              rows="8"
              class="textarea textarea-sm w-full font-mono"
              :placeholder="$t('subscriptionContentPlaceholder')"
            />
            <p class="text-base-content/50 text-xs">{{ $t('subscriptionContentHint') }}</p>
          </div>

          <!-- 订阅 DNS 解析:只解析这份订阅的节点服务器域名,协议、地址、端口、引导 DNS 用共用的
               CustomDnsFields 填;三种来源都能配 -->
          <ExpandTransition>
            <div
              v-if="nodeDnsOpen"
              class="flex flex-col gap-2"
            >
              <div class="flex items-center justify-between gap-2">
                <label class="text-xs font-medium">{{ $t('subscriptionNodeDnsLabel') }}</label>
                <!-- 例外 F:不提供「添加 DNS」按钮,保持单条 DNS -->
              </div>
              <CustomDnsFields :draft="nodeDnsDraft" />
              <p class="text-base-content/50 text-xs">{{ $t('subscriptionNodeDnsPlainHint') }}</p>
            </div>
          </ExpandTransition>
          <!-- 带宽定期检查(和 v0.1.389 一样):开关 + 统一周期 + 说明按钮,三种来源都有。
               右边是「订阅链接直连 / 节点直连」两个开关,粘贴节点的来源没有链接,不显示 -->
          <div
            class="flex flex-wrap items-center justify-between gap-x-4 gap-y-2 text-xs"
            data-subscription-bandwidth
          >
            <div class="flex items-center gap-2">
              <label class="flex items-center gap-2 font-medium">
                {{ $t('subscriptionBandwidthCheck') }}
                <input
                  v-model="bandwidthCheck"
                  type="checkbox"
                  class="toggle toggle-sm toggle-primary"
                />
              </label>
              <!-- 说明按钮用共用的 HelpTrigger(圆圈 i),和上游 v0.1.500 一致 -->
              <HelpTrigger
                aria-haspopup="dialog"
                :aria-label="$t('subscriptionBandwidthHelpTitle')"
                @click="bandwidthHelpOpen = true"
              />
            </div>
            <div
              v-if="sourceMode !== 'paste'"
              class="flex flex-wrap items-center gap-4"
              data-subscription-direct
            >
              <!-- 官网直连只有登录来源才有意义:粘贴 / 订阅链接两种来源没有站点账号,也就没有「官网」。
                   上游 v0.1.509 里这一个开关也只在登录模式显示。 -->
              <label
                v-if="sourceMode === 'login'"
                class="flex items-center gap-2 font-medium"
              >
                {{ $t('subscriptionDirectWebsite') }}
                <input
                  v-model="directWebsite"
                  :disabled="saving"
                  type="checkbox"
                  class="toggle toggle-sm toggle-primary"
                />
              </label>
              <label class="flex items-center gap-2 font-medium">
                {{ $t('subscriptionDirectUrl') }}
                <input
                  v-model="directSubscription"
                  :disabled="saving"
                  type="checkbox"
                  class="toggle toggle-sm toggle-primary"
                />
              </label>
            </div>
          </div>

          <!-- 代理出口(512):关闭官网直连或订阅链接直连后必填;选中的出口同时用于面板登录/刷新订阅与局域网访问。 -->
          <div
            v-if="proxyOutboundNeeded"
            class="flex flex-col gap-1"
            data-subscription-proxy-outbound
          >
            <label class="text-xs font-medium">{{ $t('subscriptionProxyOutboundLabel') }}</label>
            <OutboundPicker
              v-model="proxyOutbound"
              :options="proxyOutboundOptions"
              :placeholder="$t('outboundPickerPlaceholder')"
              :missing-label="proxyOutboundMissing ? $t('outboundPickerDeleted') : undefined"
            />
            <p class="text-base-content/50 text-xs">{{ $t('subscriptionProxyOutboundHint') }}</p>
          </div>

        </div>
      </div>

      <!-- key 绑到订阅 id:切换编辑对象时强制重建编辑器,否则它内部的 reactive 行
           不会随 initial 变化重新初始化,会把上一个订阅的规则带过来 -->
      <div
        v-show="activeTab === 'rules'"
        class="flex min-h-0 flex-1 flex-col"
      >
        <RenameRulesEditor
          ref="renameEditor"
          :key="subscription?.id || 'new'"
          :initial="subscription?.renameOptions"
          :subscription-name="effectiveName"
          @change="handleRenameOptionsChange"
        />
      </div>

      <div
        v-show="activeTab === 'nodes'"
        class="app-card-gap flex min-h-0 flex-1 flex-col"
      >
        <SubscriptionPreviewPanel
          v-if="nodesVisited"
          :has-source="hasSource"
          :loading="previewing"
          :error="previewErrorMessage"
          :preview="preview"
          :progress="previewProgress"
          :total-hint="urlCount"
          :overrides="overrides"
          :source="effectiveSource"
          :direct-subscription="sourceMode !== 'paste' ? directSubscription : undefined"
          :direct-website="sourceMode === 'login' ? directWebsite : undefined"
          :proxy-outbound="proxyOutboundNeeded ? proxyOutbound.trim() : undefined"
          :before-source-action="validateProxyOutbound"
          :rename-options="effectiveRenameOptions"
          :node-dns="effectiveNodeDns"
          @override="handleOverride"
          @reset-overrides="overrides = {}"
          @toggle-disabled="handleToggleDisabled"
          @retry="runPreviewNow"
        />
      </div>
    </div>

    <!-- 底栏走 DialogWrapper 的 footer 插槽(和 v0.1.317 一样):弹窗高度封顶在视口的 90%,
         内容多了只滚中间的内容区,标题栏和底栏固定不动,不会再顶到上面的页签 -->
    <template #footer>
      <div class="flex w-full items-center justify-between gap-3">
        <div class="min-w-0 flex-1">
          <!-- 保存 / 登录 / 预览时后端逐行推进度:阶段文案 + 可确定时画进度条(对齐 526 底栏) -->
          <div
            v-if="footerProgress"
            role="status"
            aria-live="polite"
            class="flex min-w-0 flex-col gap-1"
          >
            <div class="text-base-content/70 flex min-w-0 items-center gap-1.5 text-xs">
              <span class="loading loading-spinner loading-xs text-primary shrink-0"></span>
              <span class="truncate tabular-nums">{{ footerProgress.label }}</span>
            </div>
            <progress
              v-if="footerProgress.percent !== null"
              class="progress progress-primary h-1 w-full max-w-64"
              :value="footerProgress.percent"
              max="100"
            ></progress>
          </div>
        </div>
        <div class="flex shrink-0 items-center gap-2">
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
            :disabled="!canSave || saving"
            @click="handleSave"
          >
            <span
              v-if="saving"
              class="loading loading-spinner loading-xs"
            />
            {{ $t('subscriptionSave') }}
          </button>
        </div>
      </div>
    </template>
  </DialogWrapper>

  <BandwidthSettingsHelpDialog
    v-model="bandwidthHelpOpen"
    section="bandwidthSettingsTitle"
    :profile="helpProfile"
    :loading="helpLoading"
    :switch-enabled="bandwidthCheck"
    subscription
  />
</template>

<script setup lang="ts">
import type {
  OpenboxProfile,
  OpenboxRenameOptions,
  OpenboxSubscription,
  OpenboxSubscriptionAccount,
  OpenboxSubscriptionAutoUpdate,
  OpenboxSubscriptionPreview,
  OpenboxSubscriptionUrlEntry,
  OpenboxSubscriptionUsage,
  SubscriptionProgress,
} from '@/api/openbox'
import { createSubscription, fetchProfile, loginSubscription, previewSubscription, revealSubscriptionPassword, updateSubscription } from '@/api/openbox'
import CustomDnsFields from '@/components/common/CustomDnsFields.vue'
import DialogWrapper from '@/components/common/DialogWrapper.vue'
import OutboundPicker, { type OutboundPickerOptions } from '@/components/common/OutboundPicker.vue'
import ExpandTransition from '@/components/common/ExpandTransition.vue'
import HelpTrigger from '@/components/common/HelpTrigger.vue'
import PasswordInput from '@/components/common/PasswordInput.vue'
import BandwidthSettingsHelpDialog from '@/components/kernel/BandwidthSettingsHelpDialog.vue'
import { ChevronDownIcon, PlusIcon, PowerIcon, TrashIcon } from '@heroicons/vue/24/outline'
import { debounce } from 'lodash'
import { subscriptionProgressLabel, subscriptionProgressPercent } from '@/helper/subscriptionProgress'
import { createDnsDraft, dnsDraftError, dnsDraftValue } from '@/helper/customDns'
import { showNotification } from '@/helper/notification'
import { prettyBytesHelper } from '@/helper/utils'
import { notifySubscriptionSaved } from '@/store/openboxSubscriptions'
import { availableNodes, loadOpenboxNodeGroups, managedOutbounds, nodeGroupsLoaded } from '@/store/openboxSiteSets'
import dayjs from 'dayjs'
import { computed, nextTick, onBeforeUnmount, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import RenameRulesEditor from './RenameRulesEditor.vue'
import SubscriptionPreviewPanel from './SubscriptionPreviewPanel.vue'

// 传 subscription 即进入编辑模式:同一个弹窗复用,连带重命名规则编辑与实时预览
// 一起复用——编辑订阅要看的东西和新建时完全一样,没有理由再造一个只能改名字的框。
const props = defineProps<{ subscription?: OpenboxSubscription | null }>()

const isOpen = defineModel<boolean>({ required: true })

const emit = defineEmits<{
  saved: []
  // 编辑时直连开关是点一下就存的,只让父级刷新列表(saved 会关掉弹窗)
  refresh: []
}>()

const { t } = useI18n()

type SourceMode = 'login' | 'url' | 'paste'
type DialogTab = 'source' | 'rules' | 'nodes'

const sourceModes: { key: SourceMode; label: string }[] = [
  { key: 'login', label: 'subscriptionTabLogin' },
  { key: 'url', label: 'subscriptionTabSource' },
  { key: 'paste', label: 'subscriptionTabNodes' },
]
// 编辑已有订阅时,按它到底是"有链接"还是"粘贴来的"决定初始模式
const hasUrlSource = (s?: OpenboxSubscription | null) => Boolean(s?.urlEntries?.length || s?.url || s?.urls?.length)
// 有账号 = 登录来源;没地址也没账号 = 粘贴来源;其余是订阅地址
const initialSourceMode = (): SourceMode =>
  props.subscription?.account ? 'login' : props.subscription && !hasUrlSource(props.subscription) ? 'paste' : 'url'
const sourceMode = ref<SourceMode>(initialSourceMode())
const isEditing = computed(() => Boolean(props.subscription))

const tabs: { key: DialogTab; label: string }[] = [
  { key: 'source', label: 'subscriptionTabName' },
  { key: 'rules', label: 'subscriptionTabRules' },
  { key: 'nodes', label: 'subscriptionTabNodes' },
]
const activeTab = ref<DialogTab>('source')
// 预览面板等第一次切到「节点」分区才挂载(上游 otSecondaryCacheView337xj):它挂载时会把
// 一次性的「跳过了哪些节点」提示弹出来,提前挂载就会在用户还没看节点时先弹。
const nodesVisited = ref(false)
watch(activeTab, (tab) => {
  if (tab === 'nodes') nodesVisited.value = true
})

// 初始值直接从 props 取,不能只靠 resetForm():编辑弹窗是 v-if 挂载的,挂载时
// isOpen 已经是 true,而 watch(isOpen) 不是 immediate —— 它一次都不会触发,字段
// 会停在空字符串上(实测:打开「修改订阅」名称和链接都是空的)。
const name = ref(props.subscription?.name ?? '')
// 地址可以有多个,每条带启用开关;老记录只有 url / urls,都按启用读。新建时给一个空输入框
const initialUrls = (): OpenboxSubscriptionUrlEntry[] => {
  const s = props.subscription
  if (s?.urlEntries?.length) return s.urlEntries.map((e) => ({ ...e }))
  return (s?.urls?.length ? s.urls : [s?.url || '']).map((url) => ({ url, enabled: true }))
}
const urlEntries = ref<OpenboxSubscriptionUrlEntry[]>(initialUrls())
const urlRowsRef = ref<HTMLElement | null>(null)
const addUrlRow = async () => {
  urlEntries.value.push({ url: '', enabled: true })
  await nextTick()
  if (!isOpen.value) return
  const inputs = urlRowsRef.value?.querySelectorAll<HTMLInputElement>('[data-subscription-url]')
  const last = inputs?.[inputs.length - 1]
  last?.focus({ preventScroll: true })
  last?.scrollIntoView({ behavior: 'smooth', block: 'nearest', inline: 'nearest' })
}

// 登录来源:密码只在这里的表单里停留,登录成功后服务端存账号、回一个 loginId,
// 之后预览和保存只带 loginId。改了站点 / UA / 用户名就作废这个 loginId,要重新登录。
const initialLoginForm = () => ({
  url: props.subscription?.account?.url || '',
  userAgent: props.subscription?.account?.userAgent || '',
  username: props.subscription?.account?.username || '',
  password: '',
})
const loginForm = reactive(initialLoginForm())
const loginUrlRef = ref<HTMLInputElement | null>(null)
const loginId = ref(props.subscription?.account?.id || '')
// 这次会话里刚登录成功(或刚用 loginId 预览过)= 密码在服务端手上,占位符说「已保存密码」;
// 只是编辑一条老的登录订阅、又没有 hasSavedPassword 时,说「重新登录时填写」
const loginPasswordFresh = ref(false)
const account = ref<OpenboxSubscriptionAccount | null>(props.subscription?.account || null)
const savedPasswordLength = ref(Number(props.subscription?.account?.savedPasswordLength || 0))
const revealedPasswordLength = ref(0)
const loginPasswordHasSaved = computed(
  () =>
    loginPasswordFresh.value ||
    !!(loginId.value && loginId.value === props.subscription?.account?.id && account.value?.hasSavedPassword),
)
const loginPasswordMasked = computed(
  () => !loginForm.password && !!loginId.value && loginPasswordHasSaved.value,
)
const loginPasswordMaskedLength = computed(
  () =>
    revealedPasswordLength.value ||
    account.value?.savedPasswordLength ||
    savedPasswordLength.value ||
    0,
)
const revealLoginPassword = async (): Promise<string | null> => {
  if (!props.subscription?.id) return null
  try {
    const r = await revealSubscriptionPassword(props.subscription.id, loginId.value || undefined)
    if (!r.password) return null
    revealedPasswordLength.value = Array.from(r.password).length
    return r.password
  } catch (error) {
    const code = (error as { code?: string } | null)?.code
    if (code === 'SEAL_KEY_MISSING' || code === 'SEAL_KEY_MISMATCH') {
      showNotification({ content: 'subscriptionSecretSealUnavailable', type: 'alert-warning', key: 'subscription-secret-reveal' })
      return null
    }
    showNotification({
      content: error instanceof Error ? error.message : String(error),
      raw: true,
      type: 'alert-error',
      key: 'subscription-secret-reveal',
    })
    return null
  }
}
const usage = ref<OpenboxSubscriptionUsage | null>(props.subscription?.usage || null)
const loggingIn = ref(false)
let loginSeq = 0
const canLogin = computed(
  () => !loggingIn.value && Boolean(loginForm.url.trim() && loginForm.username.trim() && loginForm.password),
)

const accountRows = computed(() => {
  const acc = account.value
  const u = usage.value
  if (!acc) return []
  const unknown = t('subscriptionAccountUnknown')
  const used = u && (u.upload !== null || u.download !== null) ? (u.upload || 0) + (u.download || 0) : null
  const bytes = (n: number | null | undefined) =>
    n == null ? unknown : prettyBytesHelper(Math.max(0, n), { maximumFractionDigits: 2 })
  const date = (sec: number) => dayjs(sec * 1000).format('YYYY-MM-DD')
  return [
    { label: 'subscriptionAccountPlan', value: acc.planName || unknown },
    { label: 'subscriptionAccountTotal', value: bytes(u?.total) },
    { label: 'subscriptionAccountUsed', value: bytes(used) },
    { label: 'subscriptionAccountRemaining', value: bytes(u?.total != null && used !== null ? u.total - used : null) },
    {
      label: 'subscriptionAccountReset',
      value: acc.resetAt
        ? date(acc.resetAt)
        : acc.resetDays !== null && acc.resetDays !== undefined
          ? t('subscriptionAccountResetDays', { days: acc.resetDays })
          : acc.resetKnown
            ? t('subscriptionAccountNoReset')
            : unknown,
    },
    {
      label: 'subscriptionAccountExpiry',
      value: u?.expire ? date(u.expire) : acc.expiryKnown ? t('subscriptionAccountNoExpiry') : unknown,
    },
  ]
})

watch(
  () => [loginForm.url, loginForm.userAgent, loginForm.username],
  () => {
    loginSeq += 1
    loginId.value = ''
    account.value = null
    usage.value = null
    loginPasswordFresh.value = false
    revealedPasswordLength.value = 0
  },
  { flush: 'sync' },
)
watch(sourceMode, async (mode) => {
  if (mode !== 'login') return
  await nextTick()
  loginUrlRef.value?.focus({ preventScroll: true })
})
const content = ref(props.subscription?.content ?? '')
// 定期更新计划;默认关着,打开时默认每天 04:00
// 间隔可以按小时(每隔 N 小时,mode = 'hours')或按天(每隔 N 天的几点,没有 mode)
const AUTO_UPDATE_HOURS = [1, 2, 3, 4, 6, 8, 12]
const initialAutoUpdate = (): OpenboxSubscriptionAutoUpdate => ({
  enabled: props.subscription?.autoUpdate?.enabled === true,
  days: props.subscription?.autoUpdate?.days || 1,
  hour: props.subscription?.autoUpdate?.hour ?? 4,
  ...(props.subscription?.autoUpdate?.mode === 'hours'
    ? { mode: 'hours', hours: props.subscription.autoUpdate.hours || 6 }
    : {}),
})
const autoUpdate = ref<OpenboxSubscriptionAutoUpdate>(initialAutoUpdate())
// 下拉里的值:h6 = 每 6 小时,d3 = 每 3 天
const autoUpdateInterval = computed({
  get: () => (autoUpdate.value.mode === 'hours' ? `h${autoUpdate.value.hours || 6}` : `d${autoUpdate.value.days || 1}`),
  set: (value: string) => {
    const n = Number(value.slice(1)) || 1
    const { enabled, hour } = autoUpdate.value
    autoUpdate.value = value.startsWith('h')
      ? { enabled, days: autoUpdate.value.days, hour, mode: 'hours', hours: n }
      : { enabled, days: n, hour }
  },
})

// 订阅 DNS 解析:没配就都留空。展开状态:已经配过就展开,否则收起(和 v0.1.317 一样)
// 带宽定期检查:开关跟着订阅存(bandwidthCheck);周期和单次上限是后端统一设置,这里只读来显示
const bandwidthCheck = ref(props.subscription?.bandwidthCheck === true)

// 官网直连 / 订阅链接直连:默认都开;关了就不把这条订阅的官网地址 / 链接主机加进直连。
// 512 起直连开关随表单保存(不再点一下就存),关闭时必须在下方选择代理出口。
// 官网直连只在登录来源显示(订阅链接 / 粘贴两种来源没有站点账号)。
const directWebsite = ref(props.subscription?.directWebsite !== false)
const directSubscription = ref(props.subscription?.directSubscription !== false)
const proxyOutbound = ref(props.subscription?.proxyOutbound || '')
const proxyOutboundNeeded = computed(
  () => sourceMode.value !== 'paste' && ((sourceMode.value === 'login' && !directWebsite.value) || !directSubscription.value),
)
const proxyOutboundOptions = computed<OutboundPickerOptions>(() => ({
  builtin: [],
  groups: managedOutbounds.value.filter((g) => !g.kind && g.enabled !== false && g.name).map((g) => g.name),
  nodes: availableNodes.value.map((n) => ({ name: n.name, subscription: n.subscription || '' })),
}))
const proxyOutboundMissing = computed(() => {
  const name = proxyOutbound.value.trim()
  if (!name || !nodeGroupsLoaded.value) return false
  return !proxyOutboundOptions.value.groups.includes(name) && !proxyOutboundOptions.value.nodes.some((n) => n.name === name)
})
// 预览 / 测速 / 分享 / 保存前统一校验代理出口:必填未选或已删除都切回来源页签并提示,不继续发请求。
const validateProxyOutbound = () => {
  if (!proxyOutboundNeeded.value) return true
  const name = proxyOutbound.value.trim()
  if (!name) {
    activeTab.value = 'source'
    showNotification({ key: 'subscription-proxy-outbound', content: 'subscriptionProxyOutboundRequired', type: 'alert-error' })
    return false
  }
  if (proxyOutboundMissing.value) {
    activeTab.value = 'source'
    showNotification({
      key: 'subscription-proxy-outbound',
      content: 'subscriptionProxyOutboundMissing',
      params: { name },
      type: 'alert-error',
    })
    return false
  }
  return true
}
const bandwidthHelpOpen = ref(false)
// 帮助弹窗要看档案里已保存的测速参数和评分权重;弹窗打开时取一次
const helpProfile = ref<OpenboxProfile | null>(null)
const helpLoading = ref(false)
// 订阅 DNS 解析:协议 / 地址 / 端口 / 引导 DNS 的输入和校验都在 CustomDnsFields 和 helper/customDns 里。
// 存的仍是 nodeDns.url(https:// tls:// tcp:// udp://)+ 可选的 bootstrap。
// 填写有错就不能保存,并自动展开输入框把提示显示出来。
const nodeDnsDraft = reactive(createDnsDraft(props.subscription?.nodeDns))
const nodeDnsOpen = ref(Boolean(props.subscription?.nodeDns?.url))
const nodeDnsError = computed(() => dnsDraftError(nodeDnsDraft))
watch(nodeDnsError, (error) => {
  if (error) nodeDnsOpen.value = true
})
// 实际发出去的值:地址留空或校验没过就是 null(服务端存成没有)
const effectiveNodeDns = computed<{ url: string; bootstrap?: string } | null>(() => dnsDraftValue(nodeDnsDraft))

// 预览 / 登录把订阅原文 dns 段里的解析器(上游 detectedNodeDns)带回来时,自动填进上面的输入框。
// autoDnsSnapshot 记的是「上一次自动填进去的值」:靠它判断用户后来有没有动过,以及保存时该不该带
// nodeDnsAuto(带上 = 这份是自动填的,下次预览还可以覆盖)。
const autoDnsSnapshot = ref('')
const currentDnsJson = () => JSON.stringify(effectiveNodeDns.value ?? null)

const maybeFillDetectedNodeDns = async (detected?: { url?: string; bootstrap?: string } | null) => {
  if (!detected?.url) return
  const sub = props.subscription
  // 记录里明确是手填的(nodeDnsManual):一个字都不动（511 登录/预览自动填逻辑同此）
  if (sub?.nodeDnsManual) return
  const current = currentDnsJson()
  if (autoDnsSnapshot.value) {
    // 自动填过:值变了说明用户自己改过,不再覆盖
    if (current !== autoDnsSnapshot.value) return
  } else if (current !== 'null' && !sub) {
    // 新建还没有订阅记录,但用户已经先手填了:不覆盖
    return
  }
  Object.assign(nodeDnsDraft, createDnsDraft(detected))
  nodeDnsOpen.value = true
  await nextTick()
  autoDnsSnapshot.value = currentDnsJson()
}

const renameEditor = ref<InstanceType<typeof RenameRulesEditor> | null>(null)
const renameOptions = ref<OpenboxRenameOptions>({})
const handleRenameOptionsChange = (value: OpenboxRenameOptions) => {
  renameOptions.value = value
}

// 逐条手工改名。单独存在弹窗这一层而不是塞进 RenameRulesEditor:它不是"规则",而是
// 对个别节点的例外,编辑入口也在预览表里。发出去时才与规则合并成一份 renameOptions。
const overrides = ref<Record<string, string>>({ ...(props.subscription?.renameOptions?.overrides || {}) })
const handleOverride = ({ originalTag, newTag }: { originalTag: string; newTag: string }) => {
  const next = { ...overrides.value }
  if (newTag.trim()) next[originalTag] = newTag
  else delete next[originalTag]
  overrides.value = next
}
// 逐条禁用。和改名覆盖一样是"对个别节点的例外",不属于规则,所以也放在弹窗这一层。
const disabledTags = ref<string[]>([...(props.subscription?.renameOptions?.disabled || [])])
const handleToggleDisabled = ({ originalTag, disabled }: { originalTag: string; disabled: boolean }) => {
  const set = new Set(disabledTags.value)
  if (disabled) set.add(originalTag)
  else set.delete(originalTag)
  disabledTags.value = [...set]
}

const effectiveRenameOptions = computed<OpenboxRenameOptions>(() => ({
  ...renameOptions.value,
  overrides: overrides.value,
  disabled: disabledTags.value,
}))

const preview = ref<OpenboxSubscriptionPreview | null>(null)
// 512:预览快照 token 按「来源 + 直连 + 代理出口」记；同来源再次预览 / 保存时带上，后端不再拉一次订阅
const previewToken = ref('')
const previewTokenKey = ref('')
const previewing = ref(false)
const previewErrorMessage = ref('')
const previewProgress = ref<SubscriptionProgress | null>(null)
const loginProgress = ref<SubscriptionProgress | null>(null)
const saveProgress = ref<SubscriptionProgress | null>(null)
const saving = ref(false)
// 多链接抓取时前端知道条数,后端没带 total 也能按它算「第几条 / 共几条」
const urlCount = computed(() => urlEntries.value.filter(({ url }) => url.trim()).length)
// 底栏进度优先级与 526 一致:保存 > 登录 > 预览
const footerProgress = computed(() => {
  if (saving.value) {
    return {
      label: subscriptionProgressLabel(t, 'save', saveProgress.value, urlCount.value),
      percent: subscriptionProgressPercent(saveProgress.value, urlCount.value),
    }
  }
  if (loggingIn.value) {
    return {
      label: subscriptionProgressLabel(t, 'login', loginProgress.value, 0),
      percent: subscriptionProgressPercent(loginProgress.value, 0),
    }
  }
  if (previewing.value) {
    return {
      label: subscriptionProgressLabel(t, 'preview', previewProgress.value, urlCount.value),
      percent: subscriptionProgressPercent(previewProgress.value, urlCount.value),
    }
  }
  return null
})

// content (when the paste-mode textarea is non-empty) wins over url — mirrors
// server/api/subscriptions.mjs's resolveNodes priority, so what's shown in the preview panel is
// always exactly what a save/preview call with these fields would produce.
// 只认当前模式那一路。以前是"有 content 就优先用 content",在模式切换后会出问题:
// 切回「订阅」模式时上一次粘贴的内容还留在 content 里,预览和保存都会继续用它,
// 而界面上根本看不到那段文字。
// 保存时用的名字:留空就回落到默认名。预览要用同一个值,否则「订阅名做前缀」时
// 预览里的前缀和保存后的不一样。
const effectiveName = computed(() => name.value.trim() || t('subscriptionDefaultName'))

const effectiveSource = computed<{ urlEntries?: OpenboxSubscriptionUrlEntry[]; directSubscription?: boolean; content?: string; name?: string; loginId?: string; userAgent?: string } | null>(() => {
  // 只有开了前缀,名字才影响解析结果;否则不带上,免得改个名字就重新拉一次订阅。
  const withName = renameOptions.value.usePrefix ? { name: effectiveName.value } : {}
  if (sourceMode.value === 'login') return loginId.value ? { loginId: loginId.value, ...withName } : null
  if (sourceMode.value === 'paste') {
    const trimmedContent = content.value.trim()
    return trimmedContent ? { content: trimmedContent, ...withName } : null
  }
  // 空行不算;顺序保留,重复的地址服务端按字面去重。带上订阅链接直连的开关,预览跟保存用同一份
  const list = urlEntries.value.map(({ url, enabled }) => ({ url: url.trim(), enabled })).filter(({ url }) => url)
  const userAgent = props.subscription?.userAgent
  return list.length
    ? { urlEntries: list, directSubscription: directSubscription.value, ...(userAgent ? { userAgent } : {}), ...withName }
    : null
})
const hasSource = computed(() => effectiveSource.value !== null)

// 编辑时「来源一点没动」——这时保存不必再把地址 / 粘贴内容 / loginId 发一遍:
// 服务端看到这些字段会重新拉一次订阅,登录来源还会去解析会话(进程重启过就报
// 「登录已失效」,明明只是改个名字)。上游 asPrimaryPoolV1js4 保存前也是这么判的。
const sourceUnchanged = computed(() => {
  const sub = props.subscription
  if (!sub) return false
  if (sourceMode.value !== initialSourceMode()) return false
  if (sourceMode.value === 'login') {
    return Boolean(loginId.value) && loginId.value === sub.account?.id && !loginForm.password
  }
  if (sourceMode.value === 'paste') return content.value.trim() === (sub.content || '').trim()
  const clean = (list: OpenboxSubscriptionUrlEntry[]) =>
    JSON.stringify(list.map(({ url, enabled }) => ({ url: url.trim(), enabled })).filter(({ url }) => url))
  return clean(urlEntries.value) === clean(initialUrls())
})

// 预览快照的复用范围：来源（去掉名字，名字只在启用前缀时由后端指纹单独纳入）+ 直连 + 代理出口。
// 上游 ktBundleForNestedUyq 同口径；来源或直连/出口变了就不带旧 token。
const previewSourceKey = () => {
  const src = effectiveSource.value
  if (!src) return ''
  const { name: _name, ...source } = src
  return JSON.stringify({
    mode: sourceMode.value,
    source,
    directSub: sourceMode.value !== 'paste' ? directSubscription.value : true,
    directWebsite: sourceMode.value === 'login' ? directWebsite.value : true,
    proxyOutbound: proxyOutboundNeeded.value ? proxyOutbound.value.trim() : '',
  })
}
const cachedPreviewToken = () => {
  const key = previewSourceKey()
  return key && previewTokenKey.value === key ? previewToken.value : ''
}
const clearPreviewToken = () => {
  previewToken.value = ''
  previewTokenKey.value = ''
}
const rememberPreviewToken = (result: OpenboxSubscriptionPreview | null | undefined, key: string) => {
  if (result?.previewToken && !result.degraded && !result.warning && key) {
    previewToken.value = result.previewToken
    previewTokenKey.value = key
  } else if (key && previewTokenKey.value === key) {
    clearPreviewToken()
  }
}

// 订阅 DNS 解析填错不在这里拦:上游是允许点保存的,点了才跳到来源分区把出错的那段展开
// (见 handleSave),这样「为什么不能存」有话说,而不是一个灰掉的按钮。
const canSave = computed(
  () => hasSource.value && !loggingIn.value && !saving.value,
)

// Monotonic guard against out-of-order responses: a slow preview call for stale input must
// never clobber a newer one that resolved first.
let previewSeq = 0

const runPreviewNow = async () => {
  const src = effectiveSource.value
  if (!src) return
  if (!validateProxyOutbound()) return

  const seq = ++previewSeq
  const key = previewSourceKey()
  const reuseToken = cachedPreviewToken()
  previewing.value = true
  previewErrorMessage.value = ''
  previewProgress.value = null

  try {
    const result = await previewSubscription({
      ...src,
      // 预览和保存用同一份直连设置(上游 zRecordForLazyWfm);粘贴来源没有链接。官网直连只有登录来源有
      ...(sourceMode.value !== 'paste' ? { directSubscription: directSubscription.value } : {}),
      ...(sourceMode.value === 'login' ? { directWebsite: directWebsite.value } : {}),
      ...(proxyOutboundNeeded.value ? { proxyOutbound: proxyOutbound.value.trim() } : {}),
      renameOptions: effectiveRenameOptions.value,
      ...(reuseToken ? { previewToken: reuseToken } : {}),
    }, {
      onProgress: (progress) => {
        if (seq === previewSeq) previewProgress.value = progress
      },
    })
    if (seq !== previewSeq) return
    preview.value = result
    rememberPreviewToken(result, key)
    // 账号信息跟着预览一起回来,但「密码已存在服务端」只认真正登录过的那一次
    // (上游只把 loginPasswordFresh 放在登录成功里置位):否则占位符会说谎,
    // 定期更新那道「要自动登录就必须有密码」的闸也会被放行。
    if (result.account) {
      account.value = result.account
      usage.value = result.usage || null
    }
    await maybeFillDetectedNodeDns(result.detectedNodeDns)
  } catch (error) {
    if (seq !== previewSeq) return
    const message = error instanceof Error ? error.message : String(error)
    preview.value = null
    if (previewTokenKey.value === key) clearPreviewToken()
    previewErrorMessage.value = t('subscriptionPreviewFailed', { message })
    // 上游把预览失败弹成通知(zeMutableRegistryV2qa5 的 catch);面板里那条常驻提示也留着,
    // 免得提示一闪而过、用户对着报错改地址时没有对照。
    showNotification({
      content: 'subscriptionPreviewFailed',
      type: 'alert-error',
      params: { message },
    })
  } finally {
    if (seq === previewSeq) previewing.value = false
  }
}

const debouncedPreview = debounce(runPreviewNow, 450)

// overrides 也要在里面:手工改名会挪动序号(改过名的节点不占序号),开了订阅名前缀
// 之后最终名字还会在手工名上再加一层——两件事都只有服务端算得准,少了这个依赖,
// 清空手工改名后表里还留着旧名字。450ms 的防抖已经挡住了逐字输入的抖动。
watch(
  [effectiveSource, renameOptions, disabledTags, overrides, directWebsite, directSubscription, proxyOutbound],
  () => {
    if (!hasSource.value) {
      debouncedPreview.cancel()
      previewSeq += 1 // invalidate any in-flight response
      preview.value = null
      clearPreviewToken()
      previewErrorMessage.value = ''
      previewing.value = false
      return
    }
    debouncedPreview()
  },
  { deep: true },
)

// 真正发一次登录:成功就把 loginId / 账号 / 预览写回表单,失败原样抛出,由调用方决定怎么提示。
// 两处用它:点「获取」,以及「改了密码直接保存」时先补一次登录(上游 asPrimaryPoolV1js4 里的
// cVectorForSparseKxp 分支)——后者不能弹「登录失败」,那一步在用户看来是保存。
const runLogin = async () => {
  if (!validateProxyOutbound()) return null
  const seq = ++loginSeq
  loggingIn.value = true
  loginProgress.value = null
  loginId.value = ''
  clearPreviewToken()
  try {
    const result = await loginSubscription({
      ...loginForm,
      // 登录一并把两个直连开关带给服务端(上游把 directSubscription / directWebsite 都放在登录入参里),
      // 服务端存账号时记住它们,后面保存订阅时沿用
      directSubscription: directSubscription.value,
      ...(sourceMode.value === 'login' ? { directWebsite: directWebsite.value } : {}),
      ...(proxyOutboundNeeded.value ? { proxyOutbound: proxyOutbound.value.trim() } : {}),
      name: effectiveName.value,
      renameOptions: effectiveRenameOptions.value,
    }, {
      onProgress: (progress) => {
        if (seq === loginSeq) loginProgress.value = progress
      },
    })
    if (seq !== loginSeq || !isOpen.value) return null
    loginId.value = result.loginId
    account.value = result.account
    usage.value = result.usage || null
    loginPasswordFresh.value = true
    revealedPasswordLength.value = result.account?.savedPasswordLength || Array.from(loginForm.password).length
    loginForm.password = ''
    preview.value = result
    rememberPreviewToken(result, previewSourceKey())
    previewErrorMessage.value = ''
    // 登录拿到的一定是新站点的数据,原文 dns 段的解析器可以放心预填(上游第三个参数传 true)
    await maybeFillDetectedNodeDns(result.detectedNodeDns)
    return result
  } catch (error) {
    // 表单已经又改过 / 又登过一次:这次的结果作废,别把错误弹到新状态上
    if (seq !== loginSeq) return null
    throw error
  } finally {
    if (seq === loginSeq) {
      loggingIn.value = false
      loginProgress.value = null
    }
  }
}

const handleLogin = async () => {
  if (!canLogin.value || loggingIn.value) return
  const rules = JSON.stringify(effectiveRenameOptions.value)
  const prefixName = effectiveName.value
  try {
    const result = await runLogin()
    if (!result) return
    await nextTick()
    // 登录返回的就是预览;等待期间规则和名字没动过,就不必再预览一次
    if (rules === JSON.stringify(effectiveRenameOptions.value) && prefixName === effectiveName.value) debouncedPreview.cancel()
    showNotification({
      content: 'subscriptionLoginFetched',
      type: 'alert-success',
      params: { count: String(result.nodes.length) },
    })
  } catch (error) {
    if (isOpen.value) {
      showNotification({
        content: 'subscriptionLoginFailed',
        type: 'alert-error',
        params: { message: error instanceof Error ? error.message : String(error) },
      })
    }
  }
}

const resetForm = () => {
  debouncedPreview.cancel()
  previewSeq += 1
  activeTab.value = 'source'
  nodesVisited.value = false
  // 编辑模式下用现存值预填;新建时清空
  name.value = props.subscription?.name ?? ''
  urlEntries.value = initialUrls()
  directWebsite.value = props.subscription?.directWebsite !== false
  directSubscription.value = props.subscription?.directSubscription !== false
  proxyOutbound.value = props.subscription?.proxyOutbound || ''
  autoUpdate.value = initialAutoUpdate()
  bandwidthCheck.value = props.subscription?.bandwidthCheck === true
  bandwidthHelpOpen.value = false
  loginPasswordFresh.value = false
  savedPasswordLength.value = Number(props.subscription?.account?.savedPasswordLength || 0)
  revealedPasswordLength.value = 0
  Object.assign(nodeDnsDraft, createDnsDraft(props.subscription?.nodeDns))
  // 表单重置后,「上次自动填的值」也跟着归零,否则第一次预览会误判成用户改过
  autoDnsSnapshot.value = ''
  content.value = props.subscription?.content ?? ''
  overrides.value = { ...(props.subscription?.renameOptions?.overrides || {}) }
  disabledTags.value = [...(props.subscription?.renameOptions?.disabled || [])]
  sourceMode.value = initialSourceMode()
  Object.assign(loginForm, initialLoginForm())
  loginId.value = props.subscription?.account?.id || ''
  account.value = props.subscription?.account || null
  usage.value = props.subscription?.usage || null
  loginSeq += 1
  loggingIn.value = false
  loginProgress.value = null
  preview.value = null
  clearPreviewToken()
  previewing.value = false
  previewProgress.value = null
  previewErrorMessage.value = ''
  saving.value = false
  saveProgress.value = null
}

watch(isOpen, (open) => {
  if (open) {
    resetForm()
    void loadOpenboxNodeGroups()
    helpLoading.value = true
    fetchProfile()
      .then((profile) => {
        if (isOpen.value) helpProfile.value = profile
      })
      .catch(() => {
        if (isOpen.value) helpProfile.value = null
      })
      .finally(() => {
        helpLoading.value = false
      })
  } else {
    // 关掉就别让密码留在内存里,也别让还在飞的登录结果落回表单
    loginSeq += 1
    loginForm.password = ''
    loggingIn.value = false
    loginProgress.value = null
  }
})

onBeforeUnmount(() => {
  loginSeq += 1
  loginForm.password = ''
  debouncedPreview.cancel()
})

// 登录来源开定期更新时,到点要自动登录:密码必须先落到服务端(加密保存)。
// 已经存过(hasSavedPassword)或者这条订阅本来就开着定期更新的,不用再拦。
const loginPasswordStored = computed(
  () =>
    loginPasswordFresh.value ||
    !!(loginId.value && loginId.value === props.subscription?.account?.id && account.value?.hasSavedPassword),
)

const handleSave = async () => {
  if (saving.value || !canSave.value) return

  // 订阅 DNS 解析填了不合格的地址:跳到来源分区、展开、把错误原文弹出来(上游 asPrimaryPoolV1js4 开头)
  if (nodeDnsError.value) {
    activeTab.value = 'source'
    nodeDnsOpen.value = true
    showNotification({ content: nodeDnsError.value, type: 'alert-error' })
    return
  }
  if (!validateProxyOutbound()) return

  if (
    sourceMode.value === 'login' &&
    autoUpdate.value.enabled &&
    !loginPasswordStored.value &&
    props.subscription?.autoUpdate?.enabled !== true &&
    !loginForm.password
  ) {
    activeTab.value = 'source'
    showNotification({ content: 'subscriptionLoginAutoUpdateNeedPassword', type: 'alert-warning' })
    return
  }

  saving.value = true
  saveProgress.value = null

  try {
    // 规则编辑器里「打了字但没回车」的关键词先收进标签再取快照
    const committed = renameEditor.value?.commitAll()
    if (committed) renameOptions.value = committed
    // 登录来源改了密码却没点「获取」:先补一次登录,拿到新的 loginId 再存
    // (上游 cVectorForSparseKxp;失败走下面的保存失败提示,这一步在用户看来就是保存)
    if (sourceMode.value === 'login' && canLogin.value && loginForm.password) {
      // 这次登录作废(表单又改过 / 弹窗已关)就别往下走,免得存成「来源没动」
      if (!(await runLogin())) return
    }
    // 保存哪一路由当前模式决定,和预览用的是同一个来源;编辑时来源没动过就不发,
    // 让服务端沿用记录里的(见 sourceUnchanged)
    // 512:同来源同设置的预览 token 一并带上,后端命中快照就不再拉一次订阅;
    // 编辑粘贴来源且内容未变时与上游一致不带 token(服务端直接用已存内容解析,不联网)。
    const token = cachedPreviewToken()
    const sendToken = token && !(sourceMode.value === 'paste' && sourceUnchanged.value) ? token : ''
    const payload = {
      ...(sourceUnchanged.value ? {} : (effectiveSource.value || {})),
      name: effectiveName.value,
      renameOptions: effectiveRenameOptions.value,
      // 粘贴来的订阅没有地址可回源,计划一律关
      autoUpdate: sourceMode.value !== 'paste' ? autoUpdate.value : { enabled: false, days: 1, hour: 4 },
      // 地址留空或没通过校验 = 不用专用解析器(服务端存成没有);「订阅」「节点」两种来源都能配
      nodeDns: effectiveNodeDns.value,
      // 值还是预览时自动填的那个就标上 auto(上游 nodeDnsAuto):下次预览还能覆盖;
      // 用户改过一个字就按手填存,以后不再被检测值盖掉
      ...(autoDnsSnapshot.value && currentDnsJson() === autoDnsSnapshot.value ? { nodeDnsAuto: true } : {}),
      bandwidthCheck: bandwidthCheck.value,
      // 粘贴来的订阅没有链接,不带直连/代理出口;官网直连只有登录来源有(没有账号就没有官网地址)
      ...(sourceMode.value !== 'paste'
        ? {
            ...(sourceMode.value === 'login' ? { directWebsite: directWebsite.value } : {}),
            directSubscription: directSubscription.value,
            proxyOutbound: proxyOutboundNeeded.value ? proxyOutbound.value.trim() : '',
          }
        : {}),
      ...(sendToken ? { previewToken: sendToken } : {}),
    }
    const res = props.subscription
      ? await updateSubscription(props.subscription.id, payload, {
          onProgress: (progress) => {
            saveProgress.value = progress
          },
        })
      : await createSubscription(payload, {
          onProgress: (progress) => {
            saveProgress.value = progress
          },
        })
    if (sendToken) {
      if (previewToken.value === sendToken) clearPreviewToken()
      if (preview.value?.previewToken === sendToken) preview.value = { ...preview.value, previewToken: undefined }
    }
    emit('saved')
    isOpen.value = false
    notifySubscriptionSaved(res.changed, 'saved', res.skipped, res.applied)
  } catch (error) {
    showNotification({
      content: 'subscriptionSaveFailed',
      type: 'alert-error',
      params: { message: error instanceof Error ? error.message : String(error) },
    })
  } finally {
    saving.value = false
  }
}
</script>
