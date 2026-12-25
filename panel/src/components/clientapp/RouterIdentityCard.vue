<template>
  <!-- 路由器标识:图标 + 名称 + 地区,一行排开,改完自动保存(没有保存按钮) -->
  <div class="card bg-base-100 border-base-300/60 border">
    <div class="app-card-inset flex flex-col gap-3">
      <div class="flex flex-col gap-1">
        <h2 class="text-base font-semibold">{{ $t('serverInfoTitle') }}</h2>
        <p class="text-base-content/60 text-xs leading-relaxed">
          {{ $t('serverInfoDescription') }}
        </p>
      </div>

      <div class="flex flex-wrap items-end gap-2">
        <div class="flex min-w-[14rem] flex-1 items-end gap-2">
          <div class="flex shrink-0 flex-col gap-1">
            <label class="text-xs font-medium">{{ $t('groupIconLabel') }}</label>
            <CountrySelect
              :model-value="form.icon"
              clearable
              globes
              brands
              icon-only
              :fill-name="form.name"
              :placeholder="$t('serverInfoIconNone')"
              :placeholder-flag="defaultIcon"
              @update:model-value="onIcon"
            />
          </div>
          <div class="flex min-w-0 flex-1 flex-col gap-1">
            <label class="text-xs font-medium">{{ $t('serverInfoName') }}</label>
            <input
              v-model="form.name"
              type="text"
              class="input input-sm w-full min-w-0"
              :maxlength="SERVER_INFO_NAME_MAX"
              @change="save"
            />
          </div>
        </div>
        <div class="flex w-full flex-col gap-1 md:w-44">
          <label class="text-xs font-medium">{{ $t('serverInfoRegion') }}</label>
          <CountrySelect
            :model-value="form.region"
            clearable
            :placeholder="regionPlaceholder"
            :placeholder-flag="detected"
            @update:model-value="onRegion"
          />
        </div>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import {
  detectEgressCountry,
  saveServerInfo,
  SERVER_INFO_NAME_MAX,
  type OpenboxClientAppInfo,
} from '@/api/clientApp'
import CountrySelect from '@/components/common/CountrySelect.vue'
import { findBrand } from '@/constant/brands'
import { countryName, findCountry } from '@/constant/countries'
import { iconSvgOf } from '@/helper/iconSvg'
import { showNotification } from '@/helper/notification'
import { DARK_THEME, theme } from '@/store/settings'
import { computed, onMounted, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'

const props = defineProps<{ info: OpenboxClientAppInfo }>()
const emit = defineEmits<{ saved: [profile: Awaited<ReturnType<typeof saveServerInfo>>] }>()
const { t, locale } = useI18n()

const DAY = 24 * 3600 * 1000
const DEFAULT_ICONS = ['brand:openbox', 'brand:openbox-light']

const defaultName = computed(() => props.info.serverInfoDefaults.name || 'Open-Box')
// 没选图标时 App 画 Open-Box 标志;占位处也显示它。暗色主题用浅色版,否则黑图标在深底上看不见
const defaultIcon = computed(() =>
  findBrand('brand:openbox')
    ? theme.value === DARK_THEME
      ? 'brand:openbox-light'
      : 'brand:openbox'
    : '',
)

const form = reactive({
  name: props.info.serverInfo.name || defaultName.value,
  icon: props.info.serverInfo.icon || '',
  region: props.info.serverInfo.region || '',
})

// 最近一次保存成功的值:保存失败时退回它
let last = { ...form }

const detected = ref(props.info.egressCountry?.country || '')
const detecting = ref(false)

const countryLabel = (code: string) => {
  const c = findCountry(code)
  return c ? countryName(c, locale.value) : code
}

const regionPlaceholder = computed(() => {
  if (detecting.value) return t('serverInfoRegionAutoDetecting')
  if (detected.value)
    return t('serverInfoRegionAutoDetected', { name: countryLabel(detected.value) })
  return t('serverInfoRegionAuto')
})

const errorMessage = (error: unknown) => (error instanceof Error ? error.message : String(error))

const detect = async (force: boolean) => {
  const known = props.info.egressCountry
  if (!force && known && Date.now() - known.at < DAY) return
  detecting.value = true
  try {
    const r = await detectEgressCountry()
    if (r.country) detected.value = r.country
  } catch {
    // 判不出来就继续显示「自动(按出口 IP)」
  } finally {
    detecting.value = false
  }
}

let chain: Promise<void> = Promise.resolve()
// 保存序号:只有最后一次保存的成败会提示 / 回滚,排队时被更新的保存取代就直接不发(对齐上游)
let saveSeq = 0

const doSave = async (seq: number) => {
  const name = form.name.trim() || defaultName.value
  form.name = name
  const icon = form.icon.trim()
  const region = form.region.trim().toUpperCase()
  try {
    // 图标要跟着一起交给 App(App 不带图标素材):每次保存都重新解析一份 SVG
    const iconSvg = icon ? await iconSvgOf(icon) : ''
    const profile = await saveServerInfo({
      name: name === defaultName.value ? '' : name,
      icon,
      iconSvg,
      region,
    })
    last = { name, icon, region }
    if (seq !== saveSeq) return
    emit('saved', profile)
    showNotification({ content: 'serverInfoSaved', type: 'alert-success' })
    if (!region && !detected.value) void detect(true)
  } catch (error) {
    if (seq !== saveSeq) return
    Object.assign(form, last)
    showNotification({
      content: 'routingSaveFailed',
      params: { message: errorMessage(error) },
      type: 'alert-error',
    })
  }
}

const save = () => {
  const seq = ++saveSeq
  chain = chain.then(() => (seq === saveSeq ? doSave(seq) : undefined))
}

const onIcon = (value: string) => {
  form.icon = DEFAULT_ICONS.includes(value) ? '' : value
  save()
}

const onRegion = (value: string) => {
  form.region = value
  save()
}

onMounted(() => {
  if (!form.region) void detect(false)
})
</script>
