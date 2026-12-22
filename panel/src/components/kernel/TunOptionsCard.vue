<template>
  <div :class="embedded ? 'bg-transparent' : 'card bg-base-100 border-base-300/60 border'">
    <div class="card-body gap-3 p-4">
      <div class="flex flex-col gap-1">
        <h2 class="text-base font-semibold">{{ $t('tunOptionsTitle') }}</h2>
        <p class="text-base-content/60 text-xs">{{ $t('tunOptionsDescription') }}</p>
      </div>

      <div class="flex flex-wrap items-center gap-3">
        <button
          type="button"
          class="btn btn-sm"
          @click="advancedOpen = true"
        >
          <AdjustmentsHorizontalIcon class="h-4 w-4" />
          {{ $t('tunAdvancedButton') }}
        </button>
      </div>

      <!-- 点「高级设置」弹出窗口:这几项一般不用改 -->
      <DialogWrapper
        v-model="advancedOpen"
        :title="$t('tunAdvancedButton')"
        box-class="w-full max-w-2xl"
      >
        <div class="app-card-gap flex flex-col text-sm">
          <div class="flex flex-wrap items-center gap-2">
            <span class="w-28 shrink-0 text-sm">{{ $t('tunStackLabel') }}</span>
            <select
              class="select select-sm w-36 pe-8 truncate"
              :value="stack"
              :disabled="saving"
              @change="onStack"
            >
              <option
                v-for="s in STACKS"
                :key="s"
                :value="s"
              >
                {{ s }}
              </option>
            </select>
            <p class="text-base-content/60 basis-full text-xs">{{ $t('tunStackNote') }}</p>
          </div>
          <div class="flex flex-wrap items-center gap-2">
            <span class="w-28 shrink-0 text-sm">{{ $t('tunMtuLabel') }}</span>
            <input
              type="number"
              class="input input-sm w-28"
              :value="mtu"
              min="0"
              max="65535"
              placeholder="0"
              :disabled="saving"
              @change="saveNumber('mtu', $event)"
            />
            <p class="text-base-content/60 basis-full text-xs">{{ $t('tunMtuNote') }}</p>
          </div>
          <div class="flex flex-wrap items-center gap-2">
            <span class="w-28 shrink-0 text-sm">{{ $t('tunMssLabel') }}</span>
            <input
              type="number"
              class="input input-sm w-28"
              :value="tcpMss"
              min="0"
              max="65495"
              placeholder="0"
              :disabled="saving"
              @change="saveNumber('tcpMss', $event)"
            />
            <p class="text-base-content/60 basis-full text-xs">{{ $t('tunMssNote') }}</p>
          </div>
        </div>
      </DialogWrapper>
    </div>
  </div>
</template>

<script setup lang="ts">
// TUN 参数(对齐上游 v0.1.500):协议栈 / MTU / TCP MSS,0 = 内核默认 / 不钳制。
// 后端把 tun 按字段合并,只发改动的那一项;范围以服务端校验为准。
import type { OpenboxProfile } from '@/api/openbox'
import DialogWrapper from '@/components/common/DialogWrapper.vue'
import { showNotification } from '@/helper/notification'
import { AdjustmentsHorizontalIcon } from '@heroicons/vue/24/outline'
import { computed, ref } from 'vue'

const props = defineProps<{
  profile: OpenboxProfile
  patchProfile: (patch: Record<string, unknown>) => Promise<OpenboxProfile>
  embedded?: boolean
}>()

const STACKS = ['mixed', 'gvisor', 'system']

const saving = ref(false)
// 底层参数默认折起来
const advancedOpen = ref(false)

const stack = computed(() => props.profile.tun?.stack ?? 'mixed')
const mtu = computed(() => props.profile.tun?.mtu ?? 0)
const tcpMss = computed(() => props.profile.tun?.tcpMss ?? 0)

const save = async (patch: Record<string, unknown>) => {
  saving.value = true
  try {
    await props.patchProfile({ tun: patch })
    showNotification({ content: 'routingPolicySaved', type: 'alert-success' })
  } catch (err) {
    showNotification({ content: 'routingSaveFailed', params: { message: err instanceof Error ? err.message : String(err) }, type: 'alert-error' })
  } finally {
    saving.value = false
  }
}

const onStack = (event: Event) => save({ stack: (event.target as HTMLSelectElement).value })

const saveNumber = (key: 'mtu' | 'tcpMss', event: Event) => {
  const input = event.target as HTMLInputElement
  const parsed = Number.parseInt(input.value, 10)
  const value = Number.isFinite(parsed) && parsed > 0 ? parsed : 0
  input.value = String(value)
  return save({ [key]: value })
}
</script>
