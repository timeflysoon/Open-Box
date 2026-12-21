// 把「图标代码」还原成 SVG 原文,给路由器标识用(serverInfo.iconSvg)。
//
// 为什么要这一步:Open-Box App 自己不带图标素材,面板保存路由器标识时要把图标本身
// 一起交上去(字段 serverInfo.iconSvg),App 才画得出来。上游面板一直是这么做的
// (v0.1.462 的 gv(icon)、v0.1.509 的 xdMetricForRemoteN2n 都是同一个意思):
// 换了图标就重新解析一份新的 SVG,不能沿用旧的那份。
//
// 四种图标代码各有来源,和 CountryFlag.vue 渲染时用的是同一批素材:
//   brand:xxx  公司标识:彩色标识是独立 SVG 资源(按 URL 取原文);单色标识只有 path + hex,现拼一个
//   XX         两位国家代码:国旗 svg(编译期登记成 URL,这里按 URL 取原文)
//   globe:xxx  彩色地球
//   misc:xxx   「其他」那一栏的通用图标
// 认不出来、取不到、取到的不是 svg 一律回空串(后端也允许 iconSvg 为空)。

import { BRAND_PREFIX, brandAssetUrl, findBrand } from '@/constant/brands'
import { isGlobeIcon } from '@/constant/countries'
import { MISC_PREFIX, isMiscIcon } from '@/constant/misc-icons'

const FLAG_URL = import.meta.glob<string>('../assets/flags/*.svg', {
  eager: true,
  query: '?url',
  import: 'default',
})
const GLOBE_URL = import.meta.glob<string>('../assets/globes/*.svg', {
  eager: true,
  query: '?url',
  import: 'default',
})
const MISC_URL = import.meta.glob<string>('../assets/misc/*.svg', {
  eager: true,
  query: '?url',
  import: 'default',
})

const FLAG_CODE = /^[A-Za-z]{2}$/

// 单色标识拼成 24×24 的一整段 svg,品牌色照搬(和 CountryFlag 里画的一样)
const monoSvg = (path: string, hex: string) =>
  `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><path fill="${hex || '#000000'}" d="${path}"/></svg>`

const urlOf = (code: string) => {
  const value = String(code || '').trim()
  if (!value) return ''
  if (isGlobeIcon(value))
    return GLOBE_URL[`../assets/globes/${value.slice('globe:'.length).toLowerCase()}.svg`] || ''
  if (isMiscIcon(value))
    return MISC_URL[`../assets/misc/${value.slice(MISC_PREFIX.length).toLowerCase()}.svg`] || ''
  if (FLAG_CODE.test(value)) return FLAG_URL[`../assets/flags/${value.toLowerCase()}.svg`] || ''
  if (value.startsWith(BRAND_PREFIX)) return brandAssetUrl(findBrand(value))
  return ''
}

const fetchSvg = async (url: string): Promise<string> => {
  if (!url) return ''
  try {
    const res = await fetch(url)
    const text = res.ok ? (await res.text()).trim() : ''
    return text.startsWith('<svg') ? text : ''
  } catch {
    return ''
  }
}

// 图标代码 → SVG 原文;空代码或认不出来回空串
export const iconSvgOf = async (code: string): Promise<string> => {
  const value = String(code || '').trim()
  if (!value) return ''
  const brand = value.startsWith(BRAND_PREFIX) ? findBrand(value) : undefined
  if (brand) {
    if (brand.path) return monoSvg(brand.path, brand.hex || '')
    return fetchSvg(brandAssetUrl(brand))
  }
  return fetchSvg(urlOf(value))
}
