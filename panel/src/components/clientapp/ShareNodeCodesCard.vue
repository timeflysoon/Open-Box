<template>
  <!-- 节点分流(客户端):共享网络每台服务器一个码,点二维码在弹窗里看 -->
  <div class="app-card-inset flex flex-col gap-3">
    <div class="flex flex-col gap-1">
      <h2 class="text-base font-semibold">{{ $t('shareAppCodesTitle') }}</h2>
      <p class="text-base-content/60 text-xs leading-relaxed">{{ $t('shareAppCodesDescription') }}</p>
    </div>

    <p
      v-if="!rows.length"
      class="text-base-content/50 text-xs"
    >
      {{ $t('shareAppCodesEmpty') }}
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
        <ServerStackIcon class="text-base-content/50 h-4 w-4 shrink-0" />
        <div class="flex min-w-0 flex-1 flex-wrap items-center gap-x-3 gap-y-0.5 text-sm">
          <span class="truncate">{{ r.server.name }}</span>
          <StatusBadge
            v-if="r.server.enabled === false"
            :on="false"
            on-text=""
            :off-text="$t('groupDisabledBadge')"
          />
          <span class="text-base-content/50 text-xs">
            {{ r.server.protocol }} · {{ $t('serverPortLabel') }} {{ r.server.port }}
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

    <DialogWrapper
      v-model="showQr"
      :title="current ? $t('shareCodeTitle', { name: current.server.name }) : ''"
      box-class="w-full max-w-md"
    >
      <div
        v-if="current"
        ref="qrContentRef"
        class="flex flex-col gap-3 text-sm"
      >
        <img
          v-if="qrDataUrl"
          :src="qrDataUrl"
          :style="{ width: `${qrWidth}px`, height: `${qrWidth}px` }"
          class="shrink-0 self-center rounded-lg bg-white p-1 [image-rendering:pixelated]"
          alt="QR"
        />
        <p class="text-base-content/60 text-center text-xs">{{ $t('shareCodeAppHint') }}</p>
        <div
          v-if="current.pairCode"
          class="flex items-center justify-center gap-2 text-sm"
        >
          {{ $t('pairCodeLabel') }}
          <span class="font-mono text-lg font-semibold tracking-widest">{{ current.pairCode }}</span>
          <button
            type="button"
            class="btn btn-ghost btn-square btn-xs"
            :disabled="rotatingId === current.server.id"
            :aria-label="$t('pairCodeRotate')"
            v-tip="$t('pairCodeRotate')"
            @click="showRotateConfirm = true"
          >
            <span
              v-if="rotatingId === current.server.id"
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
            :value="current.code"
            type="text"
            readonly
            class="input input-sm join-item w-full font-mono text-xs"
          />
          <button
            type="button"
            class="btn btn-sm join-item"
            @click="copy(current.code)"
          >
            <ClipboardDocumentIcon class="h-4 w-4" />
          </button>
        </div>
        <template v-if="current.link">
          <div class="join w-full">
            <input
              :value="current.link"
              type="text"
              readonly
              class="input input-sm join-item w-full font-mono text-xs"
            />
            <button
              type="button"
              class="btn btn-sm join-item"
              @click="copy(current.link)"
            >
              <ClipboardDocumentIcon class="h-4 w-4" />
            </button>
          </div>
          <p class="text-base-content/60 text-xs">{{ $t('shareCodeLinkHint') }}</p>
        </template>
        <p
          v-if="current.server.enabled === false"
          class="text-warning text-xs"
        >
          {{ $t('shareCodeDisabled') }}
        </p>
        <p
          v-if="isLocalAddress(current.server.address || '')"
          class="text-warning text-xs"
        >
          {{ $t('shareCodeLocalAddress', { address: current.server.address }) }}
        </p>
        <p
          v-if="!lan && !publicBase"
          class="text-warning text-xs"
        >
          {{ $t('shareCodeNoLan') }}
        </p>
      </div>
    </DialogWrapper>

    <PairCodeRotateConfirm
      v-model="showRotateConfirm"
      :message="$t('pairCodeRotateShareConfirm')"
      @confirm="current && rotate(current.server)"
    />
  </div>
</template>

<script setup lang="ts">
import {
  fetchShareCodeSeals,
  rotateShareCode,
  type OpenboxClientAppInfo,
  type OpenboxShareCodeSeal,
} from '@/api/clientApp'
import { revealServer, type OpenboxServer } from '@/api/openbox'
import PairCodeRotateConfirm from '@/components/clientapp/PairCodeRotateConfirm.vue'
import DialogWrapper from '@/components/common/DialogWrapper.vue'
import StatusBadge from '@/components/common/StatusBadge.vue'
import { copyText } from '@/helper/clipboard'
import { buildShareAppCode, panelPublicBase, pickLanAddress } from '@/helper/clientAppCode'
import { showNotification } from '@/helper/notification'
import { buildShareLink, isLocalAddress } from '@/helper/shareLink'
import { ArrowPathIcon, ClipboardDocumentIcon, QrCodeIcon, ServerStackIcon } from '@heroicons/vue/24/outline'
import { useElementSize } from '@vueuse/core'
import QRCode from 'qrcode'
import { computed, ref, watch } from 'vue'

const props = defineProps<{ info: OpenboxClientAppInfo; servers: OpenboxServer[] }>()
// 换过配对码的服务器交回页面整条替换(对齐上游 ShareAppCodesCard 的 server-updated)
const emit = defineEmits<{ (e: 'server-updated', server: OpenboxServer): void }>()

type Row = { server: OpenboxServer; code: string; link: string; pairCode: string }

const showQr = ref(false)
const currentId = ref('')
const qrDataUrl = ref('')
const qrContentRef = ref<HTMLElement>()
const { width: qrContentWidth } = useElementSize(qrContentRef)
// 二维码一边的格子数(含四周各 4 格留白)。码是低密度的(v=3),格子少,显示成整数倍像素,边缘才清晰
const qrCells = ref(0)
const QR_MARGIN = 4
const QR_PADDING = 8 // 图片的 p-1:左右各 4px
const qrWidth = computed(() => {
  const cells = qrCells.value
  if (!cells) return 256
  // 希望的每格像素:整张图约 248px,每格至少 3px;弹窗窄时按可用宽度往下缩,至少 1px
  const wanted = Math.max(3, Math.ceil(248 / cells))
  const fit = qrContentWidth.value > 0 ? Math.max(1, Math.floor((qrContentWidth.value - QR_PADDING) / cells)) : wanted
  return cells * Math.min(wanted, fit) + QR_PADDING
})

// 服务端给每台服务器封好的密文和配对码(服务器列表一变就重新取:换密码后链接也变了)
const seals = ref<Record<string, OpenboxShareCodeSeal>>({})
const rotatingId = ref('')
const showRotateConfirm = ref(false)

const errorMessage = (error: unknown) => (error instanceof Error ? error.message : String(error))

// 码里的 lan / pub 跟着浏览器当前打开面板的地址走(见 helper/clientAppCode.ts)
const lan = computed(() => pickLanAddress(props.info.lanAddresses, props.info.panelPort))
const publicBase = computed(() => panelPublicBase())

const router = computed(() => ({
  routerId: props.info.routerId,
  routerName: props.info.routerName,
  lan: lan.value,
  panelPort: props.info.panelPort,
  publicBase: publicBase.value,
}))

// 档案接口里的共享服务器密码已脱敏;生成分享链接前先 reveal 取回明文(按服务器缓存)
const revealed = ref<Record<string, { password?: string; obfs?: string }>>({})
const mergedServer = (server: OpenboxServer): OpenboxServer => {
  const r = revealed.value[server.id]
  if (!r) return server
  return {
    ...server,
    password: r.password ?? server.password,
    obfs: r.obfs ?? server.obfs,
    hasPassword: r.password ? false : server.hasPassword,
    hasObfs: r.obfs ? false : server.hasObfs,
  }
}

const rows = computed<Row[]>(() =>
  props.servers.map((server) => {
    const link = buildShareLink(mergedServer(server)) || ''
    const seal = seals.value[server.id]
    return {
      server,
      link,
      pairCode: seal?.pairCode ?? '',
      code: seal ? buildShareAppCode(router.value, server, seal) : '',
    }
  }),
)

const current = computed(() => rows.value.find((r) => r.server.id === currentId.value) ?? null)

let sealSeq = 0
let sealWarned = false
const loadSeals = async () => {
  const mine = ++sealSeq
  const nextRevealed: Record<string, { password?: string; obfs?: string }> = { ...revealed.value }
  await Promise.all(
    props.servers.map(async (s) => {
      const needPw = !!(s.hasPassword && !s.password)
      const needOb = !!(s.hasObfs && !s.obfs)
      if ((!needPw && !needOb) || nextRevealed[s.id]) return
      try {
        const r = await revealServer(s.id)
        nextRevealed[s.id] = { password: r.password, obfs: r.obfs }
      } catch (error) {
        const code = (error as { code?: string } | null)?.code
        if (code === 'SEAL_KEY_MISSING' || code === 'SEAL_KEY_MISMATCH') {
          if (!sealWarned) {
            sealWarned = true
            showNotification({ content: 'serverSecretSealUnavailable', type: 'alert-warning', key: 'server-secret-reveal' })
          }
        } else if (mine === sealSeq) {
          showNotification({ content: 'pairCodeLoadFailed', params: { message: errorMessage(error) }, type: 'alert-error' })
        }
      }
    }),
  )
  if (mine !== sealSeq) return
  revealed.value = nextRevealed
  const links = Object.fromEntries(
    props.servers.map((s) => [s.id, buildShareLink(mergedServer(s))] as const).filter(([, link]) => link),
  )
  if (!Object.keys(links).length) {
    seals.value = {}
    return
  }
  try {
    const result = await fetchShareCodeSeals(links)
    if (mine === sealSeq) seals.value = result
  } catch (error) {
    showNotification({ content: 'pairCodeLoadFailed', params: { message: errorMessage(error) }, type: 'alert-error' })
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
        ? { content: 'pairCodeApplyFailed', params: { code: r.pairCode, message: r.message ?? '' }, type: 'alert-error' }
        : {
            content: r.applied === 'restarted' ? 'pairCodeRotatedApplied' : 'pairCodeRotated',
            params: { code: r.pairCode },
            type: 'alert-success',
          },
    )
  } catch (error) {
    showNotification({ content: 'pairCodeRotateFailed', params: { message: errorMessage(error) }, type: 'alert-error' })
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

// 二维码跟着当前这条的码走:换配对码后码变了,弹窗里的图也要重画
watch(
  () => (showQr.value ? current.value?.code : ''),
  async (value) => {
    if (!value) {
      qrDataUrl.value = ''
      qrCells.value = 0
      return
    }
    try {
      qrCells.value = QRCode.create(value).modules.size + QR_MARGIN * 2
      qrDataUrl.value = await QRCode.toDataURL(value, { margin: QR_MARGIN, scale: 6 })
    } catch {
      qrDataUrl.value = ''
      qrCells.value = 0
    }
  },
  { immediate: true },
)
</script>
