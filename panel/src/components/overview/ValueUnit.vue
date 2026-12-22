<template>
  <template v-if="parts.unit">{{ parts.value }}<span class="font-normal" :class="unitClass">{{ parts.space }}{{ parts.unit }}</span></template>
  <template v-else>{{ parts.value }}</template>
</template>

<script setup lang="ts">
import { computed } from 'vue'

const props = defineProps<{
  text?: string | number | null
  unitClass?: string
}>()

const parts = computed(() => {
  const raw = props.text == null ? '' : String(props.text)
  const m = raw.match(/^([+-]?\d+(?:[,.]\d+)*)(\s*)([\p{L}%‰].*)$/u)
  return m ? { value: m[1], space: m[2], unit: m[3] } : { value: raw, space: '', unit: '' }
})
</script>
