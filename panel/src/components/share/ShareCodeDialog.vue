<template>
  <DialogWrapper
    v-model="open"
    :title="server ? $t('shareCodeTitle', { name: server.name }) : ''"
    box-class="w-full max-w-md"
  >
    <div
      v-if="server"
      ref="qrContentRef"
      class="app-card-gap flex flex-col text-sm"
    >
      <img
        v-if="qrDataUrl"
        :src="qrDataUrl"
        :style="{ width: `${qrWidth}px` }"
        class="max-w-full self-center rounded-lg bg-white p-1 [image-rendering:pixelated]"
        alt="QR"
      />
      <p class="text-base-content/60 text-center text-xs">
        {{ $t(mode === 'app' ? 'shareCodeAppHint' : 'shareCodeLinkHint') }}
      </p>
      <div
        v-if="mode === 'app' && seal"
        class="flex items-center justify-center gap-2 text-sm"
      >
        {{ $t('pairCodeLabel') }}
        <span class="font-mono text-lg font-semibold tracking-widest">{{ seal.pairCode }}</span>
        <button
          type="button"
          class="btn btn-ghost btn-square btn-xs"
          :disabled="rotating"
          :aria-label="$t('pairCodeRotate')"
          v-tip="$t('pairCodeRotate')"
          @click="askRotate"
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
          :value="resolvedLink || $t('serverShareLinkNeedAddress')"
          type="text"
          readonly
          class="input input-sm join-item w-full font-mono text-xs"
        />
        <button
          type="button"
          class="btn btn-sm join-item"
          :disabled="!resolvedLink"
          v-tip="$t('copyLink')"
          @click="copy(resolvedLink)"
        >
          <ClipboardDocumentIcon class="h-4 w-4" />
        </button>
      </div>
    </div>
  </DialogWrapper>
</template>

<script setup lang="ts">
import type { OpenboxClientAppInfo, OpenboxShareCodeSeal } from '@/api/clientApp'
import { revealServer, type OpenboxServer } from '@/api/openbox'
import DialogWrapper from '@/components/common/DialogWrapper.vue'
import { confirm } from '@/composables/confirm'
import { buildShareAppCode, panelPublicBase, pickLanAddress } from '@/helper/clientAppCode'
import { copyText } from '@/helper/clipboard'
import { showNotification } from '@/helper/notification'
import { buildShareLink, hasPlainShareSecret, isLocalAddress } from '@/helper/shareLink'
import { ArrowPathIcon, ClipboardDocumentIcon } from '@heroicons/vue/24/outline'
import { useElementSize } from '@vueuse/core'
import QRCode from 'qrcode'
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'

const props = defineProps<{
  mode?: 'app' | 'link'
  server: OpenboxServer | null
  seal?: OpenboxShareCodeSeal | null
  rotating?: boolean
  info?: OpenboxClientAppInfo | null
}>()
const emit = defineEmits<{ (e: 'rotate'): void }>()
const open = defineModel<boolean>({ required: true })
const { t } = useI18n()

const lan = computed(() =>
  pickLanAddress(props.info?.lanAddresses ?? [], props.info?.panelPort ?? 0),
)
const publicBase = computed(() => panelPublicBase())
const router = computed(() => ({
  routerId: props.info?.routerId ?? '',
  routerName: props.info?.routerName ?? '',
  lan: lan.value,
  panelPort: props.info?.panelPort ?? 0,
  publicBase: publicBase.value,
}))

// link 模式:打开时按需 reveal 明文并拼链接;递增序号隔离本次弹窗的迟到响应
const revealedLink = ref('')
let linkSeq = 0
watch(
  [open, () => props.mode, () => props.server],
  async ([isOpen, mode, server]) => {
    linkSeq += 1
    const mine = linkSeq
    revealedLink.value = ''
    if (!isOpen || mode !== 'link' || !server) return
    if (!((server.hasPassword && !server.password) || (server.hasObfs && !server.obfs))) {
      revealedLink.value = buildShareLink(server)
      return
    }
    try {
      const r = await revealServer(server.id)
      if (mine !== linkSeq || !open.value) return
      const merged: OpenboxServer = { ...server, password: r.password, obfs: r.obfs }
      revealedLink.value =
        r.shareLink || (hasPlainShareSecret(merged) ? buildShareLink(merged) : '')
    } catch (error) {
      if (mine !== linkSeq) return
      const code = (error as { code?: string } | null)?.code
      if (code === 'SEAL_KEY_MISSING' || code === 'SEAL_KEY_MISMATCH') {
        showNotification({
          content: 'serverSecretSealUnavailable',
          type: 'alert-warning',
          key: 'server-secret-reveal',
        })
      } else {
        showNotification({
          content: error instanceof Error ? error.message : String(error),
          raw: true,
          type: 'alert-error',
          key: 'server-secret-reveal',
        })
      }
    }
  },
  { immediate: true },
)

const resolvedLink = computed(() => {
  const server = props.server
  if (!server) return ''
  if (props.mode === 'link') return revealedLink.value
  return props.seal ? buildShareAppCode(router.value, server, props.seal) : ''
})

const warnings = computed(() => {
  const server = props.server
  if (!server) return []
  const list: string[] = []
  if (server.enabled === false) list.push(t('shareCodeDisabled'))
  if ((server.address || '').trim() && isLocalAddress(server.address || '')) {
    list.push(t('shareCodeLocalAddress', { address: server.address }))
  }
  if (props.mode === 'app' && props.info && !lan.value && !publicBase.value)
    list.push(t('shareCodeNoLan'))
  return list
})
watch(open, (isOpen) => {
  if (!isOpen || !warnings.value.length) return
  showNotification({
    content: warnings.value.join('\n'),
    raw: true,
    key: 'share-code-warning',
    type: 'alert-warning',
    timeout: 6000,
  })
})

const qrDataUrl = ref('')
const qrContentRef = ref<HTMLElement>()
const { width: qrContentWidth } = useElementSize(qrContentRef)
const qrCells = ref(0)
const qrWidth = computed(() => {
  const cells = qrCells.value
  if (!cells) return 256
  const wanted = Math.max(3, Math.ceil(248 / cells))
  const fit =
    qrContentWidth.value > 0 ? Math.max(1, Math.floor((qrContentWidth.value - 8) / cells)) : wanted
  return cells * Math.min(wanted, fit) + 8
})
watch(
  resolvedLink,
  async (link) => {
    if (!link) {
      qrDataUrl.value = ''
      qrCells.value = 0
      return
    }
    try {
      qrCells.value = QRCode.create(link).modules.size + 8
      qrDataUrl.value = await QRCode.toDataURL(link, { margin: 4, scale: 6 })
    } catch {
      qrDataUrl.value = ''
      qrCells.value = 0
    }
  },
  { immediate: true },
)

const askRotate = async () => {
  if (props.rotating) return
  if (await confirm({ title: t('pairCodeRotateTitle'), message: t('pairCodeRotateShareConfirm') }))
    emit('rotate')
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
</script>
