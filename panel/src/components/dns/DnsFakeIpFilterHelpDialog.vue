<template>
  <!-- 不进 FakeIP 的域名 · 模式与语法说明。排版与「带宽测试」帮助弹窗一致:
       顶部灰底摘要(首行加粗)、分节说明、示例放在灰底圆角块里。 -->
  <DialogWrapper
    v-model="open"
    :title="$t('dnsFakeIpFilterTitle')"
    box-class="max-w-xl"
    content-class="text-sm leading-relaxed"
    header-class="pr-10!"
  >
    <template #footer>
      <button
        type="button"
        class="btn btn-sm"
        @click="open = false"
      >
        {{ $t('close') }}
      </button>
    </template>
    <div class="space-y-[var(--app-card-space)]">
      <div class="app-card-inset bg-base-200 space-y-1 rounded-lg">
        <p class="font-semibold">{{ $t('dnsFakeIpFilterDescription') }}</p>
        <p class="text-base-content/75 text-xs">{{ $t('dnsFakeIpFilterHelpRelation') }}</p>
      </div>

      <section
        v-for="section in sections"
        :key="section.mode"
        class="space-y-2"
      >
        <div class="space-y-1">
          <h3 class="font-semibold">{{ $t(section.titleKey) }}</h3>
          <ul class="text-base-content/75 list-disc space-y-1 pl-4">
            <li
              v-for="(point, i) in section.points"
              :key="i"
            >
              {{ point }}
            </li>
          </ul>
        </div>
        <div class="app-card-inset bg-base-200 rounded-lg">
          <h3 class="mb-1 font-semibold">{{ $t('dnsFakeIpFilterHelpExampleHeading') }}</h3>
          <pre class="font-mono text-xs leading-5 whitespace-pre-wrap break-all">{{ section.example.join('\n') }}</pre>
        </div>
      </section>
    </div>
  </DialogWrapper>
</template>

<script setup lang="ts">
import DialogWrapper from '@/components/common/DialogWrapper.vue'
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'

const open = defineModel<boolean>({ required: true })
const { t } = useI18n()

type Mode = 'blacklist' | 'whitelist' | 'rule'
const MODES: Mode[] = ['blacklist', 'whitelist', 'rule']
const TITLE_KEYS: Record<Mode, string> = {
  blacklist: 'dnsFakeIpFilterModeBlacklist',
  whitelist: 'dnsFakeIpFilterModeWhitelist',
  rule: 'dnsFakeIpFilterModeRule',
}
// 说明里的条目沿用卡片原有文案:模式提示作第一条，其余从「# 注释」逐行拆成要点。
const LIST_EXAMPLE = ['+.lan', '+.local', 'time.*.com', '*.xboxlive.com', 'example.com']
const RULE_EXAMPLE = [
  'DOMAIN,www.example.com,real-ip',
  'DOMAIN-SUFFIX,example.com,real-ip',
  'DOMAIN-KEYWORD,stun,real-ip',
  'DOMAIN-REGEX,^a{2,3}\\.example$,real-ip',
  'RULE-SET,my-list,real-ip',
]
const splitHint = (text: string) =>
  text
    .split('\n')
    .map((line) => line.replace(/^#\s?/, '').trim())
    .filter(Boolean)

const sections = computed(() => {
  const pointsOf = (mode: Mode) => [
    t(`dnsFakeIpFilterModeHint_${mode}`),
    ...splitHint(t(mode === 'rule' ? 'dnsFakeIpFilterHint' : `dnsFakeIpFilterHint_${mode}`)),
  ]
  return MODES.map((mode) => ({
    mode,
    titleKey: TITLE_KEYS[mode],
    points: pointsOf(mode),
    example: mode === 'rule' ? RULE_EXAMPLE : LIST_EXAMPLE,
  }))
})
</script>
