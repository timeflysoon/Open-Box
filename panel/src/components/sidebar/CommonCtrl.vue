<template>
  <!-- 卡片:硬件负载、网络状态(连接 / 活跃终端 / 上下行那几个数)。运行时长和启动 / 停止 / 重启不进卡片,
       直接摆在侧边栏这一层——以前是卡片套卡片,看着像两层壳。 -->
  <div
    class="app-card-gap flex shrink-0 flex-col text-sm"
    data-sidebar-controls
  >
    <div
      class="flex items-center justify-between gap-2"
      data-sidebar-toolbar
    >
      <!-- 内核标识:图标 + 内核名(对齐上游的 data-sidebar-kernel 那行)。只在服务端回了内核名时显示,
           老服务端 / 内核选择文件无效时没有这个字段,整行不出现。 -->
      <div
        v-if="kernelName"
        class="flex min-w-0 items-center gap-1.5"
        data-sidebar-kernel
      >
        <KernelIcon :kernel="kernelName" />
        <span class="truncate">{{ kernelLabel }}</span>
      </div>
      <!-- 语言 / 主题快捷按钮(上游 v0.1.530 侧边栏)。 -->
      <div
        class="ml-auto flex shrink-0 items-center gap-1"
        data-sidebar-quick-actions
      >
        <button
          ref="languageTriggerRef"
          type="button"
          data-sidebar-language-trigger
          class="sidebar-toggle-btn btn btn-ghost btn-square btn-xs"
          :class="[languageOpen && 'bg-base-content/10', languageBusy && 'cursor-wait opacity-50']"
          :aria-disabled="languageBusy || undefined"
          :aria-busy="languageBusy || undefined"
          :aria-label="$t('language')"
          aria-haspopup="menu"
          :aria-expanded="languageOpen"
          :aria-controls="languageOpen ? 'sidebar-language-menu' : undefined"
          @click="toggleMenu(languageDropdown, themeDropdown)"
          @keydown.down.prevent="onTriggerArrowDown(languageOpen, languageDropdown, themeDropdown)"
        >
          <LanguageIcon
            v-if="languagePreference === LANGUAGE_SYSTEM"
            class="h-3.5 w-3.5"
            aria-hidden="true"
          />
          <span
            v-else
            data-sidebar-language-badge
            class="inline-flex h-3.5 w-3.5 shrink-0 items-center justify-center leading-none select-none"
            :class="languageBadgeClass(languagePreference)"
            aria-hidden="true"
          >
            {{ languageBadge[languagePreference] || languagePreference }}
          </span>
        </button>
        <button
          ref="themeTriggerRef"
          type="button"
          data-sidebar-theme-trigger
          class="sidebar-toggle-btn btn btn-ghost btn-square btn-xs"
          :class="themeOpen && 'bg-base-content/10'"
          :aria-label="$t('theme')"
          aria-haspopup="menu"
          :aria-expanded="themeOpen"
          :aria-controls="themeOpen ? 'sidebar-theme-menu' : undefined"
          @click="toggleMenu(themeDropdown, languageDropdown)"
          @keydown.down.prevent="onTriggerArrowDown(themeOpen, themeDropdown, languageDropdown)"
        >
          <component
            :is="themeIcon(themeMode)"
            class="h-3.5 w-3.5"
            aria-hidden="true"
          />
        </button>
      </div>
    </div>
    <Teleport to="#app-content">
      <div
        v-if="languageOpen"
        id="sidebar-language-menu"
        ref="languagePanelRef"
        data-sidebar-language-menu
        class="app-popover border-base-content/10 z-[1000] rounded-lg border p-1.5 text-sm shadow-lg"
        :style="languageStyle"
        role="menu"
        :aria-label="$t('language')"
        @focusout="onMenuFocusOut($event, languageDropdown)"
        @keydown.tab.prevent="closeAndFocusTrigger(languageDropdown)"
        @keydown.down.prevent="moveMenuFocus(languagePanelRef, 1)"
        @keydown.up.prevent="moveMenuFocus(languagePanelRef, -1)"
        @keydown.home.prevent="focusMenuEdge(languagePanelRef, 'first')"
        @keydown.end.prevent="focusMenuEdge(languagePanelRef, 'last')"
      >
        <button
          v-for="option in LANGUAGE_OPTIONS"
          :key="option"
          type="button"
          role="menuitemradio"
          :aria-checked="option === languagePreference"
          :data-language-option="option"
          class="hover:bg-base-200 focus-visible:bg-base-200 flex w-full cursor-pointer items-center gap-2 rounded-md px-2.5 py-1.5 text-start"
          :class="option === languagePreference && 'bg-base-200'"
          :disabled="languageBusy"
          @click="selectLanguage(option)"
        >
          <LanguageIcon
            v-if="option === LANGUAGE_SYSTEM"
            class="size-4 shrink-0"
            aria-hidden="true"
          />
          <span
            v-else
            class="inline-flex size-4 shrink-0 items-center justify-center leading-none select-none"
            :class="languageBadgeClass(option)"
            aria-hidden="true"
          >
            {{ languageBadge[option] || option }}
          </span>
          <span class="min-w-0 flex-1 truncate">
            {{ option === LANGUAGE_SYSTEM ? $t('languageMode_system') : languageName(option) }}
          </span>
          <CheckIcon
            v-if="option === languagePreference"
            class="size-3.5 shrink-0"
            aria-hidden="true"
          />
        </button>
      </div>
    </Teleport>
    <Teleport to="#app-content">
      <div
        v-if="themeOpen"
        id="sidebar-theme-menu"
        ref="themePanelRef"
        data-sidebar-theme-menu
        class="app-popover border-base-content/10 z-[1000] rounded-lg border p-1.5 text-sm shadow-lg"
        :style="themeStyle"
        role="menu"
        :aria-label="$t('theme')"
        @focusout="onMenuFocusOut($event, themeDropdown)"
        @keydown.tab.prevent="closeAndFocusTrigger(themeDropdown)"
        @keydown.down.prevent="moveMenuFocus(themePanelRef, 1)"
        @keydown.up.prevent="moveMenuFocus(themePanelRef, -1)"
        @keydown.home.prevent="focusMenuEdge(themePanelRef, 'first')"
        @keydown.end.prevent="focusMenuEdge(themePanelRef, 'last')"
      >
        <button
          v-for="option in THEME_MODES"
          :key="option"
          type="button"
          role="menuitemradio"
          :aria-checked="option === themeMode"
          :data-theme-option="option"
          class="hover:bg-base-200 focus-visible:bg-base-200 flex w-full cursor-pointer items-center gap-2 rounded-md px-2.5 py-1.5 text-start"
          :class="option === themeMode && 'bg-base-200'"
          @click="selectTheme(option)"
        >
          <component
            :is="themeIcon(option)"
            class="size-4 shrink-0"
            aria-hidden="true"
          />
          <span class="min-w-0 flex-1 truncate">{{ $t(`themeMode_${option}`) }}</span>
          <CheckIcon
            v-if="option === themeMode"
            class="size-3.5 shrink-0"
            aria-hidden="true"
          />
        </button>
      </div>
    </Teleport>
    <!-- 硬件负载和网络状态两张卡片,显示哪张由设置里的「左侧栏显示」决定;内边距 12px,和上面的图表卡片一样 -->
    <SystemResourcesCard v-if="sidebarDisplay === 'hardware' || sidebarDisplay === 'both'" />
    <div
      v-if="sidebarDisplay === 'network' || sidebarDisplay === 'both'"
      class="card app-card-inset"
    >
      <StatisticsStats type="ctrl" />
    </div>
    <!-- 左:内核运行时长,贴着卡片左边;右:启动/停止/重启,贴着卡片右边——和卡片的外边对齐,不是内容边 -->
    <div class="flex items-center justify-between gap-2">
      <div class="flex min-w-0 flex-col leading-tight">
        <span class="text-base-content/60 text-xs">{{ $t('kernelUptimeLabel') }}</span>
        <span class="truncate text-sm font-medium tabular-nums">{{ uptimeText }}</span>
      </div>
      <KernelActionButtons class="shrink-0" />
    </div>
  </div>
</template>

<script setup lang="ts">
import { kernelUptimeText, serviceStatus } from '@/composables/kernelService'
import { useAnchoredDropdown } from '@/composables/anchoredDropdown'
import { LANG } from '@/constant'
import { showNotification } from '@/helper/notification'
import { loadLanguage } from '@/i18n'
import {
  LANGUAGE_SYSTEM,
  THEME_MODES,
  languagePreference,
  sidebarDisplay,
  systemLanguage,
  themeMode,
  type ThemeMode,
} from '@/store/settings'
import {
  CheckIcon,
  ComputerDesktopIcon,
  LanguageIcon,
  MoonIcon,
  SunIcon,
} from '@heroicons/vue/24/outline'
import { computed, nextTick, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import KernelIcon from '../kernel/KernelIcon.vue'
import StatisticsStats from '../overview/StatisticsStats.vue'
import KernelActionButtons from './KernelActionButtons.vue'
import SystemResourcesCard from './SystemResourcesCard.vue'

const { t } = useI18n()
const uptimeText = computed(() => kernelUptimeText(t))

// 当前内核(服务端在 service/status 的 core 里给)。上游把这行的名字映射成
// 「sing-box → Sing-Box / mihomo → Mihomo」两种写法,这里照抄同一张表;表里没有就原样显示。
const kernelName = computed(() => serviceStatus.value?.core.kernel || '')
const KERNEL_LABELS: Record<string, string> = { 'sing-box': 'Sing-Box', mihomo: 'Mihomo' }
const kernelLabel = computed(() => KERNEL_LABELS[kernelName.value] || kernelName.value)

const LANGUAGE_OPTIONS = [LANGUAGE_SYSTEM, ...Object.values(LANG)] as const
type LanguageOption = (typeof LANGUAGE_OPTIONS)[number]
const LANGUAGE_NAMES: Record<string, string> = {
  [LANG.EN_US]: 'English',
  [LANG.ZH_CN]: '简体中文',
  [LANG.ZH_TW]: '繁體中文',
}
const languageBadge: Record<string, string> = {
  [LANG.EN_US]: 'EN',
  [LANG.ZH_CN]: '简',
  [LANG.ZH_TW]: '繁',
}
const languageName = (option: string) => LANGUAGE_NAMES[option] || option
const languageBadgeClass = (option: string) =>
  option === LANG.EN_US ? 'text-[10px] font-semibold tracking-tighter' : 'text-[12px] font-medium'

const themeIconMap = {
  system: ComputerDesktopIcon,
  light: SunIcon,
  dark: MoonIcon,
}
const themeIcon = (mode: ThemeMode | string) =>
  themeIconMap[mode as ThemeMode] || themeIconMap.system

const languageDropdown = useAnchoredDropdown({ minWidth: 188 })
const themeDropdown = useAnchoredDropdown({ minWidth: 188 })
const { open: languageOpen, triggerRef: languageTriggerRef, panelRef: languagePanelRef, style: languageStyle } =
  languageDropdown
const { open: themeOpen, triggerRef: themeTriggerRef, panelRef: themePanelRef, style: themeStyle } =
  themeDropdown

const languageBusy = ref(false)

const menuButtons = (panel: HTMLElement | null) =>
  panel ? Array.from(panel.querySelectorAll<HTMLButtonElement>('button:enabled')) : []

const focusMenu = async (dropdown: typeof languageDropdown) => {
  await nextTick()
  if (!dropdown.open.value) return
  const panel = dropdown.panelRef.value
  ;(
    panel?.querySelector<HTMLButtonElement>('button[aria-checked="true"]:enabled') ??
    panel?.querySelector<HTMLButtonElement>('button:enabled')
  )?.focus()
}

const moveMenuFocus = (panel: HTMLElement | null, step: number) => {
  const buttons = menuButtons(panel)
  if (!buttons.length) return
  const index = buttons.findIndex((button) => button === document.activeElement)
  const next =
    index === -1
      ? step > 0
        ? 0
        : buttons.length - 1
      : (index + step + buttons.length) % buttons.length
  buttons[next]?.focus()
}

const focusMenuEdge = (panel: HTMLElement | null, edge: 'first' | 'last') => {
  const buttons = menuButtons(panel)
  buttons[edge === 'first' ? 0 : buttons.length - 1]?.focus()
}

const closeAndFocusTrigger = (dropdown: typeof languageDropdown) => {
  dropdown.close()
  dropdown.triggerRef.value?.focus({ preventScroll: true })
}

const onMenuFocusOut = (event: FocusEvent, dropdown: typeof languageDropdown) => {
  const next = event.relatedTarget
  if (
    next instanceof Node &&
    next !== dropdown.triggerRef.value &&
    !dropdown.panelRef.value?.contains(next)
  ) {
    dropdown.close()
  }
}

const toggleMenu = async (
  current: typeof languageDropdown,
  other: typeof languageDropdown,
) => {
  if (current === languageDropdown && languageBusy.value) return
  other.close()
  current.toggle()
  if (current.open.value) await focusMenu(current)
}

const onTriggerArrowDown = async (
  isOpen: boolean,
  current: typeof languageDropdown,
  other: typeof languageDropdown,
) => {
  if (!isOpen) await toggleMenu(current, other)
}

const selectLanguage = async (option: LanguageOption) => {
  closeAndFocusTrigger(languageDropdown)
  if (languageBusy.value || option === languagePreference.value) return
  languageBusy.value = true
  try {
    if (option === LANGUAGE_SYSTEM) {
      await loadLanguage(systemLanguage.value, false)
      languagePreference.value = LANGUAGE_SYSTEM
    } else {
      await loadLanguage(option)
    }
  } catch {
    showNotification({
      content: 'languageLoadFailed',
      type: 'alert-error',
      key: 'language-load-failed',
    })
  } finally {
    languageBusy.value = false
  }
}

const selectTheme = (option: ThemeMode) => {
  themeMode.value = option
  closeAndFocusTrigger(themeDropdown)
}
</script>
