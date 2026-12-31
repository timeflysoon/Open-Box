<template>
  <div class="flex h-full min-h-0 flex-col overflow-hidden">
    <div class="min-h-0 flex-1 overflow-x-hidden overflow-y-auto">
      <div
        class="flex flex-col app-page-content app-card-gap"
        :style="padding"
      >
        <!-- 分流设置 = 站点集列表(含系统兜底的「其他」):一条流量走哪,只由站点集的顺序 +
             它在代理页选中的线路决定。测速地址、IPv6 这些内核参数在「内核设置」页。 -->
        <div
          v-if="loading"
          class="flex justify-center py-14"
        >
          <span class="loading loading-spinner loading-md" />
        </div>

        <RoutingPoliciesCard
          v-else-if="profile"
          ref="policiesCard"
          :profile="profile"
          :patch-profile="patchProfile"
        />
      </div>
    </div>

    <!-- 「添加站点集」放顶部页签栏右上角,和订阅管理/节点管理的新增按钮同一个位置、同一种样式 -->
    <Teleport
      defer
      to="#settings-header-actions"
    >
      <button
        v-if="profile"
        type="button"
        class="btn btn-sm btn-square"
        :disabled="resetting"
        v-tip="$t('routingResetDefaults')"
        :aria-label="$t('routingResetDefaults')"
        @click="showReset = true"
      >
        <span
          v-if="resetting"
          class="loading loading-spinner loading-xs"
        />
        <ArrowUturnLeftIcon
          v-else
          class="h-4 w-4"
        />
      </button>
      <button
        v-if="profile"
        type="button"
        class="btn btn-primary btn-sm btn-square"
        v-tip="$t('routingPolicyAdd')"
        :aria-label="$t('routingPolicyAdd')"
        @click="policiesCard?.openEditor(null)"
      >
        <PlusIcon class="h-4 w-4" />
      </button>
    </Teleport>

    <!-- 恢复默认会覆盖已设定的规则，先确认一次。用弹窗而不是浏览器原生的 confirm：
         原生弹窗在手机上样式不可控，和其他确认弹窗也不一致(上游同样用弹窗)。 -->
    <DialogWrapper
      v-model="showReset"
      :title="$t('routingResetDefaults')"
    >
      <div class="flex flex-col gap-3">
        <p class="text-sm">
          {{ $t('routingResetDefaultsConfirm') }}
        </p>
      </div>
      <template #footer>
        <button
          type="button"
          class="btn btn-sm"
          @click="showReset = false"
        >
          {{ $t('cancel') }}
        </button>
        <button
          type="button"
          class="btn btn-sm btn-error"
          :disabled="resetting"
          @click="resetDefaults"
        >
          <span
            v-if="resetting"
            class="loading loading-spinner loading-xs"
          />
          {{ $t('confirm') }}
        </button>
      </template>
    </DialogWrapper>
  </div>
</template>

<script setup lang="ts">
import type { OpenboxProfile } from '@/api/openbox'
import { fetchDefaultRouting, fetchProfile, saveProfile } from '@/api/openbox'
import DialogWrapper from '@/components/common/DialogWrapper.vue'
import RoutingPoliciesCard from '@/components/routing/RoutingPoliciesCard.vue'
import { usePaddingForViews } from '@/composables/paddingViews'
import { showNotification } from '@/helper/notification'
import { ArrowUturnLeftIcon, PlusIcon } from '@heroicons/vue/24/outline'
import { onMounted, ref, useTemplateRef } from 'vue'
import { useI18n } from 'vue-i18n'

const { padding } = usePaddingForViews({
  offsetTop: 0,
  offsetBottom: 0,
})
const { t } = useI18n()

const profile = ref<OpenboxProfile | null>(null)
const loading = ref(true)
const policiesCard = useTemplateRef('policiesCard')

const load = async () => {
  loading.value = true
  try {
    profile.value = await fetchProfile()
  } catch (error) {
    showNotification({
      content: 'routingLoadFailed',
      params: { message: error instanceof Error ? error.message : String(error) },
      type: 'alert-error',
    })
  } finally {
    loading.value = false
  }
}

onMounted(load)

// 站点集卡片的所有改动都经这里写档案:成功后用服务端返回的新档案刷新,失败原样抛给卡片提示。
// 保存到这里就结束了——要生效去内核页重启内核,那里会用当前档案重新生成并应用配置。
const patchProfile = async (patch: Record<string, unknown>): Promise<OpenboxProfile> => {
  const routing = patch.routing as Record<string, unknown> | undefined
  const revision = profile.value?.routingRevision
  if (routing?.policyOrder && !revision) throw new Error(t('routingEditConflict'))
  const body =
    routing && revision && !routing.policyOrder
      ? { ...patch, routing: { ...routing, expectedRevision: revision } }
      : patch
  try {
    const updated = await saveProfile(body)
    profile.value = updated
    return updated
  } catch (error) {
    if ((error as { code?: string } | null)?.code === 'ROUTING_CONFLICT') throw new Error(t('routingEditConflict'))
    throw error
  }
}

// 恢复默认目标分流:取随包默认的分流,经同一条保存路径写回(校验、落库不另开一条路);已设定的规则会被覆盖,先确认。
// 确认走弹窗(showReset),这里只负责真正执行:成功关窗、失败留窗好让用户重试。
const showReset = ref(false)
const resetting = ref(false)
const resetDefaults = async () => {
  if (resetting.value) return
  resetting.value = true
  try {
    await patchProfile({ routing: await fetchDefaultRouting() })
    showReset.value = false
    showNotification({ content: 'routingResetDefaultsDone', type: 'alert-success' })
  } catch (error) {
    showNotification({
      content: 'routingResetDefaultsFailed',
      params: { message: error instanceof Error ? error.message : String(error) },
      type: 'alert-error',
    })
  } finally {
    resetting.value = false
  }
}
</script>
