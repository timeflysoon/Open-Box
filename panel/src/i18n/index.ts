import { LANG } from '@/constant'
import { language, languagePreference, systemLanguage } from '@/store/settings'
import { detectDefaultLanguage } from '@/helper/utils'
import { createI18n } from 'vue-i18n'

// 语言包允许两层嵌套(如 routerKernelChecks.target、apiKeysModules.overview.name,对齐上游),其余都是字符串
type Messages = { [key: string]: string | { [key: string]: string | { [key: string]: string } } }

const LOADERS: Record<LANG, () => Promise<{ default: Messages }>> = {
  [LANG.EN_US]: () => import('./en'),
  [LANG.ZH_CN]: () => import('./zh'),
  [LANG.ZH_TW]: () => import('./zh-tw'),
}

export const i18n = createI18n({
  legacy: false,
  locale: language.value,
  fallbackLocale: LANG.EN_US,
  messages: {},
})

const ensureMessages = async (lang: LANG) => {
  if (i18n.global.availableLocales.includes(lang)) return
  const loader = LOADERS[lang]
  if (!loader) throw new Error(`Unsupported language: ${lang}`)
  i18n.global.setLocaleMessage(lang, (await loader()).default)
}

// 语言包按需加载:加载失败时抛错,由调用方决定如何提示并回退。
export const loadLanguage = async (lang: LANG, remember = true) => {
  await ensureMessages(lang)
  if (lang !== LANG.EN_US) await ensureMessages(LANG.EN_US)
  i18n.global.locale.value = lang
  if (remember) languagePreference.value = lang
}

export const initLanguage = async () => {
  if (typeof window !== 'undefined') {
    window.addEventListener('languagechange', () => {
      systemLanguage.value = detectDefaultLanguage(navigator.language)
      if (languagePreference.value === 'system') {
        void loadLanguage(systemLanguage.value, false).catch(() => {})
      }
    })
  }
  try {
    await loadLanguage(language.value, false)
  } catch {
    await loadLanguage(LANG.EN_US, false)
  }
}
