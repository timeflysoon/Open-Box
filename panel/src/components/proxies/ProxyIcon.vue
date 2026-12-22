<template>
  <span
    class="inline-flex shrink-0 items-center justify-center overflow-hidden"
    :style="boxStyle"
  >
    <div
      v-if="hasDom"
      :class="[
        'flex shrink-0 items-center justify-center [&>svg]:block [&>svg]:h-full [&>svg]:w-full',
        domFillClass,
      ]"
      :style="glyphStyle"
      v-html="sanitized"
    />
    <img
      v-else
      class="block max-w-none shrink-0 object-contain"
      :style="glyphStyle"
      :src="icon"
    >
  </span>
</template>

<script setup lang="ts">
import { isCustomIcon } from '@/api/icons'
import { iconScaleFactor } from '@/helper/iconScale'
import { findCustomIcon } from '@/store/customIcons'
import DOMPurify from 'dompurify'
import { computed } from 'vue'

const props = withDefaults(
  defineProps<{
    icon: string
    fill?: string
    size?: number
    margin?: number
    scale?: number
  }>(),
  { size: 16, margin: 4, scale: 0 },
)

const boxStyle = computed(() => ({
  width: `${props.size}px`,
  height: `${props.size}px`,
  marginRight: `${props.margin}px`,
}))
const glyphStyle = computed(() => {
  const factor = iconScaleFactor(props.scale)
  return {
    width: `${props.size}px`,
    height: `${props.size}px`,
    transform: factor === 1 ? undefined : `scale(${factor})`,
    transformOrigin: 'center',
  }
})

const INLINE_PREFIX = 'data:image/svg+xml,'
const isInline = computed(() => props.icon.startsWith(INLINE_PREFIX))

const decodeSvgDataUrl = (url: string): string => {
  const value = String(url || '').trim()
  try {
    const marker = ';base64,'
    const base64At = value.indexOf(marker)
    if (base64At >= 0 && value.slice(0, base64At).startsWith('data:image/svg+xml')) {
      const binary = atob(value.slice(base64At + marker.length))
      const bytes = Uint8Array.from(binary, (c) => c.charCodeAt(0))
      return new TextDecoder().decode(bytes)
    }
    const comma = value.indexOf(',')
    if (value.startsWith('data:image/svg+xml') && comma >= 0) {
      return decodeURIComponent(value.slice(comma + 1))
    }
  } catch {
    return ''
  }
  return ''
}
const customSvg = computed(() => {
  if (isInline.value) return ''
  const url = isCustomIcon(props.icon) ? findCustomIcon(props.icon)?.dataUrl || '' : props.icon
  const svg = decodeSvgDataUrl(url).trim()
  return /^<svg[\s>]/i.test(svg) && /\bcurrentColor\b/i.test(svg) ? svg : ''
})
const hasDom = computed(() => isInline.value || Boolean(customSvg.value))
const domFillClass = computed(() => (customSvg.value ? props.fill || 'text-base-content/80' : props.fill || 'fill-primary'))
const sanitized = computed(() => {
  const raw = isInline.value ? props.icon.replace(INLINE_PREFIX, '') : customSvg.value
  return raw ? DOMPurify.sanitize(raw, { USE_PROFILES: { svg: true, svgFilters: true } }) : ''
})
</script>
