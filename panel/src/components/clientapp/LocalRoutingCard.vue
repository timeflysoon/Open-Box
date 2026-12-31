<template>
  <!-- 本地分流(客户端):一行 = 设备图标 + 名称 + 最后同步 + 开关 / 二维码 / 复制链接 / 导出文件 -->
  <div class="card bg-base-100 border-base-300/60 relative border">
    <div class="card-body gap-3 p-4">
      <div class="flex flex-col gap-1">
        <div class="flex items-center gap-2">
          <h2 class="text-base font-semibold">{{ $t('clientConfigTitle') }}</h2>
        </div>
        <p class="text-base-content/60 text-xs leading-relaxed">
          {{ $t('clientConfigDescription') }}
        </p>
      </div>

      <div
        v-if="loading"
        class="flex justify-center py-4"
      >
        <span class="loading loading-spinner loading-md" />
      </div>
      <div
        v-else-if="issue"
        class="flex items-center gap-2"
      >
        <DevicePhoneMobileIcon class="text-base-content/50 h-4 w-4 shrink-0" />
        <div class="flex min-w-0 flex-1 flex-wrap items-center gap-x-3 gap-y-0.5 text-sm">
          <span class="truncate">{{ name }}</span>
          <StatusBadge
            v-if="issue.enabled === false"
            :on="false"
            on-text=""
            :off-text="$t('groupDisabledBadge')"
          />
          <span class="text-base-content/50 text-xs">
            {{
              lastSync
                ? $t('clientConfigLastSync', { time: lastSync })
                : $t('clientConfigNeverSynced')
            }}
          </span>
        </div>
        <i18n-t
          v-if="issue.pairCode"
          v-tip.contain="$t('pairCodeTip')"
          keypath="pairCodeDisplay"
          tag="span"
          class="badge badge-sm badge-ghost shrink-0 gap-0 whitespace-nowrap"
        >
          <template #code>
            <span class="font-mono tracking-widest">{{ issue.pairCode }}</span>
          </template>
        </i18n-t>
        <button
          type="button"
          class="btn btn-ghost btn-square btn-xs"
          :class="issue.enabled !== false ? 'text-success' : 'text-base-content/40'"
          :disabled="!issue || toggling"
          :aria-label="$t(issue.enabled !== false ? 'clientConfigPowerOff' : 'clientConfigPowerOn')"
          v-tip.contain="
            $t(issue.enabled !== false ? 'clientConfigPowerOff' : 'clientConfigPowerOn')
          "
          @click="toggleEnabled"
        >
          <PowerIcon class="h-4 w-4" />
        </button>
        <button
          type="button"
          class="btn btn-ghost btn-square btn-xs"
          :disabled="!code"
          :aria-label="$t('shareCodeButton')"
          v-tip.contain="$t('shareCodeButton')"
          @click="showQr = true"
        >
          <QrCodeIcon class="h-4 w-4" />
        </button>
        <button
          type="button"
          class="btn btn-ghost btn-square btn-xs"
          :disabled="!code"
          :aria-label="$t('copyLink')"
          v-tip.contain="$t('copyLink')"
          @click="copy(code)"
        >
          <ClipboardDocumentIcon class="h-4 w-4" />
        </button>
        <button
          type="button"
          class="btn btn-ghost btn-square btn-xs"
          :disabled="!code || exporting"
          :aria-label="$t('clientConfigExportFile')"
          v-tip.contain="$t('clientConfigExportFile')"
          @click="exportFile"
        >
          <span
            v-if="exporting"
            class="loading loading-spinner loading-xs"
          />
          <ArrowDownTrayIcon
            v-else
            class="h-4 w-4"
          />
        </button>
      </div>
      <label
        class="app-card-gap border-base-300/60 flex items-center justify-between border-t pt-[var(--app-card-space)] text-sm"
      >
        <span>
          <span class="block">{{ $t('clientSystemDns') }}</span>
          <span class="text-base-content/60 mt-1 block text-xs">{{
            $t('clientSystemDnsHint')
          }}</span>
        </span>
        <input
          type="checkbox"
          class="toggle toggle-sm"
          :checked="systemDns"
          :disabled="systemDnsBusy"
          @change="setSystemDns"
        />
      </label>
      <div class="app-card-gap border-base-300/60 flex flex-col border-t pt-[var(--app-card-space)]">
        <div class="flex flex-col gap-1">
          <label class="text-xs font-medium" for="client-fake-ip-range">{{ $t('clientFakeIpRangeLabel') }}</label>
          <div class="flex flex-wrap items-center gap-2">
            <input id="client-fake-ip-range" v-model="fakeIpDraft" type="text" class="input input-sm w-44 font-mono" :placeholder="suggestedFakeIpRange" :disabled="fakeIpBusy || fakeIpConflict" autocomplete="off" @keyup.enter="saveFakeIpRange" />
            <button type="button" class="btn btn-sm btn-primary" :disabled="fakeIpBusy || fakeIpConflict || !fakeIpDirty" @click="saveFakeIpRange">{{ $t('dnsFakeIpRangeSave') }}</button>
            <button v-if="savedFakeIpRange" type="button" class="btn btn-sm btn-ghost" :disabled="fakeIpBusy || !suggestedFakeIpRange" @click="resetFakeIpRange">{{ $t('dnsFakeIpRangeReset') }}</button>
          </div>
          <p class="text-base-content/60 text-xs">{{ suggestedFakeIpRange ? $t('clientFakeIpRangeNote', { defaultRange: suggestedFakeIpRange }) : $t('clientFakeIpRangeManualNote') }}</p>
        </div>
      </div>
      <PairedClientsSection mode="local" :devices="localDevices" :loading="loading" :busy-id="deviceBusyId" :delete-confirm-key="'pairedClientRemoveLocalConfirm'" @rename="renameLocalDevice" @delete="deleteLocalDevice" />
    </div>

    <DialogWrapper
      v-model="showQr"
      :title="name"
      box-class="w-full max-w-md"
    >
      <div class="flex flex-col gap-3 text-sm">
        <img
          v-if="qrDataUrl"
          :src="qrDataUrl"
          class="h-64 w-64 self-center rounded-lg bg-white p-1"
          alt="QR"
        />
        <p class="text-base-content/60 text-center text-xs">{{ $t('clientConfigScanHint') }}</p>
        <div
          v-if="issue?.pairCode"
          class="flex items-center justify-center gap-2 text-sm"
        >
          {{ $t('pairCodeLabel') }}
          <span class="font-mono text-lg font-semibold tracking-widest">{{ issue.pairCode }}</span>
          <button
            type="button"
            class="btn btn-ghost btn-square btn-xs"
            :disabled="rotating"
            :aria-label="$t('pairCodeRotate')"
            v-tip.contain="$t('pairCodeRotate')"
            @click="showRotateConfirm = true"
          >
            <span
              v-if="rotating"
              class="loading loading-spinner loading-xs"
            />
            <ArrowPathIcon
              v-else
              class="h-4 w-4"
            />
          </button>
        </div>
        <div class="join w-full">
          <input
            :value="code"
            type="text"
            readonly
            class="input input-sm join-item w-full font-mono text-xs"
          />
          <button
            type="button"
            class="btn btn-sm join-item"
            :disabled="!code"
            @click="copy(code)"
          >
            <ClipboardDocumentIcon class="h-4 w-4" />
          </button>
        </div>
        <p
          v-if="issue && !issue.enabled"
          class="text-warning text-xs"
        >
          {{ $t('clientConfigSyncOffHint') }}
        </p>
        <p
          v-if="issue && !lan && !publicBase"
          class="text-warning text-xs"
        >
          {{ $t('clientConfigNoLan') }}
        </p>
      </div>
      <template #footer>
        <button
          type="button"
          class="btn btn-sm"
          @click="showQr = false"
        >
          {{ $t('close') }}
        </button>
      </template>
    </DialogWrapper>

    <PairCodeRotateConfirm
      v-model="showRotateConfirm"
      :message="$t('pairCodeRotateLocalConfirm')"
      @confirm="rotate"
    />
  </div>
</template>

<script setup lang="ts">
import {
  deleteLocalDevice as deleteLocalClient,
  fetchClientConfig,
  fetchClientConfigFile,
  renameLocalDevice as renameLocalClient,
  rotateClientConfig,
  setClientConfigEnabled,
  type OpenboxClientAppInfo,
  type OpenboxClientConfigIssue,
  type OpenboxPairedClient,
} from '@/api/clientApp'
import { fetchProfile, saveProfile, type OpenboxProfileDns } from '@/api/openbox'
import PairedClientsSection from '@/components/clientapp/PairedClientsSection.vue'
import PairCodeRotateConfirm from '@/components/clientapp/PairCodeRotateConfirm.vue'
import DialogWrapper from '@/components/common/DialogWrapper.vue'
import StatusBadge from '@/components/common/StatusBadge.vue'
import {
  buildClientImportCode,
  clientConfigExportFileName,
  panelPublicBase,
  pickLanAddress,
} from '@/helper/clientAppCode'
import { copyText } from '@/helper/clipboard'
import { dismissNotification, showNotification } from '@/helper/notification'
import {
  ArrowDownTrayIcon,
  ArrowPathIcon,
  ClipboardDocumentIcon,
  DevicePhoneMobileIcon,
  PowerIcon,
  QrCodeIcon,
} from '@heroicons/vue/24/outline'
import dayjs from 'dayjs'
import QRCode from 'qrcode'
import { serviceStatus, refreshServiceStatus } from '@/composables/kernelService'
import { computed, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'

const props = defineProps<{ info: OpenboxClientAppInfo }>()
const { t } = useI18n()

const systemDns = ref(true)
const systemDnsBusy = ref(true)
const profileDns = ref<OpenboxProfileDns | null>(null)
const savedFakeIpRange = ref('')
const fakeIpDraft = ref('')
const fakeIpBusy = ref(true)

const parseV4 = (value: string): number | null => {
  const parts = value.trim().split('.')
  if (parts.length !== 4) return null
  let n = 0
  for (const part of parts) {
    if (!/^\d{1,3}$/.test(part)) return null
    const v = Number(part)
    if (v > 255) return null
    n = ((n << 8) | v) >>> 0
  }
  return n
}
const parseCidr = (value: string): { ip: number; prefix: number } | null => {
  const m = /^([0-9.]+)\/(\d{1,2})$/.exec(value.trim())
  if (!m) return null
  const ip = parseV4(m[1])
  const prefix = Number(m[2])
  if (ip === null || prefix < 0 || prefix > 32) return null
  return { ip, prefix }
}
const cidrsOverlap = (a: string, b: string): boolean => {
  const x = parseCidr(a)
  const y = parseCidr(b)
  if (!x || !y) return false
  const bits = Math.min(x.prefix, y.prefix)
  if (bits === 0) return true
  const mask = bits === 32 ? 0xffffffff : (~((1 << (32 - bits)) - 1) >>> 0)
  return ((x.ip & mask) >>> 0) === ((y.ip & mask) >>> 0)
}
const routerFakeIpRange = computed(() => {
  const dns = profileDns.value
  if (!dns || dns.split === false || !dns.fakeIpForProxy) return ''
  const fallback = serviceStatus.value?.core.kernel === 'mihomo' ? '198.18.0.0/16' : '198.19.0.0/16'
  return (dns.fakeIpRange || '').trim() || fallback
})
const suggestedFakeIpRange = computed(
  () => ['198.18.0.0/16', '198.19.0.0/16'].find((r) => !cidrsOverlap(r, routerFakeIpRange.value)) ?? '',
)
const fakeIpConflict = computed(() => {
  const v = fakeIpDraft.value.trim()
  return !!v && !!routerFakeIpRange.value && cidrsOverlap(v, routerFakeIpRange.value)
})
const fakeIpDirty = computed(() => fakeIpDraft.value.trim() !== savedFakeIpRange.value)
watch(fakeIpConflict, (bad) => {
  if (bad) {
    showNotification({
      content: 'clientFakeIpRangeConflict',
      params: { routerRange: routerFakeIpRange.value },
      key: 'client-fakeip-range',
      type: 'alert-error',
    })
  } else dismissNotification('client-fakeip-range')
})
const applyProfile = (profile: Awaited<ReturnType<typeof fetchProfile>>) => {
  systemDns.value = profile.clientSystemDns !== false
  profileDns.value = profile.dns ?? null
  savedFakeIpRange.value = (profile.clientFakeIpRange || '').trim()
  fakeIpDraft.value = savedFakeIpRange.value
  fakeIpBusy.value = false
}
const saveFakeIpRange = async () => {
  if (fakeIpBusy.value || fakeIpConflict.value) return
  fakeIpBusy.value = true
  try {
    const profile = await saveProfile({ clientFakeIpRange: fakeIpDraft.value.trim() })
    applyProfile(profile)
    showNotification({ content: 'routingPolicySaved', type: 'alert-success' })
  } catch (error) {
    showNotification({ content: 'routingSaveFailed', params: { message: errorMessage(error) }, type: 'alert-error' })
  } finally {
    fakeIpBusy.value = false
  }
}
const resetFakeIpRange = async () => {
  if (fakeIpBusy.value || !suggestedFakeIpRange.value) return
  fakeIpBusy.value = true
  try {
    const profile = await saveProfile({ clientFakeIpRange: '' })
    applyProfile(profile)
    showNotification({ content: 'routingPolicySaved', type: 'alert-success' })
  } catch (error) {
    showNotification({ content: 'routingSaveFailed', params: { message: errorMessage(error) }, type: 'alert-error' })
  } finally {
    fakeIpBusy.value = false
  }
}

// 开关存在档案里(profile.clientSystemDns,默认开),不是内核配置:它决定导给 App 的分组 DNS
// 是「用手机此刻网络的系统 DNS」还是「路由器档案里的直连 DNS 上游」(后端 clientShareRegions)。
onMounted(async () => {
  try {
    if (!serviceStatus.value) void refreshServiceStatus()
    applyProfile(await fetchProfile())
  } catch (error) {
    fakeIpBusy.value = false
    // 对齐上游 v0.1.462 的 ClientConfigCard:读档案失败就原样显示错误,
    // 不要套「没读到本地分流的码」——那是拿码失败(clientConfigLoadFailed)才用的。
    showNotification({ content: errorMessage(error), type: 'alert-error' })
  } finally {
    systemDnsBusy.value = false
  }
})

const setSystemDns = async (event: Event) => {
  const input = event.target as HTMLInputElement
  const next = input.checked
  systemDnsBusy.value = true
  try {
    const profile = await saveProfile({ clientSystemDns: next })
    systemDns.value = profile.clientSystemDns !== false
  } catch (error) {
    input.checked = systemDns.value
    showNotification({
      content: 'routingSaveFailed',
      params: { message: errorMessage(error) },
      type: 'alert-error',
    })
  } finally {
    systemDnsBusy.value = false
  }
}

const issue = ref<OpenboxClientConfigIssue | null>(null)
const localDevices = computed(() => issue.value?.devices ?? [])
const loading = ref(true)
const toggling = ref(false)
const exporting = ref(false)
const showQr = ref(false)
const qrDataUrl = ref('')

const name = computed(
  () =>
    props.info.serverInfo.name?.trim() ||
    props.info.serverInfoDefaults.name ||
    issue.value?.routerName ||
    t('clientConfigTitle'),
)

// 码里的 lan / pub 跟着浏览器当前打开面板的地址走(见 helper/clientAppCode.ts)
const lan = computed(() =>
  issue.value ? pickLanAddress(issue.value.lanAddresses, issue.value.panelPort) : '',
)
const publicBase = computed(() => panelPublicBase())

const code = computed(() => {
  const i = issue.value
  if (!i) return ''
  return buildClientImportCode({
    routerId: i.routerId,
    routerName: i.routerName,
    lan: lan.value,
    panelPort: i.panelPort,
    publicBase: publicBase.value,
    nonce: i.nonce,
  })
})

// 最后同步时刻:和上游一样是「YYYY-MM-DD HH:mm」,不跟系统区域设置走
const lastSync = computed(() => {
  const at = issue.value?.lastSyncAt
  return at ? dayjs(at).format('YYYY-MM-DD HH:mm') : ''
})

// 更换配对码:之前导入的设备和导出的文件都会失效,所以先确认一次
const showRotateConfirm = ref(false)
const rotating = ref(false)
const rotate = async () => {
  if (rotating.value) return
  rotating.value = true
  try {
    issue.value = await rotateClientConfig()
    showNotification({
      content: 'pairCodeRotated',
      params: { code: issue.value.pairCode },
      type: 'alert-success',
    })
  } catch (error) {
    showNotification({
      content: 'pairCodeRotateFailed',
      params: { message: errorMessage(error) },
      type: 'alert-error',
    })
  } finally {
    rotating.value = false
  }
}

const errorMessage = (error: unknown) => (error instanceof Error ? error.message : String(error))

const deviceBusyId = ref('')
const renameLocalDevice = async (device: OpenboxPairedClient, name: string) => {
  if (deviceBusyId.value) return
  deviceBusyId.value = device.id
  try {
    const r = await renameLocalClient(device.id, name)
    if (issue.value?.devices) issue.value.devices = issue.value.devices.map((d) => (d.id === device.id ? r.device : d))
    showNotification({ content: 'pairedClientRenamed', type: 'alert-success' })
  } catch (error) {
    showNotification({ content: 'pairedClientRenameFailed', params: { message: errorMessage(error) }, type: 'alert-error' })
  } finally {
    deviceBusyId.value = ''
  }
}
const deleteLocalDevice = async (device: OpenboxPairedClient) => {
  if (deviceBusyId.value) return
  deviceBusyId.value = device.id
  try {
    await deleteLocalClient(device.id)
    if (issue.value?.devices) issue.value.devices = issue.value.devices.filter((d) => d.id !== device.id)
    showNotification({ content: 'pairedClientRemoved', type: 'alert-success' })
  } catch (error) {
    showNotification({ content: 'pairedClientRemoveFailed', params: { message: errorMessage(error) }, type: 'alert-error' })
  } finally {
    deviceBusyId.value = ''
  }
}

const load = async () => {
  loading.value = true
  try {
    issue.value = await fetchClientConfig()
  } catch (error) {
    showNotification({
      content: 'clientConfigLoadFailed',
      params: { message: errorMessage(error) },
      type: 'alert-error',
    })
  } finally {
    loading.value = false
  }
}

watch(
  code,
  async (value) => {
    if (!value) {
      qrDataUrl.value = ''
      return
    }
    try {
      qrDataUrl.value = await QRCode.toDataURL(value, { margin: 1, width: 400 })
    } catch {
      qrDataUrl.value = ''
    }
  },
  { immediate: true },
)

const copy = async (text: string) => {
  if (!text) return
  const ok = await copyText(text)
  showNotification(
    ok
      ? { content: 'copySuccess', type: 'alert-success' }
      : { content: 'copyFailed', type: 'alert-error' },
  )
}

const toggleEnabled = async () => {
  const current = issue.value
  if (!current || toggling.value) return
  toggling.value = true
  try {
    const r = await setClientConfigEnabled(!current.enabled)
    current.enabled = r.enabled
    showNotification({
      content: r.enabled ? 'clientConfigSyncEnabled' : 'clientConfigSyncDisabled',
      type: 'alert-success',
    })
  } catch (error) {
    showNotification({
      content: 'clientConfigPowerFailed',
      params: { message: errorMessage(error) },
      type: 'alert-error',
    })
  } finally {
    toggling.value = false
  }
}

const exportFile = async () => {
  const current = issue.value
  if (!current || exporting.value) return
  exporting.value = true
  try {
    const bundle = await fetchClientConfigFile(lan.value, publicBase.value)
    const blob = new Blob([JSON.stringify(bundle, null, 2)], { type: 'application/json' })
    const url = URL.createObjectURL(blob)
    const a = document.createElement('a')
    a.href = url
    const fileName = clientConfigExportFileName(current.routerName || props.info.routerName)
    a.download = fileName
    document.body.appendChild(a)
    a.click()
    document.body.removeChild(a)
    setTimeout(() => URL.revokeObjectURL(url), 1000)
    // 和上游一样把配对码一起报出来:导出的文件要配这个码才导入得进去
    showNotification({
      content: 'clientConfigExported',
      params: { file: fileName, code: current.pairCode ?? '' },
      type: 'alert-success',
    })
  } catch (error) {
    showNotification({
      content: 'clientConfigExportFailed',
      params: { message: errorMessage(error) },
      type: 'alert-error',
    })
  } finally {
    exporting.value = false
  }
}

onMounted(load)
</script>
