<template>
  <div class="flex h-full min-h-0 flex-col overflow-hidden">
    <Teleport
      defer
      to="#settings-header-actions"
    >
      <button
        v-tip="$t('factoryReset')"
        type="button"
        class="btn btn-sm btn-square text-error"
        :disabled="resetBusy"
        :aria-label="$t('factoryReset')"
        @click="resetOpen = true"
      >
        <span
          v-if="resetBusy"
          class="loading loading-spinner loading-xs"
        />
        <ExclamationTriangleIcon
          v-else
          class="h-4 w-4"
        />
      </button>
    </Teleport>
    <div
      class="min-h-0 flex-1 overflow-x-hidden overflow-y-auto"
      :style="padding"
    >
      <div class="app-page-content app-card-gap flex flex-col">
        <KernelServiceCard
          :status="status"
          :kernel-version="kernelVersion"
          :profile="profile"
          :patch-profile="patchProfile"
          @refresh="loadStatus"
        >
          <template #kernel-controls>
            <RouterKernelSwitch
              :kernel-version="kernelVersion"
              @switched="loadStatus"
            />
          </template>
        </KernelServiceCard>
        <ContainerCard
          v-if="serviceStatus?.platform === 'container'"
          :status="serviceStatus"
        />
        <RouterIdentityCard
          v-if="clientInfo"
          :info="clientInfo"
          @saved="onClientInfoSaved"
        />
        <template v-if="profile">
          <div class="card bg-base-100 border-base-300/60 overflow-hidden border">
            <DirectBypassCard
              :profile="profile"
              :patch-profile="patchProfile"
              embedded
            />
            <div class="border-base-300/60 mx-[var(--app-card-space)] border-t"></div>
            <BlockQuicCard
              :profile="profile"
              :patch-profile="patchProfile"
              embedded
            />
            <div class="border-base-300/60 mx-[var(--app-card-space)] border-t"></div>
            <BypassPortsCard
              :profile="profile"
              :patch-profile="patchProfile"
              embedded
            />
            <div class="border-base-300/60 mx-[var(--app-card-space)] border-t"></div>
            <template v-if="kernelVersion?.kernel === 'mihomo'">
              <MihomoTlsSniffPortsCard
                :profile="profile"
                :patch-profile="patchProfile"
              />
              <div class="border-base-300/60 mx-[var(--app-card-space)] border-t"></div>
            </template>
            <template v-if="serviceStatus?.platform !== 'container'">
              <Ipv6Card
                :profile="profile"
                :patch-profile="patchProfile"
                embedded
              />
              <div class="border-base-300/60 mx-[var(--app-card-space)] border-t"></div>
            </template>
            <TunOptionsCard
              :profile="profile"
              :patch-profile="patchProfile"
              embedded
            />
          </div>
          <div class="card bg-base-100 border-base-300/60 overflow-hidden border">
            <TestUrlCard
              :profile="profile"
              :patch-profile="patchProfile"
              embedded
            />
            <div class="border-base-300/60 mx-[var(--app-card-space)] border-t"></div>
            <BandwidthSettingsCard
              :profile="profile"
              :patch-profile="patchProfile"
            />
            <div class="border-base-300/60 mx-[var(--app-card-space)] border-t"></div>
            <UnlockScheduleCard
              :profile="profile"
              :patch-profile="patchProfile"
            />
            <div class="border-base-300/60 mx-[var(--app-card-space)] border-t"></div>
            <TrafficRetentionCard
              :profile="profile"
              :patch-profile="patchProfile"
              embedded
            />
            <template v-if="serviceStatus?.platform !== 'container'">
              <div class="border-base-300/60 mx-[var(--app-card-space)] border-t"></div>
              <TimezoneCard embedded />
            </template>
          </div>
          <div class="card bg-base-100 border-base-300/60 overflow-hidden border">
            <BackupCard
              :profile="profile"
              embedded
              @imported="onImported"
            />
            <div class="border-base-300/60 mx-[var(--app-card-space)] border-t"></div>
            <DiagnosticsCard embedded />
          </div>
        </template>
      </div>
    </div>
    <DialogWrapper
      v-model="resetOpen"
      :title="$t('factoryReset')"
    >
      <div class="app-card-gap flex flex-col">
        <p class="text-sm">{{ $t('factoryResetConfirm') }}</p>
        <p class="text-base-content/60 text-xs">{{ $t('factoryResetKeepHint') }}</p>
      </div>
      <template #footer>
        <div class="flex justify-end gap-2">
          <button
            type="button"
            class="btn btn-sm"
            @click="resetOpen = false"
          >
            {{ $t('cancel') }}
          </button>
          <button
            type="button"
            class="btn btn-sm btn-error"
            :disabled="resetBusy || resetCountdown > 0"
            @click="runFactoryReset"
          >
            <span
              v-if="resetBusy"
              class="loading loading-spinner loading-xs"
            />
            {{ resetCountdown > 0 ? $t('confirmIn', { seconds: resetCountdown }) : $t('confirm') }}
          </button>
        </div>
      </template>
    </DialogWrapper>
  </div>
</template>

<script setup lang="ts">
import { fetchClientAppInfo, type OpenboxClientAppInfo } from '@/api/clientApp'
import type { OpenboxKernelVersion, OpenboxProfile, OpenboxServiceStatus } from '@/api/openbox'
import { factoryReset, fetchKernelVersion, fetchProfile, saveProfile } from '@/api/openbox'
import RouterIdentityCard from '@/components/clientapp/RouterIdentityCard.vue'
import DialogWrapper from '@/components/common/DialogWrapper.vue'
import BackupCard from '@/components/kernel/BackupCard.vue'
import BandwidthSettingsCard from '@/components/kernel/BandwidthSettingsCard.vue'
import BlockQuicCard from '@/components/kernel/BlockQuicCard.vue'
import BypassPortsCard from '@/components/kernel/BypassPortsCard.vue'
import ContainerCard from '@/components/kernel/ContainerCard.vue'
import DiagnosticsCard from '@/components/kernel/DiagnosticsCard.vue'
import DirectBypassCard from '@/components/kernel/DirectBypassCard.vue'
import KernelServiceCard from '@/components/kernel/KernelServiceCard.vue'
import MihomoTlsSniffPortsCard from '@/components/kernel/MihomoTlsSniffPortsCard.vue'
import RouterKernelSwitch from '@/components/kernel/RouterKernelSwitch.vue'
import TimezoneCard from '@/components/kernel/TimezoneCard.vue'
import TrafficRetentionCard from '@/components/kernel/TrafficRetentionCard.vue'
import TunOptionsCard from '@/components/kernel/TunOptionsCard.vue'
import UnlockScheduleCard from '@/components/kernel/UnlockScheduleCard.vue'
import Ipv6Card from '@/components/routing/Ipv6Card.vue'
import TestUrlCard from '@/components/routing/TestUrlCard.vue'
import { refreshServiceStatus, serviceStatus } from '@/composables/kernelService'
import { usePaddingForViews } from '@/composables/paddingViews'
import { showNotification } from '@/helper/notification'
import { ExclamationTriangleIcon } from '@heroicons/vue/24/outline'
import { onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'

const { padding } = usePaddingForViews({ offsetTop: 0, offsetBottom: 0 })
const { t } = useI18n()
const status = ref<OpenboxServiceStatus | null>(null)
const kernelVersion = ref<OpenboxKernelVersion | null>(null)
const profile = ref<OpenboxProfile | null>(null)
const clientInfo = ref<OpenboxClientAppInfo | null>(null)
let clientInfoSeq = 0

const loadStatus = async () => {
  const statusRequest = refreshServiceStatus().then((fetchedStatus) => {
    status.value = fetchedStatus ?? null
  })
  const versionRequest = fetchKernelVersion().then((fetchedVersion) => {
    kernelVersion.value = fetchedVersion
  })
  const results = await Promise.allSettled([statusRequest, versionRequest])
  const error = results.find(
    (result): result is PromiseRejectedResult => result.status === 'rejected',
  )?.reason
  if (error) {
    showNotification({
      content: 'kernelLoadFailed',
      params: { message: error instanceof Error ? error.message : String(error) },
      type: 'alert-error',
    })
  }
}
const loadProfile = async () => {
  try {
    profile.value = await fetchProfile()
  } catch (error) {
    showNotification({
      content: 'routingLoadFailed',
      params: { message: error instanceof Error ? error.message : String(error) },
      type: 'alert-error',
    })
  }
}
const onClientInfoSaved = (saved: OpenboxProfile) => {
  profile.value = saved
}
const loadClientInfo = async () => {
  const seq = ++clientInfoSeq
  try {
    const info = await fetchClientAppInfo()
    if (seq === clientInfoSeq) clientInfo.value = info
  } catch (error) {
    if (seq === clientInfoSeq) {
      showNotification({
        content: 'shareCodeInfoFailed',
        params: { message: error instanceof Error ? error.message : String(error) },
        key: 'client-app-info-error',
        type: 'alert-error',
      })
    }
  }
}
const patchProfile = async (patch: Record<string, unknown>): Promise<OpenboxProfile> => {
  const updated = await saveProfile(patch)
  profile.value = updated
  return updated
}
const onImported = () => Promise.all([loadStatus(), loadProfile()])

const RESET_COUNTDOWN_SECONDS = 10
const resetOpen = ref(false)
const resetBusy = ref(false)
const resetCountdown = ref(0)
let resetTimer: ReturnType<typeof setInterval> | undefined
const stopResetTimer = () => {
  if (resetTimer) clearInterval(resetTimer)
  resetTimer = undefined
}
watch(resetOpen, (isOpen) => {
  stopResetTimer()
  if (!isOpen) {
    resetCountdown.value = 0
    return
  }
  resetCountdown.value = RESET_COUNTDOWN_SECONDS
  resetTimer = setInterval(() => {
    resetCountdown.value -= 1
    if (resetCountdown.value <= 0) stopResetTimer()
  }, 1000)
})
onBeforeUnmount(stopResetTimer)
const runFactoryReset = async () => {
  if (resetBusy.value || resetCountdown.value > 0) return
  resetBusy.value = true
  try {
    const res = await factoryReset()
    if (!res.ok || res.dataCleared === false) throw new Error(t('factoryResetUnconfirmed'))
    if (!res.kernelStopped || res.autostartDisabled === false) {
      throw Object.assign(new Error(t('factoryResetKernelUnconfirmed')), { code: 'factory_reset_partial' })
    }
    showNotification({ content: 'factoryResetDone', type: 'alert-success' })
    window.setTimeout(() => window.location.reload(), 1200)
  } catch (error) {
    const partial = (error as { code?: string } | null)?.code === 'factory_reset_partial'
    showNotification({
      content: partial ? 'factoryResetPartial' : 'factoryResetFailed',
      params: { message: error instanceof Error ? error.message : String(error) },
      type: 'alert-error',
    })
  } finally {
    resetBusy.value = false
  }
}
onMounted(async () => {
  await Promise.all([loadStatus(), loadProfile(), loadClientInfo()])
})
</script>

<style>
#app-content .router-platform-tiles > :not(.platform-tile-current) {
  background-color: color-mix(
    in oklab,
    var(--color-base-content) 7%,
    var(--color-base-100)
  ) !important;
}
#app-content .platform-tile-current {
  border-color: color-mix(in oklab, var(--color-base-content) 35%, transparent);
  background-color: var(--color-base-100) !important;
}
</style>
