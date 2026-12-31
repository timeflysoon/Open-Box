<template>
  <div class="setting-item">
    <div class="setting-item-label">
      {{ $t('language') }}
    </div>
    <select
      class="select select-sm w-48"
      :value="languagePreference"
      :disabled="loading"
      :aria-busy="loading || undefined"
      @change="handleChange"
    >
      <option
        v-for="opt in [LANGUAGE_SYSTEM, ...Object.values(LANG)]"
        :key="opt"
        :value="opt"
      >
        {{ opt === LANGUAGE_SYSTEM ? $t('themeMode_system') : langLabelMap[opt] || opt }}
      </option>
    </select>
  </div>
</template>

<script setup lang="ts">
import { LANG } from '@/constant'
import { detectDefaultLanguage } from '@/helper/utils'
import { LANGUAGE_SYSTEM, languagePreference } from '@/store/settings'
import { showNotification } from '@/helper/notification'
import { loadLanguage } from '@/i18n'
import { ref } from 'vue'

const loading = ref(false)
const langLabelMap = {
  [LANG.EN_US]: 'English',
  [LANG.ZH_CN]: '简体中文',
  [LANG.ZH_TW]: '繁體中文',
}

const handleChange = async (e: Event) => {
  const select = e.currentTarget as HTMLSelectElement
  const next = select.value
  if (loading.value) return
  loading.value = true
  try {
    if (next === LANGUAGE_SYSTEM) {
      await loadLanguage(detectDefaultLanguage(navigator.language), false)
      languagePreference.value = LANGUAGE_SYSTEM
    } else {
      await loadLanguage(next as LANG)
    }
  } catch {
    select.value = languagePreference.value
    showNotification({ content: 'languageLoadFailed', type: 'alert-error' })
  } finally {
    loading.value = false
  }
}
</script>
