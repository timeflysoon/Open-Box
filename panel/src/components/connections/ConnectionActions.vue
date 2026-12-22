<template>
  <div class="flex shrink-0 items-center app-inline-gap">
    <button
      type="button"
      class="btn btn-ghost btn-circle btn-xs"
      :aria-label="$t('close')"
      @click.stop="close"
    >
      <XMarkIcon class="size-4" />
    </button>
    <button
      v-if="conn.metadata.smartBlock === 'normal'"
      type="button"
      class="btn btn-ghost btn-circle btn-xs"
      :aria-label="$t('smartBlockConnection')"
      @click.stop="block"
    >
      <NoSymbolIcon class="size-4" />
    </button>
  </div>
</template>

<script setup lang="ts">
import { blockConnectionByIdAPI, disconnectByIdAPI } from '@/api'
import type { Connection } from '@/types'
import { NoSymbolIcon, XMarkIcon } from '@heroicons/vue/24/outline'

// 511 ConnectionActions:顺序固定为「关闭 → 智能阻断」,都是 ghost 圆形小按钮
const props = defineProps<{ conn: Connection }>()
const close = () => {
  disconnectByIdAPI(props.conn.id).catch(() => {})
}
const block = () => {
  blockConnectionByIdAPI(props.conn.id).catch(() => {})
}
</script>
