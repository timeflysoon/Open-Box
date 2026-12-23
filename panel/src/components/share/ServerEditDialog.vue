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
              v-model="form.password"
              class="join-item w-full font-mono"
              :masked="passwordMasked"
              :placeholder="passwordMasked ? passwordMask : form.protocol === 'mixed' ? $t('serverAuthOptional') : ''"
              autocomplete="off"
              @reveal="revealPassword"
            />
            <button
              type="button"
              class="btn btn-sm join-item"
              v-tip="$t('serverGenerate')"
              @click="form.password = newPassword()"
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
              v-model="form.obfs"
              class="join-item w-full font-mono"
              :masked="obfsMasked"
              :placeholder="obfsMasked ? obfsMask : $t('serverObfsPlaceholder')"
              autocomplete="off"
              @reveal="revealObfs"
            />
            <button
              type="button"
              class="btn btn-sm join-item"
              v-tip="$t('serverGenerate')"
              @click="form.obfs = randomPassword(12)"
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
          >{{ $t('serverTlsLabel') }}</label>
        </div>
      </div>

      <p class="text-base-content/60 text-xs">{{ $t(needsTls ? 'serverTlsHint' : form.protocol === 'mixed' ? 'serverMixedHint' : 'serverPlainHint') }}</p>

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
            type="button"
            class="btn btn-sm join-item"
            :disabled="!canShareLink(form) || revealing"
            v-tip="$t('copyLink')"
            @click="copyShareLink"
          >
            <span
              v-if="revealing"
              class="loading loading-spinner loading-xs"
            />
            <ClipboardDocumentIcon
              v-else
              class="h-4 w-4"
            />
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
import { checkServerPort, revealServer, type OpenboxServer, type OpenboxServerProtocol } from '@/api/openbox'
import DialogWrapper from '@/components/common/DialogWrapper.vue'
import OutboundPicker, { type OutboundPickerOptions } from '@/components/common/OutboundPicker.vue'
import PasswordInput from '@/components/common/PasswordInput.vue'
import { copyText as copyToClipboard } from '@/helper/clipboard'
import { showNotification } from '@/helper/notification'
import {
  buildShareLink,
  canShareLink,
  defaultHost,
  hasPlainShareSecret,
  randomPassword,
  randomServerId,
  randomSs2022Key,
  randomUuid,
} from '@/helper/shareLink'
import { ArrowPathIcon, ClipboardDocumentIcon } from '@heroicons/vue/24/outline'
import QRCode from 'qrcode'
import { computed, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'

const props = defineProps<{
  modelValue: boolean
  // 编辑时传入;新建时为 null
  server: OpenboxServer | null
  // 其它服务器占用的端口,用来提示重复
  usedPorts: number[]
  // 出口候选:内置直连 / 拒绝、节点组、单个节点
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
const SS_METHODS = ['aes-256-gcm', 'aes-128-gcm', 'chacha20-ietf-poly1305', '2022-blake3-aes-256-gcm']
// mixed 用 7080:Nikki / OpenClash 用户习惯的那个口(GitHub #7)
const DEFAULT_PORT: Record<OpenboxServerProtocol, number> = { shadowsocks: 8388, vless: 8443, tuic: 8444, hysteria2: 8445, mixed: 7080 }

const { t } = useI18n()
const isOpen = computed({
  get: () => props.modelValue,
  set: (v: boolean) => emit('update:modelValue', v),
})

const blank = (): OpenboxServer => ({
  id: randomServerId(),
  enabled: true,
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
const passwordMasked = ref(false)
const passwordMask = ref('')
const obfsMasked = ref(false)
const obfsMask = ref('')
const revealing = ref(false)
const revealEpoch = ref(0)
// OutboundPicker 的 v-model 要求是 string;没指定出口时存的是 undefined / 空串
const outboundModel = computed({
  get: () => form.outbound || '',
  set: (v: string) => {
    form.outbound = v
  },
})
const checking = ref(false)

watch(
  () => props.modelValue,
  (open) => {
    if (!open) return
    revealEpoch.value += 1
    revealing.value = false
    checking.value = false
    const s = props.server
    if (s) {
      Object.assign(form, blank(), { ...s, password: s.password || '', obfs: s.obfs || '', username: s.username || '', outbound: s.outbound || '' })
      passwordMasked.value = !!(s.hasPassword && !s.password)
      passwordMask.value = s.passwordMask || (s.hasPassword ? '****' : '')
      obfsMasked.value = !!(s.hasObfs && !s.obfs)
      obfsMask.value = s.obfsMask || (s.hasObfs ? '****' : '')
    } else {
      Object.assign(form, blank())
      passwordMasked.value = false
      passwordMask.value = ''
      obfsMasked.value = false
      obfsMask.value = ''
    }
    // 老记录没填过地址的,也按当前页面补上默认值
    if (!form.address) form.address = defaultHost()
  },
)

watch(
  () => form.password,
  (v) => {
    if (v) passwordMasked.value = false
  },
)
watch(
  () => form.obfs,
  (v) => {
    if (v) obfsMasked.value = false
  },
)

type RevealError = { code?: string }
const notifyRevealError = (error: unknown) => {
  const code = (error as RevealError | null)?.code
  if (code === 'SEAL_KEY_MISSING' || code === 'SEAL_KEY_MISMATCH') {
    showNotification({ content: 'serverSecretSealUnavailable', type: 'alert-warning', key: 'server-secret-reveal' })
    return
  }
  showNotification({ content: error instanceof Error ? error.message : String(error), raw: true, type: 'alert-error', key: 'server-secret-reveal' })
}

// 按需调后端 reveal 接口取回明文;失败时提示并保持占位状态
const ensureRevealed = async (wantPassword: boolean, wantObfs: boolean): Promise<boolean> => {
  const s = props.server
  if (!s?.id) return true
  const needPw = wantPassword && passwordMasked.value
  const needOb = wantObfs && obfsMasked.value
  if (!needPw && !needOb) return true
  const epoch = revealEpoch.value
  revealing.value = true
  try {
    const r = await revealServer(s.id)
    if (epoch !== revealEpoch.value) return false
    if (needPw) {
      form.password = r.password || ''
      passwordMasked.value = false
    }
    if (needOb) {
      form.obfs = r.obfs || ''
      obfsMasked.value = false
    }
    return true
  } catch (error) {
    if (epoch === revealEpoch.value) notifyRevealError(error)
    return false
  } finally {
    if (epoch === revealEpoch.value) revealing.value = false
  }
}
const revealPassword = async () => {
  await ensureRevealed(true, false)
}
const revealObfs = async () => {
  await ensureRevealed(false, true)
}

const needsUuid = computed(() => form.protocol === 'vless' || form.protocol === 'tuic')
const needsPassword = computed(() => form.protocol !== 'vless')
const needsTls = computed(() => form.protocol === 'tuic' || form.protocol === 'hysteria2' || (form.protocol === 'vless' && form.tls))

const newPassword = () => (form.protocol === 'shadowsocks' && form.method === '2022-blake3-aes-256-gcm' ? randomSs2022Key() : randomPassword())
const onMethodChange = () => {
  form.password = newPassword()
}
const onProtocolChange = () => {
  // 换协议时端口按协议给个默认值(编辑已有的也一样),凭据保留
  form.port = DEFAULT_PORT[form.protocol]
  passwordMasked.value = false
  obfsMasked.value = false
  if (form.protocol === 'mixed') {
    // 切到 SOCKS5 / HTTP:认证默认关(密码留空),要认证再自己填
    form.username = ''
    form.password = ''
    return
  }
  if (form.protocol === 'shadowsocks' && !form.method) form.method = 'aes-256-gcm'
  if (!form.password) form.password = newPassword()
  if (!form.uuid) form.uuid = randomUuid()
}

const shareLinkMasked = computed(() => {
  if (!props.server) return false
  const needPassword = passwordMasked.value && (form.protocol !== 'mixed' || !!(form.username || '').trim())
  const needObfs = form.protocol === 'hysteria2' && obfsMasked.value
  return needPassword || needObfs
})
const shareLink = computed(() => {
  if (shareLinkMasked.value) return ''
  return hasPlainShareSecret(form) ? buildShareLink(form) : ''
})
const shareLinkPlaceholder = computed(() => {
  if (!(form.address || '').trim()) return t('serverShareLinkNeedAddress')
  if (shareLinkMasked.value) return t('serverShareLinkMasked')
  return shareLink.value || t('serverShareLinkNeedAddress')
})

const copyText = async (text: string) => {
  if (!text) return
  const ok = await copyToClipboard(text)
  showNotification(ok ? { content: 'copySuccess', type: 'alert-success' } : { content: 'copyFailed', type: 'alert-error' })
}

const copyShareLink = async () => {
  if (!(form.address || '').trim()) return
  let link = shareLink.value
  if (!link && shareLinkMasked.value) {
    const ok = await ensureRevealed(true, form.protocol === 'hysteria2')
    if (!ok) return
    link = buildShareLink(form)
  }
  if (!link) return
  await copyText(link)
}

// 节点链接的二维码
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

// 校验失败一律右上角提示(全局统一),不在弹窗里放红字
const fail = (content: string, params?: Record<string, string>) => {
  showNotification({ content, params, type: 'alert-error' })
}

const submit = async () => {
  if (checking.value) return
  const name = form.name.trim()
  if (!name) return fail('serverErrName')
  if (!Number.isInteger(form.port) || form.port < 1 || form.port > 65535) return fail('serverErrPort')
  if (props.usedPorts.includes(form.port)) return fail('serverErrPortUsed', { port: String(form.port) })

  const out: OpenboxServer = {
    id: form.id,
    enabled: form.enabled !== false,
    name,
    protocol: form.protocol,
    port: form.port,
    address: (form.address || '').trim(),
  }
  if ((form.outbound || '').trim()) out.outbound = (form.outbound || '').trim()
  const saved = props.server
  if (form.protocol === 'shadowsocks') {
    out.method = form.method || 'aes-256-gcm'
    const pw = (form.password || '').trim()
    if (pw) out.password = pw
    else if (saved?.hasPassword) {
      out.hasPassword = true
      out.passwordMask = passwordMask.value || saved.passwordMask || '****'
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
    else if (saved?.hasPassword) {
      out.hasPassword = true
      out.passwordMask = passwordMask.value || saved.passwordMask || '****'
    } else return fail('serverErrCredential')
  }
  if (form.protocol === 'hysteria2') {
    const pw = (form.password || '').trim()
    if (pw) out.password = pw
    else if (saved?.hasPassword) {
      out.hasPassword = true
      out.passwordMask = passwordMask.value || saved.passwordMask || '****'
    } else return fail('serverErrCredential')
    const ob = (form.obfs || '').trim()
    if (ob) out.obfs = ob
    else if (obfsMasked.value || (saved?.hasObfs && obfsMask.value)) {
      out.hasObfs = true
      out.obfsMask = obfsMask.value || saved?.obfsMask || '****'
    } else if (saved?.hasObfs) {
      out.clearObfs = true
    }
  }
  if (form.protocol === 'mixed') {
    const username = (form.username || '').trim()
    const password = (form.password || '').trim()
    if (username) {
      out.username = username
      if (password) out.password = password
      else if (saved?.hasPassword) {
        out.hasPassword = true
        out.passwordMask = passwordMask.value || saved.passwordMask || '****'
      } else return fail('serverErrMixedAuth')
    } else if (password) {
      return fail('serverErrMixedAuth')
    } else if (saved?.hasPassword) {
      out.clearPassword = true
    }
  }
  if ((out.password !== undefined && !out.password) || (out.uuid !== undefined && !out.uuid)) return fail('serverErrCredential')

  // 保存前问后端:端口有没有被面板/内核自用、被别的服务器占、被路由器上其它服务监听
  checking.value = true
  try {
    const r = await checkServerPort(out.port, out.id)
    if (!r.ok) {
      if (r.reason === 'reserved') return fail('serverPortReserved', { port: String(out.port) })
      if (r.reason === 'server') return fail('serverErrPortUsed', { port: String(out.port) })
      if (r.reason === 'listening') return fail('serverPortListening', { port: String(out.port) })
      return fail('serverErrPort')
    }
  } catch (e) {
    return fail('serverPortCheckFailed', { message: e instanceof Error ? e.message : String(e) })
  } finally {
    checking.value = false
  }
  emit('saved', out)
  isOpen.value = false
}
</script>
