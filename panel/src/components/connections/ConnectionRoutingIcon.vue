<template>
  <ProxyIcon
    v-if="icon"
    :icon="icon"
    :scale="scale"
    :margin="0"
    aria-hidden="true"
  />
</template>

<script setup lang="ts">
import ProxyIcon from '@/components/proxies/ProxyIcon.vue'
import { iconUrlFor } from '@/helper/iconUrl'
import { siteSetIconScales, siteSetIcons } from '@/store/openboxSiteSets'
import { computed } from 'vue'

// 511 ConnectionRoutingIcon:只画分流策略的站点集图标(圆点/文字由旁边的 AddressPair 负责)
const props = defineProps<{ policy: string }>()
const icon = computed(() => {
  const code = siteSetIcons.value.get(props.policy)
  return (code && iconUrlFor(code)) || iconUrlFor('globe:earth-meridians') || ''
})
const scale = computed(() => siteSetIconScales.value.get(props.policy) || 0)
</script>
