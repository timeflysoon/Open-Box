<template>
  <component
    :is="as"
    :type="as === 'button' ? 'button' : undefined"
    class="app-compact-action btn btn-ghost btn-circle btn-xs shrink-0"
    :class="as === 'span' && 'cursor-help'"
  >
    <InformationCircleIcon aria-hidden="true" />
  </component>
</template>

<script setup lang="ts">
import { InformationCircleIcon } from '@heroicons/vue/24/outline'

// 说明按钮(圆圈 i):点开说明弹窗。点击事件直接落在根元素上(@click 会透传),
// 弹窗关闭后调用方可以把焦点还给它。
withDefaults(defineProps<{ as?: 'button' | 'span' }>(), { as: 'button' })
</script>
