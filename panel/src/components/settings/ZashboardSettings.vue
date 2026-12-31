<template>
  <!-- dashboard -->
  <div
    v-if="hasVisibleItems"
    class="settings-section relative flex flex-col app-card-gap app-card-inset text-sm"
  >
    <!-- 标题就是「通用」:这块(语言/圆角/背景/主题)和下面 GeneralSettings 的几行合成一组 -->
    <div class="settings-title">
      {{ $t('general') }}
      <button
        class="btn btn-sm absolute top-[var(--app-card-space)] right-[var(--app-card-space)]"
        @click="refreshPages"
        v-if="isPWA"
      >
        {{ $t('refresh') }}
        <ArrowPathIcon class="h-4 w-4" />
      </button>
    </div>
    <div class="settings-grid">
      <LanguageSelect v-if="isVisibleLanguage" />
      <div
        v-if="isVisibleCustomBackgroundURL"
        class="setting-item"
      >
        <label class="setting-item-label flex items-center gap-2">
          {{ $t('customBackgroundURL') }}
          <input
            v-model="customBackgroundEnabled"
            type="checkbox"
            role="switch"
            class="toggle toggle-sm shrink-0"
            :aria-label="$t('showPanelBackground')"
          />
        </label>
        <button
          type="button"
          data-open-background-manager
          class="btn btn-sm shrink-0 gap-1"
          @click="showBackgroundManager = true"
        >
          {{ $t('backgroundManager') }}
          <ChevronRightIcon
            class="h-3.5 w-3.5 shrink-0"
            aria-hidden="true"
          />
        </button>
      </div>
      <div
        v-if="isVisibleGlobalRadius"
        class="setting-item"
      >
        <label
          for="global-corner-radius"
          class="setting-item-label"
        >
          {{ $t('globalRadius') }}
        </label>
        <NumberStepper
          id="global-corner-radius"
          v-model="globalRadius"
          :label="$t('globalRadius')"
          unit="px"
          :min="0"
          :max="50"
          integer
        />
      </div>
      <div
        v-if="isVisibleTheme"
        class="setting-item"
      >
        <div class="setting-item-label">
          {{ $t('theme') }}
        </div>
        <select
          class="select select-sm w-48"
          v-model="themeMode"
        >
          <option
            v-for="mode in THEME_MODES"
            :key="mode"
            :value="mode"
          >
            {{ $t(`themeMode_${mode}`) }}
          </option>
        </select>
      </div>
      <!-- GeneralSettings 把它的几行(空闲 UDP / 修改密码 / IP 信息 API)放进来,和上面同一个网格 -->
      <slot />
    </div>
    <!-- 「布局」小节由 GeneralSettings 通过具名插槽放进来,和「通用」同在一张卡片里(v0.1.413) -->
    <slot name="layout" />
    <!-- 「更新面板 / 自动更新」已去掉:面板由 Open-Box 自己发布,sing-box 也没有 /upgrade/ui 接口 -->
  </div>
  <BackgroundManagerDialog v-model="showBackgroundManager" />
</template>

<script setup lang="ts">
import BackgroundManagerDialog from '@/components/settings/BackgroundManagerDialog.vue'
import LanguageSelect from '@/components/settings/LanguageSelect.vue'
import { useIsSettingVisible } from '@/composables/settings'
import { GENERAL_ITEM_KEYS } from '@/config/settingsItems'
import { isPWA } from '@/helper/utils'
import {
  customBackgroundEnabled,
  globalRadius,
  themeMode,
  THEME_MODES,
} from '@/store/settings'
import { ArrowPathIcon, ChevronRightIcon } from '@heroicons/vue/24/outline'
import { computed, ref } from 'vue'
import NumberStepper from '../common/NumberStepper.vue'

const k = GENERAL_ITEM_KEYS
const isVisibleLanguage = useIsSettingVisible(k.language)
const isVisibleCustomBackgroundURL = useIsSettingVisible(k.customBackgroundURL)
const isVisibleGlobalRadius = useIsSettingVisible(k.globalRadius)
const isVisibleTheme = useIsSettingVisible(k.defaultTheme)

const showBackgroundManager = ref(false)

const hasVisibleItems = computed(() => {
  return (
    isVisibleLanguage.value ||
    isVisibleCustomBackgroundURL.value ||
    isVisibleGlobalRadius.value ||
    isVisibleTheme.value
  )
})

const refreshPages = async () => {
  const registrations = await navigator.serviceWorker.getRegistrations()

  for (const registration of registrations) {
    registration.unregister()
  }
  window.location.reload()
}
</script>
