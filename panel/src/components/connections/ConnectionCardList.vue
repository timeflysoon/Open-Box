<template>
  <div
    v-tab-content="connectionGroupMode"
    class="@container flex min-h-0 flex-1 flex-col overflow-hidden"
  >
    <VirtualScroller
      ref="scrollerRef"
      class="min-h-0 flex-1"
      :style="virtualScrollerStyle"
      :data="connectionGroupItems"
      :size="size"
      :get-item-key="getItemKey"
      :item-spacing="itemSpacing"
    >
      <template v-slot="{ item, index }: { item: ConnectionGroupItem; index: number }">
        <div
          v-if="item.kind !== 'connection'"
          class="card connection-list-card app-card-inset grid w-full cursor-pointer grid-cols-[minmax(0,1fr)_auto] items-center gap-2 text-start"
          :class="{
            'rounded-b-none!': connectionGroupItems[index + 1]?.sectionKey === item.sectionKey,
            'rounded-t-none!': item.kind === 'subgroup',
            'connection-group-heading': item.kind === 'group',
            'card-title-divider': item.kind === 'subgroup',
            'card-group-expanded': item.expanded,
            'hover:bg-base-200': !item.expanded,
          }"
          @click="toggleWithAnchor(item, $event)"
        >
          <div class="flex min-w-0 items-center gap-2">
            <component
              :is="item.expanded ? ChevronDownIcon : ChevronRightIcon"
              aria-hidden="true"
              class="size-4 shrink-0"
            />
            <div class="flex min-w-0 flex-col items-start gap-1">
              <div class="flex max-w-full min-w-0 items-center gap-2">
                <ConnectionRoutingIcon
                  v-if="item.kind === 'subgroup' && item.mode === 'routing'"
                  :policy="item.group.key"
                />
                <button
                  type="button"
                  class="min-w-0 cursor-pointer truncate text-start text-sm"
                  :class="
                    item.kind === 'subgroup' && item.mode === 'routing'
                      ? 'font-normal'
                      : 'font-semibold'
                  "
                  :aria-expanded="item.expanded"
                  :aria-label="item.group.label || $t('connectionRoutingUnmatched')"
                  @click.stop="toggleWithAnchor(item, $event)"
                >
                  {{ item.group.label || $t('connectionRoutingUnmatched') }}
                </button>
                <ConnectionDeviceRenameButton
                  v-if="item.group.deviceIP"
                  @rename="emit('renameDevice', item.group.deviceIP)"
                />
                <ConnectionTargetRoutingButton :target="item.group.target" :port="item.group.targetPort" />
              </div>
              <span class="text-base-content/65 block max-w-full truncate text-xs">
                <template v-if="item.group.sourceIP || item.group.fakeIP">
                  {{ item.group.sourceIP || item.group.fakeIP }} ·
                </template>
                {{ ' ' + $t('connectionGroupCount', { count: item.group.connections.length }) }}
              </span>
            </div>
          </div>
          <div
            v-if="item.kind === 'group' && item.expanded"
            class="connection-group-tabs order-last col-span-2 min-w-0 overflow-x-auto text-xs"
          >
            <ConnectionSubgroupTabs
              :group-id="item.key"
              :mode="item.subgroupMode"
            />
          </div>
          <span
            class="connection-group-metrics flex shrink-0 flex-col items-end gap-1 whitespace-nowrap tabular-nums"
          >
            <span class="flex gap-2 text-xs">
              <span class="text-success flex items-center gap-1">
                <ArrowDownCircleIcon class="size-4" />
                {{ ' ' + prettyBytesHelper(item.group.downloadSpeed) + '/s ' }}
              </span>
              <span class="text-info flex items-center gap-1">
                <ArrowUpCircleIcon class="size-4" />
                {{ ' ' + prettyBytesHelper(item.group.uploadSpeed) + '/s ' }}
              </span>
            </span>
            <span class="text-base-content/65 flex gap-2 text-xs">
              <span>{{ prettyBytesHelper(item.group.download) }}</span>
              <span>{{ prettyBytesHelper(item.group.upload) }}</span>
            </span>
          </span>
        </div>
        <div
          v-else
          class="card connection-list-card overflow-hidden"
          :class="{
            'rounded-t-none!': connectionGroupItems[index - 1]?.sectionKey === item.sectionKey,
            'rounded-b-none!': connectionGroupItems[index + 1]?.sectionKey === item.sectionKey,
            'card-title-divider':
              connectionGroupItems[index - 1]?.sectionKey === item.sectionKey &&
              connectionGroupItems[index - 1]?.kind !== 'connection',
          }"
        >
          <div
            v-if="
              connectionGroupItems[index - 1]?.sectionKey === item.sectionKey &&
              connectionGroupItems[index - 1]?.kind === 'connection'
            "
            aria-hidden="true"
            class="connection-card-divider border-base-content/10 mx-[var(--app-card-space)] border-t"
          />
          <ConnectionCard
            :conn="item.connection"
            @rename-device="(ip: string) => emit('renameDevice', ip)"
          />
        </div>
      </template>
    </VirtualScroller>
  </div>
</template>

<script setup lang="ts">
import { usePaddingForViews } from '@/composables/paddingViews'
import {
  connectionGroupItems,
  toggleConnectionGroupItem,
  type ConnectionGroupItem,
} from '@/store/connectionGroups'
import { connectionGroupMode } from '@/store/connections'
import { connectionCardLines } from '@/store/settings'
import {
  ArrowDownCircleIcon,
  ArrowUpCircleIcon,
  ChevronDownIcon,
  ChevronRightIcon,
} from '@heroicons/vue/24/outline'
import { computed, ref } from 'vue'
import { prettyBytesHelper } from '@/helper/utils'
import VirtualScroller from '../common/VirtualScroller.vue'
import ConnectionCard from './ConnectionCard'
import ConnectionDeviceRenameButton from './ConnectionDeviceRenameButton.vue'
import ConnectionRoutingIcon from './ConnectionRoutingIcon.vue'
import ConnectionSubgroupTabs from './ConnectionSubgroupTabs.vue'
import ConnectionTargetRoutingButton from './ConnectionTargetRoutingButton.vue'

const emit = defineEmits<{ renameDevice: [ip: string] }>()
const scrollerRef = ref<InstanceType<typeof VirtualScroller> | null>(null)

// 511:顶部按公共安全边距 -12px(卡片外已经有一层 8px app-card-padding)
const { paddingTop } = usePaddingForViews({
  offsetTop: -12,
  offsetBottom: 0,
})
const virtualScrollerStyle = computed(() => ({
  paddingTop: `${paddingTop.value}px`,
}))

// 511:一张连接卡片高度 = 行数 * 24 - 4 + 12 * 2
const size = computed(() => connectionCardLines.value.length * 24 - 4 + 12 * 2)

const getItemKey = (index: number) => connectionGroupItems.value[index]?.key ?? index
const itemSpacing = (index: number) => {
  const items = connectionGroupItems.value
  return items[index]?.sectionKey === items[index + 1]?.sectionKey
    ? '0px'
    : 'var(--app-card-space)'
}

const toggleWithAnchor = (
  item: Exclude<ConnectionGroupItem, { kind: 'connection' }>,
  event?: MouseEvent,
) => {
  const row = (event?.currentTarget as HTMLElement | null)?.closest('[data-index]') ?? null
  const restore = scrollerRef.value?.preserveRowPosition(item.key, row)
  toggleConnectionGroupItem(item)
  restore?.()
}
// 保留 isMiddleScreen 的响应式引用,卡片内部会自己按断点切换布局
</script>
