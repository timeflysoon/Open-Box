<template>
  <!-- 新建 / 编辑一台共享网络的服务器。字段按协议切换:SS 有加密方式和密码,VLESS 有 UUID
       和 TLS 开关,TUIC 有 UUID + 密码,Hysteria2 有密码 + 可选混淆,SOCKS5 / HTTP(mixed)
       有可选的用户名 + 密码。凭据都能一键生成。 -->
  <DialogWrapper
    v-model="isOpen"
    :title="$t(server ? 'serverEditTitle' : 'serverAddTitle')"
    box-class="w-full max-w-xl"
  >
    <div class="app-card-gap flex flex-col text-sm">
      <div class="app-card-gap grid grid-cols-1 md:grid-cols-2">
        <div class="flex flex-col gap-1">
          <label class="text-xs font-medium">{{ $t('serverNameLabel') }}</label>
          <input
            v-model="form.name"
            type="text"
            class="input input-sm w-full"
            :placeholder="$t('serverNamePlaceholder')"
          />
        </div>
        <div class="flex flex-col gap-1">
          <label class="text-xs font-medium">{{ $t('serverProtocolLabel') }}</label>
          <select
            v-model="form.protocol"
            class="select select-sm w-full"
            @change="onProtocolChange"
          >
            <option
              v-for="p in PROTOCOLS"
              :key="p.value"
              :value="p.value"
            >
              {{ p.label }}
            </option>
          </select>
        </div>
        <!-- 域名/IP:默认取当前打开面板的主机名,只进节点分享链接 -->
        <div class="flex flex-col gap-1">
          <label class="text-xs font-medium">{{ $t('serverAddressLabel') }}</label>
          <input
            v-model="form.address"
            type="text"
            class="input input-sm w-full"
            :placeholder="$t('serverAddressPlaceholder')"
            autocomplete="off"
          />
        </div>
        <div class="flex flex-col gap-1">
          <label class="text-xs font-medium">{{ $t('serverPortLabel') }}</label>
          <input
            v-model.number="form.port"
            type="number"
            min="1"
            max="65535"
            class="input input-sm w-full"
          />
        </div>

        <div
          v-if="form.protocol === 'shadowsocks'"
          class="flex flex-col gap-1"
        >
          <label class="text-xs font-medium">{{ $t('serverMethodLabel') }}</label>
          <select
            v-model="form.method"
            class="select select-sm w-full"
            @change="onMethodChange"
          >
            <option
              v-for="m in SS_METHODS"
              :key="m"
              :value="m"
            >
              {{ m }}
            </option>
          </select>
        </div>

        <div
          v-if="needsUuid"
          class="flex flex-col gap-1"
        >
          <label class="text-xs font-medium">UUID</label>
          <div class="join w-full">
            <input
              v-model="form.uuid"
              type="text"
              class="input input-sm join-item w-full font-mono"
              autocomplete="off"
            />
            <button
              type="button"
              class="btn btn-sm join-item"
              v-tip="$t('serverGenerate')"
              @click="form.uuid = randomUuid()"
            >
              <ArrowPathIcon class="h-4 w-4" />
            </button>
          </div>
        </div>

        <!-- SOCKS5 / HTTP 的认证是可选的:用户名密码一起填或一起留空 -->
        <div
          v-if="form.protocol === 'mixed'"
          class="flex flex-col gap-1"
        >
          <label class="text-xs font-medium">{{ $t('serverUsernameLabel') }}</label>
          <input
            v-model="form.username"
            type="text"
            class="input input-sm w-full font-mono"
            :placeholder="$t('serverAuthOptional')"
            autocomplete="off"
          />
        </div>

        <div
          v-if="needsPassword"
          class="flex flex-col gap-1"
        >
          <label class="text-xs font-medium">{{ $t('serverPasswordLabel') }}</label>
          <div class="join w-full">
            <PasswordInput
              :key="`pwd-${resetKey}`"
              v-model="form.password"
              class="join-item w-full font-mono"
              @update:model-value="onPasswordUpdate"
              :masked="passwordStillMasked"
              :on-reveal="revealPassword"
              :placeholder="passwordPlaceholder"
              autocomplete="off"
            />
            <button
              type="button"
              class="btn btn-sm join-item"
              v-tip="$t('serverGenerate')"
              @click="generatePassword"
            >
              <ArrowPathIcon class="h-4 w-4" />
            </button>
          </div>
        </div>

        <div
          v-if="form.protocol === 'hysteria2'"
          class="flex flex-col gap-1"
        >
          <label class="text-xs font-medium">{{ $t('serverObfsLabel') }}</label>
          <div class="join w-full">
            <PasswordInput
              :key="`obfs-${resetKey}`"
              v-model="form.obfs"
              class="join-item w-full font-mono"
              @update:model-value="onObfsUpdate"
              :masked="obfsStillMasked"
              :on-reveal="revealObfs"
              :placeholder="obfsPlaceholder"
              autocomplete="off"
            />
            <button
              type="button"
              class="btn btn-sm join-item"
              v-tip="$t('serverGenerate')"
              @click="generateObfs"
            >
              <ArrowPathIcon class="h-4 w-4" />
            </button>
          </div>
        </div>

        <div
          v-if="form.protocol === 'vless'"
          class="flex items-center gap-3 pt-5"
        >
          <input
            id="server-tls"
            v-model="form.tls"
            type="checkbox"
            class="toggle toggle-sm"
          />
          <label
            for="server-tls"
            class="text-sm"
            >{{ $t('serverTlsLabel') }}</label
          >
        </div>
      </div>

      <p class="text-base-content/60 text-xs">
        {{
          $t(
            needsTls
              ? 'serverTlsHint'
              : form.protocol === 'mixed'
                ? 'serverMixedHint'
                : 'serverPlainHint',
          )
        }}
      </p>

      <!-- 出口:不指定就按现有分流规则;指定后这个共享入口进来的连接都走所选出口 -->
      <div class="flex flex-col gap-1">
        <label class="text-xs font-medium">{{ $t('serverOutboundLabel') }}</label>
        <OutboundPicker
          v-model="outboundModel"
          :options="outboundOptions"
          :placeholder="$t('serverOutboundUnspecified')"
          :empty-label="$t('serverOutboundUnspecified')"
        />
        <p class="text-base-content/60 text-xs">{{ $t('serverOutboundHint') }}</p>
      </div>

      <div class="flex flex-col gap-1">
        <label class="text-xs font-medium">{{ $t('serverShareToClientLabel') }}</label>
        <div class="flex items-center gap-2">
          <input id="server-share-to-client" v-model="form.shareToClient" type="checkbox" class="toggle toggle-primary toggle-sm" />
          <span class="text-sm">{{ $t(form.shareToClient !== false ? 'serverShareToClientOn' : 'serverShareToClientOff') }}</span>
        </div>
        <p class="text-base-content/60 text-xs">{{ $t('serverShareToClientHint') }}</p>
      </div>

      <!-- 分享链接(节点 URI)+ 二维码,填了域名/IP 才有 -->
      <div class="flex flex-col gap-1">
        <label class="text-xs font-medium">{{ $t('serverShareLinkLabel') }}</label>
        <div class="join w-full">
          <input
            :value="shareLinkPlaceholder"
            type="text"
            readonly
            class="input input-sm join-item w-full font-mono text-xs"
          />
          <button
            v-if="shareLinkMasked"
            type="button"
            class="btn btn-sm join-item"
            :disabled="revealLoading || !hasAddress"
            :aria-label="$t('showPassword')"
            v-tip="$t('showPassword')"
            @click="revealForShareLink"
          >
            <span
              v-if="revealLoading"
              class="loading loading-spinner loading-xs"
            />
            <EyeIcon
              v-else
              class="h-4 w-4"
            />
          </button>
          <button
            type="button"
            class="btn btn-sm join-item"
            :disabled="revealLoading || (!shareLink && !shareLinkMasked) || !hasAddress"
            v-tip="$t('copyLink')"
            @click="copyShareLink"
          >
            <ClipboardDocumentIcon class="h-4 w-4" />
          </button>
        </div>
      </div>
      <img
        v-if="qrDataUrl"
        :src="qrDataUrl"
        class="h-44 w-44 self-center rounded-lg bg-white p-1"
        alt="QR"
      />
    </div>

    <!-- 取消 / 保存放底栏:内容区下面一条分割线(两端缩进到和内容边界对齐),和标题栏下面那条上下呼应 -->
    <template #footer>
      <div class="flex justify-end gap-2">
        <button
          type="button"
          class="btn btn-sm"
          @click="isOpen = false"
        >
          {{ $t('cancel') }}
        </button>
        <button
          type="button"
          class="btn btn-primary btn-sm"
          :disabled="checking"
          @click="submit"
        >
          <span
            v-if="checking"
            class="loading loading-spinner loading-xs"
          />
          {{ $t('save') }}
        </button>
      </div>
    </template>
  </DialogWrapper>
</template>

<script setup lang="ts">
import {
  checkServerPort,
  revealServer,
  type OpenboxServer,
  type OpenboxServerProtocol,
} from '@/api/openbox'
import DialogWrapper from '@/components/common/DialogWrapper.vue'
import OutboundPicker, { type OutboundPickerOptions } from '@/components/common/OutboundPicker.vue'
import PasswordInput from '@/components/common/PasswordInput.vue'
import { copyText as copyToClipboard } from '@/helper/clipboard'
import { showNotification } from '@/helper/notification'
import {
  buildShareLink,
  defaultHost,
  hasPlainShareSecret,
  randomPassword,
  randomServerId,
  randomSs2022Key,
  randomUuid,
} from '@/helper/shareLink'
import { ArrowPathIcon, ClipboardDocumentIcon, EyeIcon } from '@heroicons/vue/24/outline'
import QRCode from 'qrcode'
import { computed, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'

const props = defineProps<{
  modelValue: boolean
  server: OpenboxServer | null
  usedPorts: number[]
  outboundOptions: OutboundPickerOptions
}>()

const emit = defineEmits<{
  'update:modelValue': [value: boolean]
  saved: [server: OpenboxServer]
}>()

const PROTOCOLS: { value: OpenboxServerProtocol; label: string }[] = [
  { value: 'shadowsocks', label: 'Shadowsocks' },
  { value: 'vless', label: 'VLESS' },
  { value: 'tuic', label: 'TUIC' },
  { value: 'hysteria2', label: 'Hysteria2' },
  { value: 'mixed', label: 'SOCKS5 / HTTP' },
]
const SS_METHODS = [
  'aes-256-gcm',
  'aes-128-gcm',
  'chacha20-ietf-poly1305',
  '2022-blake3-aes-256-gcm',
]
const DEFAULT_PORT: Record<OpenboxServerProtocol, number> = {
  shadowsocks: 8388,
  vless: 8443,
  tuic: 8444,
  hysteria2: 8445,
  mixed: 7080,
}

const { t } = useI18n()
const isOpen = computed({
  get: () => props.modelValue,
  set: (v: boolean) => emit('update:modelValue', v),
})

const blank = (): OpenboxServer => ({
  id: randomServerId(),
  enabled: true,
  shareToClient: true,
  name: '',
  protocol: 'shadowsocks',
  port: DEFAULT_PORT.shadowsocks,
  address: defaultHost(),
  password: randomPassword(),
  method: 'aes-256-gcm',
  uuid: randomUuid(),
  tls: true,
  obfs: '',
  username: '',
  outbound: '',
})

const form = reactive<OpenboxServer>(blank())
const resetKey = ref(0)
// 服务端给的是脱敏占位:maskedPassword/maskedObfs 表示曾经有值但当前拿不到明文
const maskedPassword = ref(false)
const passwordMask = ref('')
const maskedObfs = ref(false)
const obfsMask = ref('')
// hadPlainPassword/hadPlainObfs:本次弹窗里已经拿到过明文或用户改过,不再是占位
const hadPlainPassword = ref(false)
const hadPlainObfs = ref(false)
const revealLoading = ref(false)
const checking = ref(false)
let dialogEpoch = 0
let passwordVer = 0
let obfsVer = 0
let internalWrite = false
type RevealResult = { password: string; obfs: string; shareLink: string }
let revealCache: { epoch: number; promise: Promise<RevealResult | null> } | null = null

const outboundModel = computed({
  get: () => form.outbound || '',
  set: (v: string) => {
    form.outbound = v
  },
})

watch(
  () => props.modelValue,
  (open) => {
    dialogEpoch += 1
    passwordVer += 1
    obfsVer += 1
    revealCache = null
    checking.value = false
    revealLoading.value = false
    resetKey.value += 1
    if (!open) {
      form.password = ''
      form.obfs = ''
      maskedPassword.value = false
      passwordMask.value = ''
      hadPlainPassword.value = false
      maskedObfs.value = false
      obfsMask.value = ''
      hadPlainObfs.value = false
      return
    }
    const s = props.server
    if (s) {
      Object.assign(form, blank(), {
        ...s,
        password: s.password || '',
        obfs: s.obfs || '',
        username: s.username || '',
        outbound: s.outbound || '',
      })
      maskedPassword.value = !!(s.hasPassword && !s.password)
      passwordMask.value = s.passwordMask || (s.hasPassword ? '****' : '')
      hadPlainPassword.value = !!s.password
      maskedObfs.value = !!(s.hasObfs && !s.obfs)
      obfsMask.value = s.obfsMask || (s.hasObfs ? '****' : '')
      hadPlainObfs.value = !!s.obfs
    } else {
      Object.assign(form, blank())
      maskedPassword.value = false
      passwordMask.value = ''
      hadPlainPassword.value = false
      maskedObfs.value = false
      obfsMask.value = ''
      hadPlainObfs.value = false
    }
    if (!form.address) form.address = defaultHost()
    if (form.protocol === 'mixed') {
      form.username = props.server?.username || ''
      form.password = props.server?.password || ''
    }
  },
)

const passwordStillMasked = computed(
  () => !!props.server && maskedPassword.value && !hadPlainPassword.value && !form.password,
)
const obfsStillMasked = computed(
  () => !!props.server && maskedObfs.value && !hadPlainObfs.value && !form.obfs,
)
const passwordPlaceholder = computed(() =>
  passwordStillMasked.value
    ? passwordMask.value || '****'
    : form.protocol === 'mixed'
      ? t('serverAuthOptional')
      : '',
)
const obfsPlaceholder = computed(() =>
  obfsStillMasked.value ? obfsMask.value || '****' : t('serverObfsPlaceholder'),
)

const onPasswordUpdate = () => {
  if (internalWrite) return
  passwordVer += 1
  if (maskedPassword.value) hadPlainPassword.value = true
}
const onObfsUpdate = () => {
  if (internalWrite) return
  obfsVer += 1
  if (maskedObfs.value) hadPlainObfs.value = true
}

const newPassword = () =>
  form.protocol === 'shadowsocks' && form.method === '2022-blake3-aes-256-gcm'
    ? randomSs2022Key()
    : randomPassword()
const generatePassword = () => {
  passwordVer += 1
  form.password = newPassword()
  hadPlainPassword.value = true
}
const generateObfs = () => {
  obfsVer += 1
  form.obfs = randomPassword(12)
  hadPlainObfs.value = true
}
const onMethodChange = () => generatePassword()
const onProtocolChange = () => {
  form.port = DEFAULT_PORT[form.protocol]
  if (form.protocol === 'mixed') {
    passwordVer += 1
    form.username = ''
    form.password = ''
    hadPlainPassword.value = true
    return
  }
  if (form.protocol === 'shadowsocks' && !form.method) form.method = 'aes-256-gcm'
  if (!form.password && !passwordStillMasked.value) generatePassword()
  if (!form.uuid) form.uuid = randomUuid()
}

type RevealError = { code?: string }
const notifyRevealError = (error: unknown) => {
  const code = (error as RevealError | null)?.code
  if (code === 'SEAL_KEY_MISSING' || code === 'SEAL_KEY_MISMATCH') {
    showNotification({
      content: 'serverSecretSealUnavailable',
      type: 'alert-warning',
      key: 'server-secret-reveal',
    })
    return
  }
  showNotification({
    content: error instanceof Error ? error.message : String(error),
    raw: true,
    type: 'alert-error',
    key: 'server-secret-reveal',
  })
}

// 同一个弹窗里密码/混淆/分享链接共用一次 reveal;按弹窗代际 + 字段版本隔离迟到响应
const ensureRevealed = async (): Promise<RevealResult | null> => {
  if (!props.server?.id) return null
  const epoch = dialogEpoch
  const pwVer = passwordVer
  const obVer = obfsVer
  const needPw =
    passwordStillMasked.value && (form.protocol !== 'mixed' || !!(form.username || '').trim())
  const needOb = obfsStillMasked.value
  let cache = revealCache
  if (!cache || cache.epoch !== epoch) {
    revealLoading.value = true
    const promise = revealServer(props.server.id)
      .then(
        (r): RevealResult => ({
          password: r.password || '',
          obfs: r.obfs || '',
          shareLink: r.shareLink || '',
        }),
      )
      .catch((error): null => {
        if (epoch === dialogEpoch) notifyRevealError(error)
        return null
      })
      .finally(() => {
        if (revealCache?.epoch === epoch) revealCache = null
        if (epoch === dialogEpoch) revealLoading.value = false
      })
    cache = { epoch, promise }
    revealCache = cache
  }
  const res = await cache.promise
  if (!res || epoch !== dialogEpoch || !props.modelValue) return null
  let password = ''
  let obfs = ''
  internalWrite = true
  try {
    if (needPw && pwVer === passwordVer) {
      if (res.password && !form.password) form.password = res.password
      if (maskedPassword.value) hadPlainPassword.value = true
      password = res.password
    }
    if (needOb && obVer === obfsVer) {
      if (res.obfs && !form.obfs) form.obfs = res.obfs
      if (maskedObfs.value) hadPlainObfs.value = true
      obfs = res.obfs
    }
  } finally {
    internalWrite = false
  }
  return { password, obfs, shareLink: res.shareLink }
}
const revealPassword = async () => (await ensureRevealed())?.password || null
const revealObfs = async () => (await ensureRevealed())?.obfs || null
const revealForShareLink = async () => {
  await ensureRevealed()
}

const needsUuid = computed(() => form.protocol === 'vless' || form.protocol === 'tuic')
const needsPassword = computed(() => form.protocol !== 'vless')
const needsTls = computed(
  () =>
    form.protocol === 'tuic' ||
    form.protocol === 'hysteria2' ||
    (form.protocol === 'vless' && form.tls),
)

const hasAddress = computed(() => !!(form.address || '').trim())
const shareLinkMasked = computed(() => {
  if (!props.server) return false
  const needPw =
    passwordStillMasked.value && (form.protocol !== 'mixed' || !!(form.username || '').trim())
  const needOb = form.protocol === 'hysteria2' && obfsStillMasked.value
  return needPw || needOb
})
const shareLink = computed(() => {
  if (shareLinkMasked.value) return ''
  return hasPlainShareSecret(form) ? buildShareLink(form) : ''
})
const shareLinkPlaceholder = computed(() => {
  if (revealLoading.value) return t('serverShareLinkLoading')
  if (!hasAddress.value) return t('serverShareLinkNeedAddress')
  if (shareLinkMasked.value) return t('serverShareLinkMasked')
  return shareLink.value || t('serverShareLinkNeedAddress')
})

const copyText = async (text: string) => {
  if (!text) return
  const ok = await copyToClipboard(text)
  showNotification(
    ok
      ? { content: 'copySuccess', type: 'alert-success' }
      : { content: 'copyFailed', type: 'alert-error' },
  )
}
const copyShareLink = async () => {
  if (!hasAddress.value) return
  let link = shareLink.value
  if (!link && shareLinkMasked.value) {
    if (!(await ensureRevealed())) return
    link = shareLink.value
  }
  if (!link) return
  await copyText(link)
}

const qrDataUrl = ref('')
watch(
  shareLink,
  async (link) => {
    if (!link) {
      qrDataUrl.value = ''
      return
    }
    try {
      qrDataUrl.value = await QRCode.toDataURL(link, { margin: 1, width: 352 })
    } catch {
      qrDataUrl.value = ''
    }
  },
  { immediate: true },
)

const fail = (content: string, params?: Record<string, string>) => {
  showNotification({ content, params, type: 'alert-error' })
}

const submit = async () => {
  if (checking.value) return
  const name = form.name.trim()
  if (!name) return fail('serverErrName')
  if (!Number.isInteger(form.port) || form.port < 1 || form.port > 65535)
    return fail('serverErrPort')
  if (props.usedPorts.includes(form.port))
    return fail('serverErrPortUsed', { port: String(form.port) })

  const out: OpenboxServer = {
    id: form.id,
    enabled: form.enabled !== false,
    shareToClient: form.shareToClient !== false,
    name,
    protocol: form.protocol,
    port: form.port,
    address: (form.address || '').trim(),
  }
  if ((form.outbound || '').trim()) out.outbound = (form.outbound || '').trim()
  if (form.protocol === 'shadowsocks') {
    out.method = form.method || 'aes-256-gcm'
    const pw = (form.password || '').trim()
    if (pw) out.password = pw
    else if (passwordStillMasked.value) {
      out.hasPassword = true
      out.passwordMask = passwordMask.value || '****'
    } else return fail('serverErrCredential')
  }
  if (form.protocol === 'vless') {
    out.uuid = (form.uuid || '').trim()
    out.tls = form.tls !== false
  }
  if (form.protocol === 'tuic') {
    out.uuid = (form.uuid || '').trim()
    const pw = (form.password || '').trim()
    if (pw) out.password = pw
    else if (passwordStillMasked.value) {
      out.hasPassword = true
      out.passwordMask = passwordMask.value || '****'
    } else return fail('serverErrCredential')
  }
  if (form.protocol === 'hysteria2') {
    const pw = (form.password || '').trim()
    if (pw) out.password = pw
    else if (passwordStillMasked.value) {
      out.hasPassword = true
      out.passwordMask = passwordMask.value || '****'
    } else return fail('serverErrCredential')
    const ob = (form.obfs || '').trim()
    if (ob) out.obfs = ob
    else if (obfsStillMasked.value) {
      out.hasObfs = true
      out.obfsMask = obfsMask.value || '****'
    } else if (maskedObfs.value && hadPlainObfs.value) {
      out.clearObfs = true
    }
  }
  if (form.protocol === 'mixed') {
    const username = (form.username || '').trim()
    const password = (form.password || '').trim()
    const hasPassword = !!(password || passwordStillMasked.value)
    if ((username && !hasPassword) || (!username && password)) return fail('serverErrMixedAuth')
    if (username) {
      out.username = username
      if (password) out.password = password
      else if (passwordStillMasked.value) {
        out.hasPassword = true
        out.passwordMask = passwordMask.value || '****'
      }
    } else if (maskedPassword.value) {
      out.clearPassword = true
    }
  }
  if (out.uuid !== undefined && !out.uuid) return fail('serverErrCredential')

  const checkEpoch = resetKey.value
  checking.value = true
  try {
    const r = await checkServerPort(out.port, out.id)
    if (checkEpoch !== resetKey.value || !props.modelValue) return
    if (!r.ok) {
      if (r.reason === 'reserved') return fail('serverPortReserved', { port: String(out.port) })
      if (r.reason === 'server') return fail('serverErrPortUsed', { port: String(out.port) })
      if (r.reason === 'listening') return fail('serverPortListening', { port: String(out.port) })
      return fail('serverErrPort')
    }
  } catch (e) {
    if (checkEpoch !== resetKey.value || !props.modelValue) return
    return fail('serverPortCheckFailed', { message: e instanceof Error ? e.message : String(e) })
  } finally {
    if (checkEpoch === resetKey.value) checking.value = false
  }
  emit('saved', out)
  isOpen.value = false
}
</script>
