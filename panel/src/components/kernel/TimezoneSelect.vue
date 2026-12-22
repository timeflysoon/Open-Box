<template>
  <div class="w-full">
    <div
      ref="triggerRef"
      role="button"
      tabindex="0"
      class="input input-sm hover:border-base-content/30 flex w-full cursor-pointer items-center gap-1.5 font-mono text-xs"
      @click="onToggle"
      @keydown.enter.prevent="onToggle"
    >
      <span
        class="min-w-0 flex-1 truncate text-left"
        :class="{ 'text-base-content/40': !modelValue }"
      >{{ modelValue || placeholder }}</span>
      <span
        v-if="modelValue"
        class="text-base-content/50 shrink-0"
      >{{ offsetText(modelValue) }}</span>
      <ChevronDownIcon class="text-base-content/40 h-3.5 w-3.5 shrink-0" />
    </div>
    <Teleport to="#app-content">
      <div
        v-if="open"
        ref="panelRef"
        class="app-popover border-base-content/10 z-[1000] flex flex-col rounded-lg border p-2 shadow-lg"
        :style="style"
      >
        <TextInput
          v-model="keyword"
          :placeholder="$t('timezoneSearch')"
          clearable
        />
        <ul class="mt-1 min-h-0 flex-1 overflow-y-auto">
          <li
            v-for="item in filtered"
            :key="item.zone"
          >
            <button
              type="button"
              class="hover:bg-base-200 flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left"
              :class="{ 'bg-base-200': item.zone === modelValue }"
              :data-active="item.zone === modelValue"
              @click="choose(item.zone)"
            >
              <span class="min-w-0 flex-1 truncate font-mono text-xs">{{ item.zone }}</span>
              <span class="text-base-content/60 hidden max-w-[45%] truncate text-xs sm:block">{{ item.name }}</span>
              <span class="text-base-content/50 shrink-0 font-mono text-xs">{{ item.offset }}</span>
            </button>
          </li>
          <li
            v-if="!filtered.length"
            class="text-base-content/50 px-2 py-3 text-center text-xs"
          >
            {{ $t('timezoneNoMatch') }}
          </li>
        </ul>
      </div>
    </Teleport>
  </div>
</template>

<script setup lang="ts">
import TextInput from '@/components/common/TextInput.vue'
import { useAnchoredDropdown } from '@/composables/anchoredDropdown'
import { ChevronDownIcon } from '@heroicons/vue/24/outline'
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'

const props = defineProps<{
  modelValue: string
  zones: string[]
  countries?: Record<string, string>
  placeholder?: string
}>()
const emit = defineEmits<{ 'update:modelValue': [string] }>()

const { locale } = useI18n()
const keyword = ref('')
const { open, triggerRef, panelRef, style, toggle, close, focusAndReveal } = useAnchoredDropdown({
  minWidth: 320,
})

const timeZoneName = (
  zone: string,
  options: Intl.DateTimeFormatOptions,
  loc: string,
): string => {
  try {
    return new Intl.DateTimeFormat(loc, { timeZone: zone, ...options })
      .formatToParts(new Date())
      .find((part) => part.type === 'timeZoneName')?.value || ''
  } catch {
    return ''
  }
}
const offsetText = (zone: string) =>
  `UTC${timeZoneName(zone, { timeZoneName: 'longOffset' }, 'en-US').replace(/^GMT/, '') || '+00:00'}`

const regionDisplayNames = (loc: string): Intl.DisplayNames | null => {
  try {
    return new Intl.DisplayNames([loc], { type: 'region' })
  } catch {
    return null
  }
}

const allItems = computed(() => {
  const regionNames = regionDisplayNames(locale.value)
  return props.zones.map((zone) => {
    let country = ''
    const code = props.countries?.[zone]
    if (code && regionNames) {
      try {
        country = regionNames.of(code) || ''
      } catch {
        country = ''
      }
    }
    return {
      zone,
      offset: offsetText(zone),
      name: timeZoneName(zone, { timeZoneName: 'longGeneric' }, locale.value),
      country,
    }
  })
})

const filtered = computed(() => {
  const q = keyword.value.trim().toLowerCase()
  if (!q) return allItems.value
  return allItems.value.filter((item) =>
    [item.zone.replace(/_/g, ' '), item.name, item.offset, item.country]
      .some((value) => value.toLowerCase().includes(q)),
  )
})

const onToggle = () => {
  toggle()
  if (open.value) focusAndReveal()
}

const choose = (zone: string) => {
  keyword.value = ''
  close()
  if (zone !== props.modelValue) emit('update:modelValue', zone)
}
</script>
