<template>
  <!-- 地区分流:紧凑列表(拖动排序 / 编辑 / 删除),细节在编辑弹窗里。每次操作整份保存,不用重启内核 -->
  <div class="bg-transparent">
    <div class="card-body gap-3 p-4 text-sm">
      <div class="flex flex-col gap-1">
        <div class="flex flex-wrap items-center justify-between gap-2">
          <div class="flex items-center gap-2">
            <h2 class="text-base font-semibold">{{ $t('shareRegionsTitle') }}</h2>
          </div>
          <div class="app-inline-gap flex shrink-0 items-center">
            <button
              type="button"
              class="btn btn-ghost btn-square btn-sm"
              :disabled="saving"
              :aria-label="$t('shareRegionsRestore')"
              v-tip="$t('shareRegionsRestore')"
              @click="reset"
            >
              <ArrowUturnLeftIcon class="h-4 w-4" />
            </button>
            <button
              type="button"
              class="btn btn-primary btn-sm btn-square"
              :disabled="saving || list.length >= SHARE_REGION_LIMITS.groups"
              :aria-label="$t('shareRegionsAdd')"
              v-tip="
                list.length >= SHARE_REGION_LIMITS.groups
                  ? $t('shareRegionsMax', { max: SHARE_REGION_LIMITS.groups })
                  : $t('shareRegionsAdd')
              "
              @click="openEdit(null)"
            >
              <PlusIcon class="h-4 w-4" />
            </button>
          </div>
        </div>
        <p class="text-base-content/60 text-xs leading-relaxed">
          {{ $t('shareRegionsDescription') }}
        </p>
      </div>

      <Draggable
        v-model="list"
        :animation="150"
        :force-fallback="true"
        :fallback-on-body="true"
        handle=".drag-handle"
        ghost-class="opacity-40"
        item-key="id"
        class="divide-base-content/10 divide-y"
        @end="persist([...list])"
      >
        <template #item="{ element }">
          <div class="flex items-center gap-2 py-2 first:pt-0 last:pb-0">
            <Bars3Icon class="drag-handle text-base-content/40 h-4 w-4 shrink-0 cursor-move" />
            <div class="flex min-w-0 flex-1 flex-col gap-0.5">
              <div class="flex min-w-0 flex-wrap items-center gap-2">
                <span class="truncate">{{ groupName(element) }}</span>
                <span
                  v-if="element.default"
                  class="badge badge-sm"
                >
                  {{ $t('shareRegionsDefaultBadge') }}
                </span>
              </div>
              <span
                v-if="element.description"
                class="text-base-content/60 truncate text-xs"
              >
                {{ element.description }}
              </span>
              <div
                class="text-base-content/60 flex flex-wrap items-center gap-x-3 gap-y-0.5 text-xs"
              >
                <span
                  v-if="summary(element)"
                  class="flex min-w-0 items-center gap-1"
                >
                  <CountryFlag
                    v-for="c in element.regions.slice(0, 4)"
                    :key="c"
                    :code="c"
                    :size="14"
                    :title="regionName(c)"
                  />
                  <span class="truncate">{{ summary(element) }}</span>
                </span>
                <span>{{ $t('shareRegionsRuleCount', { count: element.rules.length }) }}</span>
                <span>{{
                  $t('shareRegionsCatchAllSummary', { action: actionText(element.catchAll) })
                }}</span>
              </div>
            </div>
            <button
              type="button"
              class="btn btn-ghost btn-square btn-xs"
              :aria-label="$t('edit')"
              v-tip="$t('edit')"
              @click="openEdit(element)"
            >
              <PencilSquareIcon class="h-4 w-4" />
            </button>
            <button
              type="button"
              class="btn btn-ghost btn-square btn-xs hover:text-error"
              :aria-label="$t('delete')"
              v-tip="$t('delete')"
              @click="remove(element)"
            >
              <TrashIcon class="h-4 w-4" />
            </button>
          </div>
        </template>
      </Draggable>

      <ShareRegionEditDialog
        v-model="dialogOpen"
        :group="editing"
        :groups="list"
        :defaults="info.defaultShareRegions"
        :lan-subnets="info.lanSubnets"
        :saving="saving"
        @saved="onDialogSaved"
      />
    </div>
  </div>
</template>

<script setup lang="ts">
import {
  saveShareRegions,
  SHARE_REGION_LIMITS,
  type OpenboxClientAppInfo,
  type OpenboxShareRegionGroup,
} from '@/api/clientApp'
import ShareRegionEditDialog from '@/components/clientapp/ShareRegionEditDialog.vue'
import CountryFlag from '@/components/common/CountryFlag.vue'
import { confirm } from '@/composables/confirm'
import { countryName, findCountry } from '@/constant/countries'
import { showNotification } from '@/helper/notification'
import {
  ArrowUturnLeftIcon,
  Bars3Icon,
  PencilSquareIcon,
  PlusIcon,
  TrashIcon,
} from '@heroicons/vue/24/outline'
import { ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import Draggable from 'vuedraggable'

const props = defineProps<{ info: OpenboxClientAppInfo }>()
const emit = defineEmits<{ saved: [] }>()

const { t, locale } = useI18n()

const clone = <T,>(value: T): T => JSON.parse(JSON.stringify(value)) as T

const list = ref<OpenboxShareRegionGroup[]>([])
const saving = ref(false)
const dialogOpen = ref(false)
const editing = ref<OpenboxShareRegionGroup | null>(null)

watch(
  () => props.info,
  (info) => {
    list.value = clone(info.shareRegions)
  },
  { immediate: true },
)

const errorMessage = (error: unknown) => (error instanceof Error ? error.message : String(error))

const groupName = (g: OpenboxShareRegionGroup) => g.name || g.id

const regionName = (code: string) => {
  const c = findCountry(code)
  return c ? countryName(c, locale.value) : code
}

const summary = (g: OpenboxShareRegionGroup) => {
  if (!g.regions.length) return g.default ? t('shareRegionsOtherRegions') : ''
  const names = g.regions.map(regionName).join('、')
  return g.regionMatch === 'outside' ? t('shareRegionsOutsideSummary', { regions: names }) : names
}

const actionText = (action: string) =>
  t(action === 'proxy' ? 'shareRegionsActionProxy' : 'shareRegionsActionDirect')

// ---- 校验(和后端 engine/share-regions.mjs 同一套规则,后端才是权威)----

type Problem = { content: string; params?: Record<string, string> }

const validate = (groups: OpenboxShareRegionGroup[]): Problem | null => {
  const claimed = new Map<string, string>()
  for (const g of groups) {
    if (!g.name) return { content: 'shareRegionsErrName' }
    if (g.regionMatch === 'outside') {
      if (!g.regions.length) return { content: 'shareRegionsErrOutsideEmpty' }
      continue
    }
    for (const r of g.regions) {
      const other = claimed.get(r)
      if (other) return { content: 'shareRegionsErrRegionTaken', params: { region: r } }
      claimed.set(r, g.id)
    }
  }
  return null
}

// ---- 保存 ----

// 和后端 / 上游同一个判断:两边的键按字典序排好再比,免得只是字段顺序不同就算「改过」。
// 改回默认三组时提交空数组(后端把它当「没改过」,面板也就不用再显示「恢复默认」了)。
const canonical = (value: unknown): unknown => {
  if (Array.isArray(value)) return value.map(canonical)
  if (value && typeof value === 'object') {
    return Object.fromEntries(
      Object.entries(value as Record<string, unknown>)
        .sort(([a], [b]) => a.localeCompare(b))
        .map(([k, v]) => [k, canonical(v)]),
    )
  }
  return value
}
const isDefaultList = (groups: OpenboxShareRegionGroup[]) =>
  JSON.stringify(canonical(groups)) === JSON.stringify(canonical(props.info.defaultShareRegions))

const persist = async (groups: OpenboxShareRegionGroup[]): Promise<boolean> => {
  saving.value = true
  try {
    const saved = await saveShareRegions(isDefaultList(groups) ? [] : groups)
    // 以服务器返回的为准(档案里的 shareRegions 不在 OpenboxProfile 的类型里,这里按形状取):
    // 提交空数组时回来的是默认三组
    const next = (saved as unknown as { shareRegions?: OpenboxShareRegionGroup[] }).shareRegions
    list.value = next?.length ? clone(next) : clone(props.info.defaultShareRegions)
    showNotification({ content: 'shareRegionsSaved', type: 'alert-success' })
    emit('saved')
    return true
  } catch (error) {
    // 后端校验不过时回的是英文原因,原样给出来;列表退回服务器上的样子
    list.value = clone(props.info.shareRegions)
    showNotification({
      content: 'routingSaveFailed',
      params: { message: errorMessage(error) },
      type: 'alert-error',
    })
    return false
  } finally {
    saving.value = false
  }
}

const openEdit = (g: OpenboxShareRegionGroup | null) => {
  editing.value = g ? clone(g) : null
  dialogOpen.value = true
}

const onDialogSaved = async (group: OpenboxShareRegionGroup) => {
  // 新组设成默认时,把别的组的默认标记摘掉
  const others = list.value.map((g) => {
    if (!group.default || !g.default || g.id === group.id) return g
    const copy = { ...g }
    delete copy.default
    return copy
  })
  const next = others.some((g) => g.id === group.id)
    ? others.map((g) => (g.id === group.id ? group : g))
    : [...others, group]
  const problem = validate(next)
  if (problem) {
    showNotification({ content: problem.content, params: problem.params, type: 'alert-error' })
    return
  }
  if (await persist(next)) dialogOpen.value = false
}

const remove = async (g: OpenboxShareRegionGroup) => {
  if (g.default) {
    showNotification({ content: 'shareRegionsDeleteDefault', type: 'alert-warning' })
    return
  }
  if (!(await confirm({ message: t('shareRegionsDeleteConfirm', { name: groupName(g) }) }))) return
  await persist(list.value.filter((x) => x.id !== g.id))
}

const reset = async () => {
  // 手里的列表已经等于默认三组就不用再恢复(只看列表,不看 shareRegionsCustomized,与上游一致)
  if (isDefaultList(list.value)) {
    showNotification({ content: 'shareRegionsAlreadyDefault', type: 'alert-info' })
    return
  }
  if (!(await confirm({ message: t('shareRegionsRestoreConfirm') }))) return
  await persist([])
}
</script>
