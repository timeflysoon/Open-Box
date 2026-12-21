<template>
  <!-- DNS 劫持方式 + FakeIP。改动写进档案,保存后直接生效(接管 / 还原 dnsmasq 由后台自动处理)。 -->
  <div class="card bg-base-100 border-base-300/60 border">
    <div class="card-body gap-3 p-4 text-sm">
      <div class="flex items-center justify-between gap-2">
        <h2 class="text-base font-semibold">{{ $t('dnsModeTitle') }}（{{ $t('dnsModePort', { port: listenPortText }) }}）</h2>
        <select
          class="select select-sm w-40 shrink-0"
          :value="mode"
          :disabled="saving"
          @change="onChange"
        >
          <option
            v-if="dnsmasqAvailable"
            value="dnsmasq"
          >
            {{ $t('dnsModeDnsmasq') }}
          </option>
          <option value="hijack">{{ $t('dnsModeHijack') }}</option>
          <option value="off">{{ $t('dnsModeOff') }}</option>
        </select>
      </div>
      <p class="text-base-content/50 text-xs">{{ $t(NOTE_KEY[mode]) }}</p>
      <!-- 内核 DNS 入站三种模式都开:局域网里的 AdGuard Home / Pi-hole 把上游指到这里就能用分流解析 -->
      <p class="text-base-content/50 text-xs">{{ $t('dnsModeUpstreamHint', { addr: kernelDnsAddr }) }}</p>
      <!-- FakeIP 与「监听 53 端口」都归到一根分隔线下面的一组(上游 v0.1.488 的结构:外层
           flex-col gap-3 + 顶部一条 border-t,FakeIP 在前、监听 53 在后),这样两个开关同时出现时
           只有一条分隔线,而不是各画一条 -->
      <div
        v-if="mode !== 'off'"
        class="border-base-300/60 app-card-gap flex flex-col border-t pt-[var(--app-card-space)]"
      >
        <!-- FakeIP:走代理的域名不在本地解析,内核发占位地址,连接时把域名交给选中的节点 -->
        <div class="flex items-start gap-3">
          <input
            type="checkbox"
            class="toggle toggle-sm mt-0.5 cursor-pointer"
            :aria-label="$t('dnsFakeIpTitle')"
            :checked="fakeIp"
            :disabled="saving"
            @change="onFakeIp"
          >
          <span class="flex flex-col gap-1">
            <span>{{ $t('dnsFakeIpTitle') }}</span>
            <span class="text-base-content/50 text-xs">{{ $t('dnsFakeIpNote') }}</span>
          </span>
        </div>
        <!-- FakeIP 网段:留空用内核默认(sing-box 198.19.0.0/16,Mihomo 198.18.0.0/16);和本机别的 TUN / 虚拟网卡冲突时改这里 -->
        <div
          class="flex flex-col gap-1"
          :class="!fakeIp && 'opacity-50'"
        >
          <div class="flex flex-wrap items-center gap-2">
            <label
              class="text-xs font-medium"
              for="dns-fake-ip-range"
            >{{ $t('dnsFakeIpRangeLabel') }}</label>
            <input
              id="dns-fake-ip-range"
              v-model="rangeInput"
              type="text"
              class="input input-sm w-44 font-mono"
              :placeholder="defaultRange"
              :disabled="saving || !fakeIp"
              @keyup.enter="saveRange"
            >
            <button
              type="button"
              class="btn btn-sm btn-primary"
              :disabled="saving || !fakeIp || !rangeDirty"
              @click="saveRange"
            >
              {{ $t('dnsFakeIpRangeSave') }}
            </button>
            <button
              v-if="rangeCurrent !== ''"
              type="button"
              class="btn btn-sm btn-ghost"
              :disabled="saving || !fakeIp"
              @click="resetRange"
            >
              {{ $t('dnsFakeIpRangeReset') }}
            </button>
          </div>
          <p class="text-base-content/50 text-xs">
            {{ $t('dnsFakeIpRangeNote', { defaultRange }) }}
          </p>
        </div>
      </div>
      <!-- 监听 53 端口:只有 systemd 部署能选(容器一直监听,openwrt 的 53 归 dnsmasq);开了以后旁路由终端可直接把本机 IP 设为 DNS -->
      <div
        v-if="platform === 'systemd'"
        class="border-base-300/60 flex items-start gap-3 border-t pt-[var(--app-card-space)]"
      >
        <input
          type="checkbox"
          class="toggle toggle-sm mt-0.5 cursor-pointer"
          :aria-label="$t('dnsListen53Title')"
          :checked="listen53"
          :disabled="saving"
          @change="onListen53"
        >
        <span class="flex flex-col gap-1">
          <span>{{ $t('dnsListen53Title') }}</span>
          <span class="text-base-content/50 text-xs">{{ $t('dnsListen53Note') }}</span>
        </span>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import type { OpenboxDnsMode, OpenboxProfile } from '@/api/openbox'
import { refreshServiceStatus, serviceStatus } from '@/composables/kernelService'
import { showNotification } from '@/helper/notification'
import { computed, onMounted, ref, watch } from 'vue'

const props = defineProps<{
  profile: OpenboxProfile
  patchProfile: (patch: Record<string, unknown>) => Promise<OpenboxProfile>
}>()

const NOTE_KEY: Record<OpenboxDnsMode, string> = {
  dnsmasq: 'dnsModeDnsmasqNote',
  hijack: 'dnsModeHijackNote',
  off: 'dnsModeOffNote',
}
const saving = ref(false)
// 跑在 systemd 系统上时没有 dnsmasq 可转发:隐藏这一项,档案里写着 dnsmasq 的按防火墙劫持显示
// 当前内核决定 FakeIP 的默认网段(Mihomo 与 sing-box 的缺省池不同),切换后要重选
const platform = computed(() => serviceStatus.value?.platform ?? 'openwrt')
const kernel = computed(() => serviceStatus.value?.core.kernel ?? 'sing-box')
onMounted(() => {
  if (!serviceStatus.value) void refreshServiceStatus()
})
// 「DNSmasq 转发」只在 OpenWrt 上有:dnsmasq 是 OpenWrt 的解析器;systemd 主机、容器(53 归内核)和
// 开发机(platform 读不到)都没有可接管的 dnsmasq。对齐上游 v0.1.488:上游在这三种情况下都不给这个选项。
const dnsmasqAvailable = computed(() => platform.value === 'openwrt')
const mode = computed<OpenboxDnsMode>(() => {
  const current = props.profile.dns?.mode ?? 'dnsmasq'
  return !dnsmasqAvailable.value && current === 'dnsmasq' ? 'hijack' : current
})
const fakeIp = computed(() => props.profile.dns?.fakeIpForProxy === true)
// 面板就在路由器上,当前打开面板的主机名就是路由器地址
const KERNEL_DNS_PORT = 7853
const kernelDnsAddr = `${location.hostname}:${KERNEL_DNS_PORT}`
// 标题里的 DNS 端口:容器一直同时监听 53 / 7853,systemd 在打开「监听 53 端口」后也是,其余只有 7853
const listen53 = computed(() => props.profile.dns?.listen53 === true)
const listenPortText = computed(() =>
  platform.value === 'container' || (platform.value === 'systemd' && listen53.value) ? `53 / ${KERNEL_DNS_PORT}` : String(KERNEL_DNS_PORT),
)

const save = async (patch: Record<string, unknown>) => {
  saving.value = true
  try {
    await props.patchProfile({ dns: patch })
    showNotification({ content: 'dnsModeSaved', type: 'alert-success' })
  } catch (err) {
    showNotification({ content: 'routingSaveFailed', params: { message: err instanceof Error ? err.message : String(err) }, type: 'alert-error' })
  } finally {
    saving.value = false
  }
}

const onFakeIp = (event: Event) => save({ fakeIpForProxy: (event.target as HTMLInputElement).checked })
const onListen53 = async (event: Event) => {
  const target = event.target as HTMLInputElement
  const next = target.checked
  const prev = props.profile.dns?.listen53 === true
  saving.value = true
  try {
    await props.patchProfile({ dns: { listen53: next } })
    showNotification({ content: 'dnsModeSaved', key: 'dns-listen53', type: 'alert-success' })
  } catch (err) {
    target.checked = prev
    showNotification({
      content: 'routingSaveFailed',
      params: { message: err instanceof Error ? err.message : String(err) },
      key: 'dns-listen53',
      type: 'alert-error',
      timeout: 10000,
    })
  } finally {
    saving.value = false
  }
}

// FakeIP 网段:留空 = 用内核默认。档案里存的是用户改过的值(与默认值相同时存空串,和上游一样)。
const defaultRange = computed(() => (kernel.value === 'mihomo' ? '198.18.0.0/16' : '198.19.0.0/16'))
const rangeCurrent = computed(() => (props.profile.dns?.fakeIpRange ?? '').trim())
const rangeValue = computed(() => rangeCurrent.value || defaultRange.value)
const rangeInput = ref(rangeValue.value)
watch(rangeValue, (next, prev) => {
  // 输入框还是旧值(或空)时才跟随档案刷新,不覆盖用户正在改的内容
  if (rangeInput.value.trim() === (prev ?? '')) rangeInput.value = next
})
const rangeDirty = computed(() => {
  const value = rangeInput.value.trim()
  return value === '' ? rangeCurrent.value !== '' : value !== rangeValue.value
})

// 与上游同一口径:IPv4 CIDR、每段 0~255、掩码 /15~/24;留空也算合法(回到默认)
const validRange = (value: string) => {
  if (value === '') return true
  const m = /^(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})\/(\d{1,2})$/.exec(value)
  if (!m) return false
  for (let i = 1; i <= 4; i++) if (Number(m[i]) > 255) return false
  const bits = Number(m[5])
  return bits >= 15 && bits <= 24
}

const saveRange = async () => {
  const value = rangeInput.value.trim()
  if (!validRange(value)) {
    showNotification({ content: 'dnsFakeIpRangeInvalid', key: 'dns-fakeip-range', type: 'alert-error' })
    return
  }
  // 填的就是默认值 → 存空串,老档案与上游面板一致
  const next = value === defaultRange.value ? '' : value
  saving.value = true
  try {
    const profile = await props.patchProfile({ dns: { fakeIpRange: next } })
    rangeInput.value = (profile.dns?.fakeIpRange ?? '').trim() || defaultRange.value
    showNotification({ content: 'dnsModeSaved', key: 'dns-fakeip-range', type: 'alert-success' })
  } catch (err) {
    showNotification({
      content: 'routingSaveFailed',
      params: { message: err instanceof Error ? err.message : String(err) },
      key: 'dns-fakeip-range',
      type: 'alert-error',
    })
  } finally {
    saving.value = false
  }
}

const resetRange = () => {
  if (!fakeIp.value || saving.value || rangeCurrent.value === '') return
  rangeInput.value = defaultRange.value
  return saveRange()
}

const onChange = (event: Event) => {
  const next = (event.target as HTMLSelectElement).value as OpenboxDnsMode
  if (next === mode.value) return
  return save({ mode: next })
}
</script>
