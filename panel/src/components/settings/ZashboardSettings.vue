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
        <div
          class="join min-w-0"
          :class="isBackgroundDragOver ? 'ring-primary rounded-field ring-1' : ''"
          @dragenter.prevent="isBackgroundDragOver = true"
          @dragover.prevent="isBackgroundDragOver = true"
          @dragleave.prevent="handleBackgroundDragLeave"
          @drop.prevent="handleBackgroundDrop"
        >
          <TextInput
            class="join-item w-38 min-w-0"
            v-model="customBackgroundURL"
            :clearable="true"
            @update:modelValue="handlerBackgroundURLChange"
          />
          <button
            class="btn join-item btn-sm shrink-0"
            :title="$t('customBackgroundURL')"
            @click="handlerClickUpload"
          >
            <ArrowUpTrayIcon class="h-4 w-4" />
          </button>
          <button
            class="btn join-item btn-sm shrink-0"
            :aria-label="$t('customBackgroundURL')"
            :title="$t('customBackgroundURL')"
            @click="openBackgroundManager"
          >
            <PhotoIcon class="h-4 w-4" />
          </button>
        </div>
        <button
          class="btn btn-circle join-item btn-sm shrink-0"
          v-if="customBackgroundURL"
          @click="displayBgProperty = !displayBgProperty"
        >
          <AdjustmentsHorizontalIcon class="h-4 w-4" />
        </button>
        <input
          ref="inputFileRef"
          type="file"
          accept="image/*"
          class="hidden"
          @change="handlerFileChange"
        />
      </div>
      <template v-if="customBackgroundURL && displayBgProperty && isVisibleTransparent">
        <div class="setting-item">
          <div class="setting-item-label">
            {{ $t('transparent') }}
          </div>
          <input
            type="range"
            min="0"
            max="100"
            v-model="dashboardTransparent"
            class="range max-w-64"
            @touchstart.passive.stop
            @touchmove.passive.stop
            @touchend.passive.stop
          />
        </div>
      </template>
      <template v-if="customBackgroundURL && displayBgProperty && isVisibleBlurIntensity">
        <div class="setting-item">
          <div class="setting-item-label">
            {{ $t('blurIntensity') }}
          </div>
          <input
            type="range"
            min="0"
            max="40"
            v-model="blurIntensity"
            class="range max-w-64"
            @touchstart.stop
            @touchmove.stop
            @touchend.stop
          />
        </div>
      </template>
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
    <DialogWrapper
      v-model="showBackgroundManager"
      :title="$t('customBackgroundURL')"
      box-class="max-w-2xl"
    >
      <div
        v-if="backgroundPresetsLoading"
        class="flex justify-center py-8"
      >
        <span class="loading loading-spinner" />
      </div>
      <div
        v-else-if="backgroundPresets.length === 0"
        class="py-8 text-center text-base-content/60"
      >
        {{ $t('backgroundImageSaveFailed', { message: 'HTTP' }) }}
      </div>
      <div
        v-else
        class="grid grid-cols-2 gap-3 sm:grid-cols-3"
      >
        <button
          v-for="item in backgroundPresets"
          :key="item.id"
          type="button"
          class="group relative aspect-video overflow-hidden rounded-box border-2 bg-base-200"
          :class="currentBackgroundPreset === item.id ? 'border-primary' : 'border-transparent'"
          :aria-label="item.name"
          :title="item.name"
          @click="applyBackgroundPreset(item)"
        >
          <img
            :src="item.url"
            :alt="item.name"
            class="h-full w-full object-cover"
            loading="lazy"
          />
          <span
            v-if="currentBackgroundPreset === item.id"
            class="badge badge-primary badge-sm absolute right-1 bottom-1"
          >
            <CheckIcon class="h-3 w-3" />
          </span>
        </button>
      </div>
    </DialogWrapper>
  </div>
</template>

<script setup lang="ts">
import DialogWrapper from '@/components/common/DialogWrapper.vue'
import LanguageSelect from '@/components/settings/LanguageSelect.vue'
import { useIsSettingVisible } from '@/composables/settings'
import { GENERAL_ITEM_KEYS } from '@/config/settingsItems'
import { deleteBase64FromIndexedDB, LOCAL_IMAGE, saveBase64ToIndexedDB } from '@/helper/indexeddb'
import { showNotification } from '@/helper/notification'
import { isPWA } from '@/helper/utils'
import { fetchServerApi } from '@/store/auth'
import {
  themeMode,
  THEME_MODES,
  blurIntensity,
  customBackgroundEnabled,
  customBackgroundURL,
  dashboardTransparent,
  globalRadius,
} from '@/store/settings'
import { AdjustmentsHorizontalIcon, ArrowPathIcon, ArrowUpTrayIcon, CheckIcon, PhotoIcon } from '@heroicons/vue/24/outline'
import { computed, ref, watch } from 'vue'
import NumberStepper from '../common/NumberStepper.vue'
import TextInput from '../common/TextInput.vue'

const k = GENERAL_ITEM_KEYS
const isVisibleLanguage = useIsSettingVisible(k.language)
const isVisibleCustomBackgroundURL = useIsSettingVisible(k.customBackgroundURL)
const isVisibleTransparent = useIsSettingVisible(k.transparent)
const isVisibleBlurIntensity = useIsSettingVisible(k.blurIntensity)
const isVisibleGlobalRadius = useIsSettingVisible(k.globalRadius)
const isVisibleTheme = useIsSettingVisible(k.defaultTheme)

const displayBgProperty = ref(false)
const isBackgroundDragOver = ref(false)

const hasVisibleItems = computed(() => {
  return (
    isVisibleLanguage.value ||
    isVisibleCustomBackgroundURL.value ||
    (customBackgroundURL.value && displayBgProperty.value && isVisibleTransparent.value) ||
    (customBackgroundURL.value && displayBgProperty.value && isVisibleBlurIntensity.value) ||
    isVisibleGlobalRadius.value ||
    isVisibleTheme.value
  )
})

watch(customBackgroundURL, (value) => {
  if (value) {
    displayBgProperty.value = true
  }
})

const inputFileRef = ref()
const handlerClickUpload = () => {
  inputFileRef.value?.click()
}

const handlerBackgroundURLChange = async () => {
  if (!customBackgroundURL.value.includes(LOCAL_IMAGE)) {
    await deleteBase64FromIndexedDB()
  }
}

const applyBackgroundFile = async (file?: File | null) => {
  if (!file) return

  if (!file.type.startsWith('image/')) {
    return
  }

  const reader = new FileReader()
  reader.onload = async () => {
    try {
      await saveBase64ToIndexedDB(reader.result as string)
      customBackgroundURL.value = LOCAL_IMAGE + '-' + Date.now()
    } catch (error) {
      showNotification({
        key: 'panel-background-save',
        content: 'backgroundImageSaveFailed',
        params: { message: error instanceof Error ? error.message : String(error) },
        type: 'alert-error',
      })
    }
  }
  reader.readAsDataURL(file)
}

const handlerFileChange = async (e: Event) => {
  const file = (e.target as HTMLInputElement).files?.[0]
  await applyBackgroundFile(file)
  ;(e.target as HTMLInputElement).value = ''
}

const handleBackgroundDragLeave = (event: DragEvent) => {
  const currentTarget = event.currentTarget as HTMLElement | null
  const relatedTarget = event.relatedTarget as Node | null

  if (!currentTarget || (relatedTarget && currentTarget.contains(relatedTarget))) {
    return
  }

  isBackgroundDragOver.value = false
}

const handleBackgroundDrop = async (event: DragEvent) => {
  isBackgroundDragOver.value = false
  const file = event.dataTransfer?.files?.[0]
  await applyBackgroundFile(file)
}


type BackgroundPreset = { id: string; name: string; mime: string; url: string }
const showBackgroundManager = ref(false)
const backgroundPresets = ref<BackgroundPreset[]>([])
const backgroundPresetsLoading = ref(false)
const backgroundPresetsLoaded = ref(false)
const currentBackgroundPreset = computed(() => {
  const current = customBackgroundURL.value
  if (!current.includes(LOCAL_IMAGE)) return ''
  return backgroundPresets.value.find((item) => current.includes(item.id))?.id || ''
})

const openBackgroundManager = async () => {
  showBackgroundManager.value = true
  if (backgroundPresetsLoaded.value || backgroundPresetsLoading.value) return
  backgroundPresetsLoading.value = true
  try {
    const response = await fetchServerApi('/api/backgrounds', { headers: { Accept: 'application/json' } })
    if (!response.ok) throw new Error(`HTTP ${response.status}`)
    const data = (await response.json()) as { items?: BackgroundPreset[] }
    backgroundPresets.value = (data.items || []).map((item) => ({
      id: item.id,
      name: item.name || item.id,
      mime: item.mime || 'image/jpeg',
      url: item.url || `/api/backgrounds/${encodeURIComponent(item.id)}`,
    }))
    backgroundPresetsLoaded.value = true
  } catch (error) {
    showNotification({
      key: 'panel-background-gallery',
      content: 'backgroundImageSaveFailed',
      params: { message: error instanceof Error ? error.message : String(error) },
      type: 'alert-error',
    })
  } finally {
    backgroundPresetsLoading.value = false
  }
}

const applyBackgroundPreset = async (item: BackgroundPreset) => {
  try {
    const response = await fetchServerApi(item.url)
    if (!response.ok) throw new Error(`HTTP ${response.status}`)
    const blob = await response.blob()
    const dataUrl = await new Promise<string>((resolve, reject) => {
      const reader = new FileReader()
      reader.onload = () => resolve(String(reader.result || ''))
      reader.onerror = () => reject(reader.error || new Error('File read failed'))
      reader.readAsDataURL(blob)
    })
    await saveBase64ToIndexedDB(dataUrl)
    customBackgroundURL.value = `${LOCAL_IMAGE}-${item.id}-${Date.now()}`
    customBackgroundEnabled.value = true
    showBackgroundManager.value = false
  } catch (error) {
    showNotification({
      key: 'panel-background-save',
      content: 'backgroundImageSaveFailed',
      params: { message: error instanceof Error ? error.message : String(error) },
      type: 'alert-error',
    })
  }
}

const refreshPages = async () => {
  const registrations = await navigator.serviceWorker.getRegistrations()

  for (const registration of registrations) {
    registration.unregister()
  }
  window.location.reload()
}
</script>
