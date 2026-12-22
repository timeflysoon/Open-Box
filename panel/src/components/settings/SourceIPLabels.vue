<template>
  <div class="flex items-center gap-2">
    {{ $t('sourceIPLabels') }}
    <template v-if="sourceIPLabelList.length"> ({{ sourceIPLabelList.length }}) </template>
    <button
      v-if="sourceIPLabelList.length"
      type="button"
      class="app-compact-action btn btn-ghost btn-circle btn-xs"
      :aria-label="$t('sourceIPLabels')"
      :aria-expanded="dialogVisible"
      @click="dialogVisible = !dialogVisible"
    >
      <ChevronUpIcon
        v-if="dialogVisible"
        class="h-4 w-4"
      />
      <ChevronDownIcon
        v-else
        class="h-4 w-4"
      />
    </button>
  </div>
  <div
    class="transparent-collapse collapse rounded-none shadow-none"
    :class="dialogVisible ? 'collapse-open' : ''"
  >
    <div class="collapse-content p-0">
      <div class="flex flex-col gap-2">
        <Draggable
          v-if="dialogVisible"
          class="flex flex-1 flex-col gap-2"
          v-model="sourceIPLabelList"
          group="list"
          :animation="150"
          :handle="'.drag-handle'"
          :item-key="'uuid'"
          @start="disableSwipe = true"
          @end="disableSwipe = false"
        >
          <template #item="{ element: sourceIP }">
            <SourceIPInput
              :model-value="sourceIP"
              @update:model-value="handlerLabelUpdate"
            >
              <template #prefix>
                <ChevronUpDownIcon class="drag-handle h-4 w-4 shrink-0 cursor-grab" />
              </template>
              <template #default>
                <button
                  class="btn btn-circle btn-ghost btn-sm hover:text-error"
                  @click="() => handlerLabelRemove(sourceIP.id)"
                >
                  <TrashIcon class="h-4 w-4" />
                </button>
              </template>
            </SourceIPInput>
          </template>
        </Draggable>
      </div>
    </div>
  </div>
  <SourceIPInput
    v-model="newLabelForIP"
    @keydown.enter="handlerLabelAdd"
  >
    <template #prefix>
      <TagIcon class="h-4 w-4 shrink-0" />
    </template>
    <template #default>
      <button
        class="btn btn-circle btn-sm"
        @click="handlerLabelAdd"
      >
        <PlusIcon class="h-4 w-4" />
      </button>
    </template>
  </SourceIPInput>
</template>

<script setup lang="ts">
import { confirm } from '@/composables/confirm'
import { disableSwipe } from '@/composables/swipe'
import { sourceIPLabelList } from '@/store/settings'
import type { SourceIPLabel } from '@/types'
import {
  ChevronDownIcon,
  ChevronUpDownIcon,
  ChevronUpIcon,
  PlusIcon,
  TagIcon,
  TrashIcon,
} from '@heroicons/vue/24/outline'
import { useSessionStorage } from '@vueuse/core'
import { v4 as uuid } from 'uuid'
import { ref } from 'vue'
import { useI18n } from 'vue-i18n'
import Draggable from 'vuedraggable'
import SourceIPInput from './SourceIPInput.vue'

const { t } = useI18n()
const dialogVisible = useSessionStorage('cache/sourceip-label-dialog-visible', false)
const newLabelForIP = ref<Omit<SourceIPLabel, 'id'>>({
  key: '',
  label: '',
})

const handlerLabelAdd = () => {
  if (!newLabelForIP.value.key || !newLabelForIP.value.label) {
    return
  }

  dialogVisible.value = true
  sourceIPLabelList.value.push({
    ...newLabelForIP.value,
    id: uuid(),
  })

  newLabelForIP.value = {
    key: '',
    label: '',
  }
}

const hasContent = (value?: string) => Boolean(value && value.trim())

const handlerLabelRemove = async (id: string) => {
  const item = sourceIPLabelList.value.find((item) => item.id === id)
  if (!item) return
  const ok = await confirm({
    message: t('removeItemConfirm'),
    required: hasContent(item.key) || hasContent(item.label),
  })
  if (!ok) return
  const index = sourceIPLabelList.value.findIndex((item) => item.id === id)
  if (index >= 0) sourceIPLabelList.value.splice(index, 1)
}

const handlerLabelUpdate = (sourceIP: Partial<SourceIPLabel>) => {
  const index = sourceIPLabelList.value.findIndex((item) => item.id === sourceIP.id)

  sourceIPLabelList.value[index] = {
    ...sourceIPLabelList.value[index],
    ...sourceIP,
  }
}
</script>
