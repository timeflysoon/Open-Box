<script setup lang="ts">
import { anchorScroll } from '@/helper/cardScrollAnchor'
import { ref } from 'vue'

const props = withDefaults(defineProps<{
  title: string
  titleMeta?: string
  showDivider?: boolean
  collapsed?: boolean
  toggleable?: boolean
  flushBottom?: boolean
}>(), {
  showDivider: false,
  collapsed: false,
  toggleable: true,
  flushBottom: false,
})

const emit = defineEmits<{ toggle: [] }>()
const sectionRef = ref<HTMLElement>()
const toggle = () => {
  if (!props.toggleable) return
  const release = anchorScroll(sectionRef.value ?? null, { durationMs: 180 })
  emit('toggle')
  release?.()
}
</script>

<template>
  <section
    ref="sectionRef"
    class="flex flex-col"
    :class="flushBottom ? 'pb-0' : 'pb-[var(--app-card-space)]'"
  >
    <div
      v-if="showDivider"
      class="border-base-300/55 mb-[var(--app-card-space)] border-t"
    />
    <div
      class="w-full overflow-hidden"
      :class="toggleable ? 'cursor-pointer select-none' : ''"
      :style="toggleable ? { cursor: 'pointer' } : undefined"
      :data-toggleable="toggleable"
      @click.stop="toggle"
    >
      <div class="flex w-full items-center justify-between gap-2 text-left">
        <div class="flex min-w-0 flex-1 items-center gap-2">
          <div
            v-if="$slots.handle"
            class="shrink-0"
            @click.stop
          >
            <slot name="handle" />
          </div>
          <p
            class="text-base-content min-w-0 flex-1 text-left text-base font-medium"
            :class="toggleable ? 'cursor-pointer' : ''"
            :style="toggleable ? { cursor: 'pointer' } : undefined"
          >
            {{ title }}
            <span
              v-if="titleMeta"
              class="text-base-content/60 ml-1 text-sm font-normal"
            >
              {{ titleMeta }}
            </span>
          </p>
        </div>
        <div class="shrink-0">
          <slot name="action" />
        </div>
      </div>
      <div v-if="toggleable && collapsed">
        <slot name="collapsed" />
      </div>
    </div>
    <div v-if="!toggleable || !collapsed">
      <slot />
    </div>
  </section>
</template>
