<template>
  <div class="flex flex-col items-center gap-3 py-14 text-center">
    <component
      :is="icon"
      v-if="icon"
      class="text-base-content/30 h-10 w-10"
    />
    <p class="text-base-content/60 text-sm">
      <slot>{{ text }}</slot>
    </p>
    <button
      v-if="action"
      type="button"
      class="btn btn-primary btn-sm"
      @click="emit('action')"
    >
      <ArrowRightIcon class="h-4 w-4" />
      {{ action }}
    </button>
  </div>
</template>

<script setup lang="ts">
import { ArrowRightIcon } from '@heroicons/vue/24/outline'
import type { Component } from 'vue'

defineProps<{ icon?: Component; text?: string; action?: string }>()
const emit = defineEmits<{ action: [] }>()
</script>
