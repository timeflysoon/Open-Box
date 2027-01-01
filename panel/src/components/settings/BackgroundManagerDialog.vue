<template>
  <DialogWrapper
    v-model="show"
    :title="t('backgroundManager')"
    box-class="w-full max-w-xl max-md:max-h-[90dvh]!"
    content-class="[@media(min-width:640px)_and_(min-height:580px)]:flex [@media(min-width:640px)_and_(min-height:580px)]:flex-col [@media(min-width:640px)_and_(min-height:580px)]:overflow-hidden! [@media(max-width:639px)_and_(min-height:700px)]:flex [@media(max-width:639px)_and_(min-height:700px)]:flex-col [@media(max-width:639px)_and_(min-height:700px)]:overflow-hidden!"
  >
    <div class="app-card-gap flex min-h-0 flex-col">
      <div
        class="relative flex min-h-0 flex-col gap-2"
        @dragenter="handleDragEnter"
        @dragover="handleDragOver"
        @dragleave="handleDragLeave"
        @drop.prevent="handleDrop"
      >
        <div
          v-if="dragging"
          data-bg-drop-overlay
          class="bg-base-100 pointer-events-none absolute inset-y-0 -right-2 -left-1 z-10 flex items-center justify-center rounded-field p-1"
        >
          <div
            class="border-primary bg-primary/10 text-primary flex h-full w-full items-center justify-center gap-2 rounded-field border-2 border-dashed text-sm font-semibold"
          >
            <PhotoIcon
              class="h-5 w-5"
              aria-hidden="true"
            />
            {{ t('backgroundDropHint') }}
          </div>
        </div>

        <div class="flex shrink-0 items-center justify-between gap-2">
          <div class="flex items-baseline gap-2">
            <span class="text-sm font-medium">{{ t('backgroundImages') }}</span>
            <span class="text-base-content/50 font-mono text-xs tabular-nums">
              {{ items.length }} / {{ maxCount }}
            </span>
          </div>
          <button
            type="button"
            class="btn btn-sm"
            :disabled="busy || items.length >= maxCount"
            @click="openFilePicker"
          >
            <span
              v-if="uploading"
              class="loading loading-spinner loading-xs"
            />
            <ArrowUpTrayIcon
              v-else
              class="h-4 w-4"
              aria-hidden="true"
            />
            {{ t('backgroundUpload') }}
          </button>
          <input
            ref="fileInputRef"
            type="file"
            accept="image/jpeg,image/png,image/webp,image/gif,image/avif"
            multiple
            class="hidden"
            @change="handleFileInputChange"
          >
        </div>

        <div
          v-if="loading && items.length === 0"
          class="flex h-28 min-h-20 items-center justify-center"
        >
          <span class="loading loading-spinner loading-sm" />
        </div>

        <div
          v-else-if="items.length > 0"
          data-bg-gallery-scroll
          class="-mr-2 -ml-1 min-h-0 py-1 pr-2 pl-1 [@media(min-width:640px)_and_(min-height:580px)]:max-h-[21rem] [@media(min-width:640px)_and_(min-height:580px)]:overflow-x-hidden [@media(min-width:640px)_and_(min-height:580px)]:overflow-y-auto [@media(min-width:640px)_and_(min-height:580px)]:overscroll-contain [@media(max-width:639px)_and_(min-height:700px)]:max-h-[21rem] [@media(max-width:639px)_and_(min-height:700px)]:overflow-x-hidden [@media(max-width:639px)_and_(min-height:700px)]:overflow-y-auto [@media(max-width:639px)_and_(min-height:700px)]:overscroll-contain"
        >
          <div class="grid grid-cols-3 gap-2 sm:grid-cols-4">
            <div
              v-for="item in items"
              :key="item.id"
              data-bg-gallery-item
              :data-bg-active="isActiveItem(item) ? '' : undefined"
              class="bg-base-200 group relative aspect-video overflow-hidden rounded-field transition-transform active:scale-[0.98]"
              :class="isActiveItem(item) ? 'ring-primary ring-2' : 'ring-base-300/80 ring-1'"
            >
              <button
                type="button"
                data-bg-select
                class="block h-full w-full cursor-pointer overflow-hidden focus-visible:outline-2 focus-visible:outline-offset-[-2px] disabled:cursor-wait"
                :disabled="actionDisabled"
                :aria-label="t('backgroundSelectImage', { name: item.name })"
                :aria-pressed="isActiveItem(item)"
                @click="selectItem(item)"
              >
                <img
                  :src="item.url || `/api/background-images/${encodeURIComponent(item.id)}`"
                  :alt="item.name"
                  loading="lazy"
                  class="h-full w-full object-cover"
                >
              </button>
              <span
                v-if="isActiveItem(item)"
                class="bg-primary text-primary-content pointer-events-none absolute top-1.5 left-1.5 grid size-5 place-items-center rounded-full"
                aria-hidden="true"
              >
                <CheckIcon class="h-3 w-3 stroke-[2.5]" />
              </span>
              <button
                type="button"
                data-bg-delete
                class="btn btn-circle btn-xs bg-base-100/85 hover:bg-base-100 hover:text-error absolute top-1.5 right-1.5 border-0 opacity-100 transition-opacity sm:opacity-0 sm:group-hover:opacity-100 sm:focus-visible:opacity-100"
                :disabled="actionDisabled"
                :aria-label="t('backgroundDeleteImage', { name: item.name })"
                @click.stop="removeItem(item)"
              >
                <span
                  v-if="deletingId === item.id"
                  class="loading loading-spinner loading-xs"
                />
                <TrashIcon
                  v-else
                  class="h-3.5 w-3.5"
                  aria-hidden="true"
                />
              </button>
            </div>
            <button
              v-if="items.length < maxCount"
              type="button"
              data-bg-add-tile
              class="border-base-300 hover:border-primary/60 text-base-content/60 hover:text-base-content flex aspect-video cursor-pointer flex-col items-center justify-center gap-1 rounded-field border border-dashed text-xs transition-colors active:scale-[0.98] disabled:cursor-default disabled:opacity-40"
              :disabled="actionDisabled"
              @click="openFilePicker"
            >
              <PlusIcon
                class="h-4 w-4"
                aria-hidden="true"
              />
              {{ t('backgroundUploadShort') }}
            </button>
          </div>
        </div>

        <button
          v-else
          type="button"
          data-bg-empty-upload
          class="border-base-300 hover:border-primary/60 text-base-content/60 hover:text-base-content flex h-28 min-h-20 w-full cursor-pointer flex-col items-center justify-center gap-1.5 rounded-field border border-dashed text-xs transition-colors active:scale-[0.99] disabled:cursor-default disabled:opacity-40"
          :disabled="actionDisabled"
          @click="openFilePicker"
        >
          <PhotoIcon
            class="h-5 w-5"
            aria-hidden="true"
          />
          {{ t('backgroundEmptyHint') }}
        </button>

        <div
          v-if="remoteURL"
          data-bg-remote-row
          class="setting-item shrink-0 border-b-0 pt-1 pb-0"
        >
          <div class="setting-item-label shrink-0 text-xs">{{ t('backgroundRemoteActive') }}</div>
          <div class="text-base-content/60 min-w-0 flex-1 truncate font-mono text-xs">
            {{ remoteURL }}
          </div>
          <button
            type="button"
            data-bg-remote-clear
            class="btn btn-ghost btn-xs hover:text-error shrink-0"
            :disabled="actionDisabled"
            @click="clearRemoteBackground"
          >
            {{ t('clear') }}
          </button>
        </div>

        <div
          data-bg-display-settings
          class="border-base-300/60 flex shrink-0 flex-col gap-2 border-t pt-3"
        >
          <div class="flex items-center justify-between gap-2">
            <span class="text-sm font-medium">{{ t('backgroundDisplaySettings') }}</span>
            <button
              type="button"
              data-bg-reset-sliders
              class="btn btn-ghost btn-xs"
              :disabled="!hasBackground || displaySettingsAtDefault"
              @click="resetBackgroundDisplaySettings"
            >
              {{ t('reset') }}
            </button>
          </div>
          <div
            class="flex flex-col gap-2"
            :class="!hasBackground && 'opacity-50'"
          >
            <div class="setting-item">
              <label
                :for="`${idPrefix}-bg-opacity`"
                class="setting-item-label"
              >
                {{ t('backgroundOpacity') }}
              </label>
              <input
                :id="`${idPrefix}-bg-opacity`"
                v-model.number="backgroundOpacity"
                type="range"
                min="0"
                max="100"
                class="range range-xs min-w-0 max-w-52 flex-1"
                :disabled="!hasBackground"
                @touchstart.passive.stop
                @touchmove.passive.stop
                @touchend.passive.stop
              >
              <span class="text-base-content/70 w-10 shrink-0 text-right font-mono text-xs tabular-nums">
                {{ backgroundOpacity }}%
              </span>
            </div>
            <div class="setting-item">
              <label
                :for="`${idPrefix}-fg-opacity`"
                class="setting-item-label"
              >
                {{ t('foregroundOpacity') }}
              </label>
              <input
                :id="`${idPrefix}-fg-opacity`"
                v-model.number="dashboardTransparent"
                type="range"
                min="0"
                max="100"
                class="range range-xs min-w-0 max-w-52 flex-1"
                :disabled="!hasBackground"
                @touchstart.passive.stop
                @touchmove.passive.stop
                @touchend.passive.stop
              >
              <span class="text-base-content/70 w-10 shrink-0 text-right font-mono text-xs tabular-nums">
                {{ dashboardTransparent }}%
              </span>
            </div>
            <div class="setting-item">
              <label
                :for="`${idPrefix}-blur`"
                class="setting-item-label"
              >
                {{ t('blurIntensity') }}
              </label>
              <input
                :id="`${idPrefix}-blur`"
                v-model.number="blurIntensity"
                type="range"
                min="0"
                max="40"
                class="range range-xs min-w-0 max-w-52 flex-1"
                :disabled="!hasBackground"
                @touchstart.passive.stop
                @touchmove.passive.stop
                @touchend.passive.stop
              >
              <span class="text-base-content/70 w-10 shrink-0 text-right font-mono text-xs tabular-nums">
                {{ blurIntensity }}px
              </span>
            </div>
            <div class="setting-item">
              <label
                :for="`${idPrefix}-light-mask`"
                class="setting-item-label flex items-center gap-1.5"
              >
                {{ t('backgroundMaskLight') }}
                <span
                  v-if="!isDarkTheme"
                  class="badge badge-ghost badge-xs font-normal"
                >
                  {{ t('backgroundCurrentTheme') }}
                </span>
              </label>
              <input
                :id="`${idPrefix}-light-mask`"
                v-model.number="backgroundMaskLight"
                type="range"
                min="0"
                :max="BACKGROUND_MASK_MAX"
                class="range range-xs min-w-0 max-w-52 flex-1"
                :disabled="!hasBackground"
                @touchstart.passive.stop
                @touchmove.passive.stop
                @touchend.passive.stop
              >
              <span class="text-base-content/70 w-10 shrink-0 text-right font-mono text-xs tabular-nums">
                {{ backgroundMaskLight }}%
              </span>
            </div>
            <div class="setting-item last:border-b-0 last:pb-0">
              <label
                :for="`${idPrefix}-dark-mask`"
                class="setting-item-label flex items-center gap-1.5"
              >
                {{ t('backgroundMaskDark') }}
                <span
                  v-if="isDarkTheme"
                  class="badge badge-ghost badge-xs font-normal"
                >
                  {{ t('backgroundCurrentTheme') }}
                </span>
              </label>
              <input
                :id="`${idPrefix}-dark-mask`"
                v-model.number="backgroundMaskDark"
                type="range"
                min="0"
                :max="BACKGROUND_MASK_MAX"
                class="range range-xs min-w-0 max-w-52 flex-1"
                :disabled="!hasBackground"
                @touchstart.passive.stop
                @touchmove.passive.stop
                @touchend.passive.stop
              >
              <span class="text-base-content/70 w-10 shrink-0 text-right font-mono text-xs tabular-nums">
                {{ backgroundMaskDark }}%
              </span>
            </div>
          </div>
        </div>
      </div>
    </div>
  </DialogWrapper>
</template>

<script setup lang="ts">
import DialogWrapper from '@/components/common/DialogWrapper.vue'
import {
  activateBackground,
  deleteBackground,
  extractBackgroundImageId,
  fetchBackgroundGallery,
  LOCAL_IMAGE,
  uploadBackgroundImage,
  type BackgroundGalleryItem,
} from '@/helper/indexeddb'
import { dismissNotification, showNotification } from '@/helper/notification'
import {
  BACKGROUND_MASK_DARK_DEFAULT,
  BACKGROUND_MASK_LIGHT_DEFAULT,
  BACKGROUND_OPACITY_DEFAULT,
  backgroundMaskDark,
  backgroundMaskLight,
  backgroundOpacity,
  blurIntensity,
  BLUR_INTENSITY_DEFAULT,
  customBackgroundEnabled,
  customBackgroundURL,
  DARK_THEME,
  dashboardTransparent,
  FOREGROUND_OPACITY_DEFAULT,
  resetBackgroundDisplaySettings,
  theme,
} from '@/store/settings'
import {
  ArrowUpTrayIcon,
  CheckIcon,
  PhotoIcon,
  PlusIcon,
  TrashIcon,
} from '@heroicons/vue/24/outline'
import { computed, onBeforeUnmount, ref, useId, watch } from 'vue'
import { useI18n } from 'vue-i18n'

const show = defineModel<boolean>({ required: true })
const { t } = useI18n()
const idPrefix = useId()

const ALLOWED_TYPES = new Set([
  'image/jpeg',
  'image/jpg',
  'image/png',
  'image/webp',
  'image/gif',
  'image/avif',
])
const EXTENSION_TO_MIME: Record<string, string> = {
  '.jpg': 'image/jpeg',
  '.jpeg': 'image/jpeg',
  '.png': 'image/png',
  '.webp': 'image/webp',
  '.gif': 'image/gif',
  '.avif': 'image/avif',
}
const MAX_BYTES = 10 * 1024 * 1024
const BACKGROUND_MASK_MAX = 90
const NOTIFICATION_KEY = 'panel-background-gallery'

const items = ref<BackgroundGalleryItem[]>([])
const activeId = ref('')
const maxCount = ref(20)
const loading = ref(false)
const uploading = ref(false)
const deletingId = ref('')
const selectingId = ref('')
const dragging = ref(false)
let dragDepth = 0
let loadController: AbortController | null = null
let uploadController: AbortController | null = null
let disposed = false

const fileInputRef = ref<HTMLInputElement | null>(null)

const busy = computed(() => uploading.value || !!deletingId.value || !!selectingId.value)
const actionDisabled = computed(() => uploading.value || !!deletingId.value || !!selectingId.value)
const hasBackground = computed(
  () => !!(customBackgroundEnabled.value && (customBackgroundURL.value.trim() || activeId.value)),
)
const remoteURL = computed(() => {
  const value = customBackgroundURL.value.trim()
  if (!value) return ''
  try {
    const url = new URL(value)
    return url.protocol === 'http:' || url.protocol === 'https:' ? value : ''
  } catch {
    return ''
  }
})
const isDarkTheme = computed(() => theme.value === DARK_THEME)
const displaySettingsAtDefault = computed(
  () =>
    backgroundOpacity.value === BACKGROUND_OPACITY_DEFAULT &&
    dashboardTransparent.value === FOREGROUND_OPACITY_DEFAULT &&
    blurIntensity.value === BLUR_INTENSITY_DEFAULT &&
    backgroundMaskLight.value === BACKGROUND_MASK_LIGHT_DEFAULT &&
    backgroundMaskDark.value === BACKGROUND_MASK_DARK_DEFAULT,
)

const isActiveItem = (item: BackgroundGalleryItem) =>
  !remoteURL.value && item.id === activeId.value

const notifyError = (message: string) => {
  showNotification({
    key: NOTIFICATION_KEY,
    content: 'backgroundImageSaveFailed',
    params: { message },
    type: 'alert-error',
  })
}

const errorText = (error: unknown) => (error instanceof Error ? error.message : String(error))

const stopGalleryRequest = () => {
  loadController?.abort()
  loadController = null
  uploadController?.abort()
  uploadController = null
  loading.value = false
  uploading.value = false
  deletingId.value = ''
  selectingId.value = ''
}

const loadGallery = async () => {
  stopGalleryRequest()
  const controller = new AbortController()
  loadController = controller
  loading.value = true
  try {
    const data = await fetchBackgroundGallery(controller.signal)
    if (disposed || !show.value || controller.signal.aborted) return
    items.value = data.items
    activeId.value = data.activeId
    maxCount.value = data.maxCount
    // 旧版 local-image-<时间戳> 在首次打开图库时换成当前图片的真实 ID;
    // 服务端已有 activeId 但本地 customBackgroundURL 为空时也补齐,显示调节才能启用。
    if (!remoteURL.value) {
      if (!data.activeId) {
        customBackgroundURL.value = ''
      } else if (
        !customBackgroundURL.value.trim() ||
        (customBackgroundURL.value.includes(LOCAL_IMAGE) &&
          !extractBackgroundImageId(customBackgroundURL.value))
      ) {
        customBackgroundURL.value = `${LOCAL_IMAGE}-${data.activeId}`
      }
    }
    dismissNotification(NOTIFICATION_KEY)
  } catch (error) {
    if (controller.signal.aborted || disposed) return
    notifyError(errorText(error))
  } finally {
    if (loadController === controller) loadController = null
    if (!disposed) loading.value = false
  }
}

const messageFileNameMIME = (name: string) => {
  const lower = name.toLowerCase()
  const dot = lower.lastIndexOf('.')
  return dot >= 0 ? EXTENSION_TO_MIME[lower.slice(dot)] || '' : ''
}

const isAllowedFile = (file: File) => {
  const type = (file.type || '').toLowerCase()
  return type ? ALLOWED_TYPES.has(type) : !!messageFileNameMIME(file.name)
}

const readFileDataURL = (file: File) =>
  new Promise<string>((resolve, reject) => {
    const reader = new FileReader()
    reader.onload = () => {
      const result = typeof reader.result === 'string' ? reader.result : ''
      if (!result) {
        resolve('')
        return
      }
      if (
        result.startsWith('data:application/octet-stream;base64,') ||
        result.startsWith('data:;base64,')
      ) {
        const mime = messageFileNameMIME(file.name)
        if (mime) {
          resolve(`data:${mime};base64,${result.slice(result.indexOf(',') + 1)}`)
          return
        }
      }
      resolve(result)
    }
    reader.onerror = () => reject(reader.error || new Error('File read failed'))
    reader.readAsDataURL(file)
  })

const uploadFiles = async (files: File[]) => {
  if (!files.length || busy.value) return
  stopGalleryRequest()
  const controller = new AbortController()
  uploadController = controller
  uploading.value = true
  let errorMessage = ''
  let uploadedCount = 0
  try {
    for (const file of files) {
      if (disposed || !show.value || controller.signal.aborted) return
      if (items.value.length >= maxCount.value) {
        errorMessage = t('backgroundGalleryFull', { max: maxCount.value })
        break
      }
      if (!isAllowedFile(file)) {
        errorMessage = t('backgroundUnsupportedFormat')
        continue
      }
      if (file.size > MAX_BYTES) {
        errorMessage = t('backgroundFileTooLarge', { max: 10 })
        continue
      }
      try {
        const dataURL = await readFileDataURL(file)
        if (!dataURL || disposed || !show.value || controller.signal.aborted) return
        const data = await uploadBackgroundImage(dataURL, file.name, controller.signal)
        if (disposed || !show.value || controller.signal.aborted) return
        items.value = data.items
        activeId.value = data.activeId
        maxCount.value = data.maxCount
        if (data.customBackgroundURL !== undefined) {
          customBackgroundURL.value = data.customBackgroundURL
        } else if (data.activeId) {
          customBackgroundURL.value = `${LOCAL_IMAGE}-${data.activeId}`
        }
        if (!customBackgroundEnabled.value) customBackgroundEnabled.value = true
        uploadedCount += 1
      } catch (error) {
        if (controller.signal.aborted || disposed) return
        errorMessage = errorText(error)
      }
    }
    if (errorMessage) {
      notifyError(errorMessage)
    } else if (uploadedCount > 0) {
      dismissNotification(NOTIFICATION_KEY)
    }
  } finally {
    if (uploadController === controller) uploadController = null
    if (!disposed) uploading.value = false
  }
}

const openFilePicker = () => {
  if (busy.value || items.value.length >= maxCount.value) return
  fileInputRef.value?.click()
}

const handleFileInputChange = async (event: Event) => {
  const target = event.target as HTMLInputElement
  const files = target.files ? Array.from(target.files) : []
  target.value = ''
  await uploadFiles(files)
}

const selectItem = async (item: BackgroundGalleryItem) => {
  if (busy.value) return
  if (isActiveItem(item) && customBackgroundURL.value === `${LOCAL_IMAGE}-${item.id}`) return
  stopGalleryRequest()
  selectingId.value = item.id
  dismissNotification(NOTIFICATION_KEY)
  try {
    const data = await activateBackground(item.id)
    items.value = data.items
    activeId.value = data.activeId
    maxCount.value = data.maxCount
    customBackgroundURL.value = data.customBackgroundURL ?? `${LOCAL_IMAGE}-${item.id}`
    if (!customBackgroundEnabled.value) customBackgroundEnabled.value = true
    dismissNotification(NOTIFICATION_KEY)
  } catch (error) {
    notifyError(errorText(error))
  } finally {
    if (selectingId.value === item.id) selectingId.value = ''
  }
}

const removeItem = async (item: BackgroundGalleryItem) => {
  if (busy.value) return
  stopGalleryRequest()
  deletingId.value = item.id
  dismissNotification(NOTIFICATION_KEY)
  try {
    const data = await deleteBackground(item.id)
    const wasRemote = !!remoteURL.value
    items.value = data.items
    activeId.value = data.activeId
    maxCount.value = data.maxCount
    if (!wasRemote) {
      if (data.customBackgroundURL !== undefined) {
        customBackgroundURL.value = data.customBackgroundURL
      } else if (data.activeId) {
        customBackgroundURL.value = `${LOCAL_IMAGE}-${data.activeId}`
      } else {
        customBackgroundURL.value = ''
      }
    }
    dismissNotification(NOTIFICATION_KEY)
  } catch (error) {
    notifyError(errorText(error))
  } finally {
    if (deletingId.value === item.id) deletingId.value = ''
  }
}

const clearRemoteBackground = () => {
  if (busy.value || !remoteURL.value) return
  customBackgroundURL.value = ''
}

const hasDraggedFiles = (event: DragEvent) =>
  Array.from(event.dataTransfer?.types ?? []).includes('Files')

const resetDragState = () => {
  dragDepth = 0
  dragging.value = false
}

const handleDragEnter = (event: DragEvent) => {
  if (!hasDraggedFiles(event)) return
  dragDepth += 1
  dragging.value = true
}

const handleDragOver = (event: DragEvent) => {
  if (hasDraggedFiles(event)) event.preventDefault()
}

const handleDragLeave = (event: DragEvent) => {
  if (!hasDraggedFiles(event) && dragDepth === 0) return
  dragDepth = Math.max(0, dragDepth - 1)
  if (dragDepth === 0) dragging.value = false
}

const handleDrop = async (event: DragEvent) => {
  resetDragState()
  if (!hasDraggedFiles(event)) return
  const files = event.dataTransfer?.files ? Array.from(event.dataTransfer.files) : []
  await uploadFiles(files)
}

const handleWindowDragEnd = () => resetDragState()
const handleWindowDrop = () => resetDragState()

watch(
  show,
  (open) => {
    if (open) {
      window.addEventListener('dragend', handleWindowDragEnd)
      window.addEventListener('drop', handleWindowDrop)
      void loadGallery()
    } else {
      window.removeEventListener('dragend', handleWindowDragEnd)
      window.removeEventListener('drop', handleWindowDrop)
      stopGalleryRequest()
      resetDragState()
      dismissNotification(NOTIFICATION_KEY)
    }
  },
  { immediate: true },
)

onBeforeUnmount(() => {
  disposed = true
  window.removeEventListener('dragend', handleWindowDragEnd)
  window.removeEventListener('drop', handleWindowDrop)
  stopGalleryRequest()
  dismissNotification(NOTIFICATION_KEY)
})
</script>
