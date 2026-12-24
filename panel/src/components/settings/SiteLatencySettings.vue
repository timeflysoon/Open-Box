<template>
  <!-- 测试站点:概览「站点延迟」按这里的站点测速。图标 / 名称 / 地址都能改,右上角恢复默认的四个。 -->
  <div class="settings-section relative flex flex-col app-card-gap app-card-inset text-sm">
    <div class="settings-title">
      {{ $t('testSitesSettings') }}
      <HelpTrigger
        as="span"
        v-tip="$t('testSitesTip')"
      />
      <button
        type="button"
        class="btn btn-ghost btn-circle btn-sm absolute top-[var(--app-card-space)] right-[var(--app-card-space)]"
        v-tip="$t('testSitesReset')"
        @click="resetOpen = true"
      >
        <ArrowUturnLeftIcon class="h-4 w-4" />
      </button>
    </div>
    <!-- 恢复默认会覆盖四个站点的图标、名称和网址,先确认一次 -->
    <DialogWrapper
      v-model="resetOpen"
      :title="$t('testSitesReset')"
    >
      <template #footer>
        <div class="flex justify-end gap-2">
          <button
            type="button"
            class="btn btn-sm"
            @click="resetOpen = false"
          >
            {{ $t('cancel') }}
          </button>
          <button
            type="button"
            class="btn btn-sm btn-error"
            @click="confirmReset"
          >
            {{ $t('confirm') }}
          </button>
        </div>
      </template>
      <div class="flex flex-col gap-3">
        <p class="text-sm">{{ $t('testSitesResetConfirm') }}</p>
      </div>
    </DialogWrapper>
    <div class="settings-grid">
      <div
        v-for="(site, index) in testSites"
        :key="site.id"
        class="setting-item"
      >
        <CountrySelect
          icon-only
          :model-value="site.icon"
          globes
          brands
          :fill-name="siteIconLabel(site, locale)"
          :placeholder="$t('groupIconNone')"
          @update:model-value="updateIcon(index, $event)"
        />
        <TextInput
          class="w-28 shrink-0"
          :model-value="site.name"
          :placeholder="siteIconLabel(site, locale) || $t('testSiteNamePlaceholder')"
          @update:model-value="updateName(index, $event)"
        />
        <TextInput
          class="min-w-0 flex-1"
          :class="isValidSiteUrl(site.url) ? '' : 'ring-error rounded-field ring-1'"
          :model-value="site.url"
          clearable
          :placeholder="$t('testSiteUrlPlaceholder')"
          v-tip="isValidSiteUrl(site.url) ? '' : $t('testSiteUrlInvalid')"
          @update:model-value="updateUrl(index, $event)"
        />
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import CountrySelect from '@/components/common/CountrySelect.vue'
import DialogWrapper from '@/components/common/DialogWrapper.vue'
import HelpTrigger from '@/components/common/HelpTrigger.vue'
import TextInput from '@/components/common/TextInput.vue'
import {
  isValidSiteUrl,
  resetTestSites,
  siteIconLabel,
  testSites,
  updateTestSite,
} from '@/composables/siteLatency'
import { ArrowUturnLeftIcon } from '@heroicons/vue/24/outline'
import { ref } from 'vue'
import { useI18n } from 'vue-i18n'

const { locale } = useI18n()
const resetOpen = ref(false)
const updateIcon = (index: number, value: unknown) => updateTestSite(index, { icon: String(value) })
const updateName = (index: number, value: unknown) => updateTestSite(index, { name: String(value) })
const updateUrl = (index: number, value: unknown) => updateTestSite(index, { url: String(value) })

const confirmReset = () => {
  resetTestSites()
  resetOpen.value = false
}
</script>
