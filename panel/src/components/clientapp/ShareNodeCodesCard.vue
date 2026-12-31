<template>
  <!-- 节点分流(客户端):共享网络每台服务器一个码,点二维码在弹窗里看 -->
  <div class="relative bg-transparent">
    <div class="card-body gap-3 p-4">
      <div class="flex flex-col gap-1">
        <div class="flex items-center gap-2">
          <h2 class="text-base font-semibold">{{ $t('shareAppCodesTitle') }}</h2>
        </div>
        <p class="text-base-content/60 text-xs leading-relaxed">
          {{ $t('shareAppCodesDescription') }}
        </p>
      </div>

      <p
        v-if="!rows.length"
        class="text-base-content/50 text-xs"
      >
        {{ $t(servers.length ? 'shareAppCodesNoneShared' : 'shareAppCodesEmpty') }}
      </p>
      <div
        v-else
        class="divide-base-content/10 divide-y"
      >
        <div
          v-for="r in rows"
          :key="r.server.id"
          class="flex items-center gap-2 py-2 first:pt-0 last:pb-0"
        >
          <ShareIcon class="text-base-content/50 h-4 w-4 shrink-0" />
          <div class="flex min-w-0 flex-1 flex-wrap items-center gap-x-3 gap-y-0.5 text-sm">
            <span class="truncate">{{ r.server.name }}</span>
            <StatusBadge
              v-if="r.server.enabled === false"
              :on="false"
              on-text=""
              :off-text="$t('groupDisabledBadge')"
            />
            <span class="text-base-content/50 text-xs">
              {{ serverProtocolLabel(r.server.protocol) }} · {{ $t('serverPortLabel') }}
              {{ r.server.port }}
            </span>
          </div>
          <i18n-t
            v-if="r.pairCode"
            v-tip="$t('pairCodeTip')"
            keypath="pairCodeDisplay"
            tag="span"
            class="badge badge-sm badge-ghost shrink-0 gap-0 whitespace-nowrap"
          >
            <template #code>
              <span class="font-mono tracking-widest">{{ r.pairCode }}</span>
            </template>
          </i18n-t>
          <button
            type="button"
            class="btn btn-ghost btn-square btn-xs"
            :disabled="!r.code"
            :aria-label="$t('shareCodeButton')"
            v-tip="$t('shareCodeButton')"
            @click="openQr(r)"
          >
            <QrCodeIcon class="h-4 w-4" />
          </button>
          <button
            type="button"
            class="btn btn-ghost btn-square btn-xs"
            :disabled="!r.code"
            :aria-label="$t('copyLink')"
            v-tip="$t('copyLink')"
            @click="copy(r.code)"
          >
            <ClipboardDocumentIcon class="h-4 w-4" />
          </button>
        </div>
      </div>

      <ShareCodeDialog
        v-model="showQr"
        mode="app"
        :server="current?.server ?? null"
        :seal="currentSeal"
        :rotating="!!current && rotatingId === current.server.id"
        :info="info"
        @rotate="current && rotate(current.server)"
      />
      <PairedClientsSection mode="share" :devices="devices" :loading="devicesLoading" :busy-id="deviceBusyId" :delete-confirm-key="'pairedClientRemoveShareConfirm'" @rename="renameDevice" @delete="removeDevice" />
    </div>
  </div>
</template>

<script setup lang="ts">
import {
  deleteShareDevice,
  fetchShareCodeSealsByServerIds,
  fetchShareDevices,
  renameShareDevice,
  rotateShareCode,
  type OpenboxClientAppInfo,
  type OpenboxPairedClient,
  type OpenboxShareCodeSeal,
} from '@/api/clientApp'
import { type OpenboxServer } from '@/api/openbox'
import PairedClientsSection from '@/components/clientapp/PairedClientsSection.vue'
import StatusBadge from '@/components/common/StatusBadge.vue'
import ShareCodeDialog from '@/components/share/ShareCodeDialog.vue'
import { buildShareAppCode, panelPublicBase, pickLanAddress } from '@/helper/clientAppCode'
import { copyText } from '@/helper/clipboard'
import { showNotification } from '@/helper/notification'
import { canShareLink, serverProtocolLabel } from '@/helper/shareLink'
import { ClipboardDocumentIcon, QrCodeIcon, ShareIcon } from '@heroicons/vue/24/outline'
import { computed, ref, watch } from 'vue'

const props = defineProps<{ info: OpenboxClientAppInfo; servers: OpenboxServer[] }>()
// 换过配对码的服务器交回页面整条替换(对齐上游 ShareAppCodesCard 的 server-updated)
const emit = defineEmits<{ (e: 'server-updated', server: OpenboxServer): void }>()

type Row = { server: OpenboxServer; code: string; pairCode: string }

const showQr = ref(false)
const currentId = ref('')
const seals = ref<Record<string, OpenboxShareCodeSeal>>({})
const rotatingId = ref('')
const errorMessage = (error: unknown) => (error instanceof Error ? error.message : String(error))

const lan = computed(() => pickLanAddress(props.info.lanAddresses, props.info.panelPort))
const publicBase = computed(() => panelPublicBase())
const router = computed(() => ({
  routerId: props.info.routerId,
  routerName: props.info.routerName,
  lan: lan.value,
  panelPort: props.info.panelPort,
  publicBase: publicBase.value,
}))

const sharedServers = computed(() => props.servers.filter((s) => s.shareToClient !== false))
const rows = computed<Row[]>(() =>
  sharedServers.value.map((server) => {
    const seal = seals.value[server.id]
    return {
      server,
      pairCode: seal?.pairCode ?? '',
      code: seal ? buildShareAppCode(router.value, server, seal) : '',
    }
  }),
)
const current = computed(() => rows.value.find((r) => r.server.id === currentId.value) ?? null)
const currentSeal = computed(() =>
  current.value ? (seals.value[current.value.server.id] ?? null) : null,
)

let sealSeq = 0
const loadSeals = async () => {
  const mine = ++sealSeq
  const ids = sharedServers.value.filter((s) => canShareLink(s)).map((s) => s.id)
  if (!ids.length) {
    seals.value = {}
    return
  }
  try {
    const result = await fetchShareCodeSealsByServerIds(ids)
    if (mine === sealSeq) seals.value = result
  } catch (error) {
    if (mine === sealSeq) {
      showNotification({
        content: 'pairCodeLoadFailed',
        params: { message: errorMessage(error) },
        type: 'alert-error',
      })
    }
  }
}
watch(() => props.servers, loadSeals, { deep: true, immediate: true })

// 更换这台服务器的配对码:密码一起换并立即应用。换完拿回来的服务器整条替换列表里的那条
const rotate = async (server: OpenboxServer) => {
  if (rotatingId.value) return
  rotatingId.value = server.id
  try {
    const r = await rotateShareCode(server.id)
    emit('server-updated', r.server)
    showNotification(
      r.applied === 'failed'
        ? {
            content: 'pairCodeApplyFailed',
            params: { code: r.pairCode, message: r.message ?? '' },
            type: 'alert-error',
          }
        : {
            content: r.applied === 'restarted' ? 'pairCodeRotatedApplied' : 'pairCodeRotated',
            params: { code: r.pairCode },
            type: 'alert-success',
          },
    )
  } catch (error) {
    showNotification({
      content: 'pairCodeRotateFailed',
      params: { message: errorMessage(error) },
      type: 'alert-error',
    })
  } finally {
    rotatingId.value = ''
  }
}

const copy = async (text: string) => {
  if (!text) return
  const ok = await copyText(text)
  showNotification(
    ok
      ? { content: 'copySuccess', type: 'alert-success' }
      : { content: 'copyFailed', type: 'alert-error' },
  )
}

const openQr = (row: Row) => {
  currentId.value = row.server.id
  showQr.value = true
}

const devices = ref<OpenboxPairedClient[]>([])
const devicesLoading = ref(true)
const deviceBusyId = ref('')
const loadDevices = async () => {
  devicesLoading.value = true
  try {
    devices.value = await fetchShareDevices()
  } catch (error) {
    showNotification({ content: 'pairedClientsLoadFailed', params: { message: errorMessage(error) }, type: 'alert-error' })
  } finally {
    devicesLoading.value = false
  }
}
const renameDevice = async (device: OpenboxPairedClient, name: string) => {
  if (deviceBusyId.value) return
  deviceBusyId.value = device.id
  try {
    const r = await renameShareDevice(device.id, name)
    devices.value = devices.value.map((d) => (d.id === device.id ? r.device : d))
    showNotification({ content: 'pairedClientRenamed', type: 'alert-success' })
  } catch (error) {
    showNotification({ content: 'pairedClientRenameFailed', params: { message: errorMessage(error) }, type: 'alert-error' })
  } finally {
    deviceBusyId.value = ''
  }
}
const removeDevice = async (device: OpenboxPairedClient) => {
  if (deviceBusyId.value) return
  deviceBusyId.value = device.id
  try {
    await deleteShareDevice(device.id)
    devices.value = devices.value.filter((d) => d.id !== device.id)
    showNotification({ content: 'pairedClientRemoved', type: 'alert-success' })
  } catch (error) {
    showNotification({ content: 'pairedClientRemoveFailed', params: { message: errorMessage(error) }, type: 'alert-error' })
  } finally {
    deviceBusyId.value = ''
  }
}
loadDevices()
</script>
