<template>
  <div class="flex flex-col app-card-gap">
    <div
      v-if="loading && !groups.length"
      class="flex justify-center py-10"
    >
      <span class="loading loading-spinner loading-md" />
    </div>

    <!-- 顺序有意义:生成配置时按这个顺序出策略组,内核和代理页里的排列跟着它走。
         handle 限定在那个图标上——不限定的话,按住卡片任意处都会开始拖,连"编辑"
         按钮都不好点了。 -->
    <Draggable
      v-else
      v-model="groups"
      :animation="150"
      :force-fallback="true"
      :fallback-on-body="true"
      handle=".drag-handle"
      ghost-class="opacity-40"
      item-key="id"
      class="flex flex-col app-card-gap"
      @end="persistOrder"
    >
      <template #item="{ element: group }">
      <div
        class="card bg-base-100 border-base-content/10 flex flex-row items-center gap-2 border p-3"
        :class="group.enabled === false && 'opacity-50'"
      >
        <Bars3Icon class="drag-handle text-base-content/40 h-4 w-4 shrink-0 cursor-move" />
        <div class="min-w-0 flex-1">
          <!-- 与上游一致:图标和名字、类型标签同在第一行(图标按第一行行高居中),
               说明文字在下一行,从图标左边缘开始。
               窄屏上名字和类型标签放不下一行就让标签换到下一行,不要把名字挤成「所有…」、
               标签自己折成两行叠在名字上 -->
          <div class="flex items-start gap-2">
            <div
              v-if="group.icon"
              class="flex h-lh shrink-0 items-center text-base"
            >
              <CountryFlag
                :code="group.icon"
                :size="18"
                :scale="group.iconScale"
              />
            </div>
            <div class="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1">
              <span class="max-w-full truncate text-base font-medium">{{ group.name }}</span>
              <span
                v-if="group.kind"
                class="badge badge-ghost badge-sm shrink-0 whitespace-nowrap"
              >{{ $t('groupBuiltinBadge') }}</span>
              <span
                v-else
                class="badge badge-outline badge-sm shrink-0 whitespace-nowrap"
              >{{ $t(`groupType_${group.type}`) }}</span>
              <StatusBadge
                v-if="group.enabled === false"
                :on="false"
                on-text=""
                :off-text="$t('groupDisabledBadge')"
              />
            </div>
          </div>
          <div class="text-base-content/60 mt-0.5 text-left text-xs">
            <template v-if="group.kind">
              {{ $t(group.kind === 'direct' ? 'groupBuiltinDirectSummary' : 'groupBuiltinBlockSummary') }}
            </template>
            <template v-else>
              {{ memberSummary(group) }}
              <template v-if="group.type === 'urltest' || group.type === 'failover' || group.type === 'loadbalance'">
                · {{ $t('groupInterval') }} {{ group.interval }}<template v-if="group.type !== 'loadbalance'"> · {{ $t('groupTolerance') }} {{ group.tolerance }}ms</template>
              </template>
            </template>
          </div>
        </div>
        <!-- 启用/停用:停用 = 不写进配置、站点集里选不到。放在编辑前面。 -->
        <button
          type="button"
          class="btn btn-ghost btn-square btn-sm"
          :class="group.enabled === false ? 'text-base-content/40' : 'text-success'"
          :aria-label="$t(group.enabled === false ? 'groupEnable' : 'groupDisable')"
          v-tip="$t(group.enabled === false ? 'groupEnable' : 'groupDisable')"
          :disabled="toggling === group.id"
          @click="toggleEnabled(group)"
        >
          <PowerIcon class="h-4 w-4" />
        </button>
        <button
          type="button"
          class="btn btn-ghost btn-square btn-sm"
          :aria-label="$t('groupEdit')"
          @click="group.kind ? openBuiltinEditor(group) : openEditor(group)"
        >
          <PencilSquareIcon class="h-4 w-4" />
        </button>
        <!-- 内置的直连/拒绝删不掉:内核离不开 direct,拒绝是站点集里「拒绝」的实体。
             按钮照样摆着(置灰、不可点),每一行的按钮列才对得齐。 -->
        <button
          type="button"
          class="btn btn-ghost btn-square btn-sm"
          :class="group.kind ? 'text-base-content/30 cursor-not-allowed' : 'hover:text-error'"
          :aria-disabled="Boolean(group.kind) || undefined"
          :aria-label="$t('delete')"
          v-tip="group.kind ? $t('groupBuiltinNoDelete') : $t('delete')"
          @click="!group.kind && askDelete(group)"
        >
          <TrashIcon class="h-4 w-4" />
        </button>
      </div>
      </template>
    </Draggable>

    <DialogWrapper
      v-model="showBuiltinEditor"
      :title="$t('groupEditTitle')"
      box-class="w-full max-w-4xl"
    >
      <template #footer>
        <button
          type="button"
          class="btn btn-sm"
          @click="showBuiltinEditor = false"
        >
          {{ $t('cancel') }}
        </button>
        <button
          type="button"
          class="btn btn-primary btn-sm"
          :disabled="saving"
          @click="saveBuiltin"
        >
          <span
            v-if="saving"
            class="loading loading-spinner loading-xs"
          />
          {{ $t('subscriptionSave') }}
        </button>
      </template>
      <div
        v-if="builtinDraft"
        class="flex flex-col gap-4"
      >
        <div class="flex items-end gap-2">
          <div class="flex flex-col gap-1">
            <label class="text-xs font-medium">{{ $t('groupIconLabel') }}</label>
            <div class="w-56">
              <CountrySelect
                v-model="builtinDraft.icon"
                clearable
                globes
                brands
                :fill-name="builtinDraft.name"
                :placeholder="$t('groupIconNone')"
              />
            </div>
          </div>
          <div class="flex flex-col gap-1">
            <label class="text-xs font-medium">{{ $t('iconScaleLabel') }}</label>
            <IconScaleInput v-model="builtinDraft.iconScale" />
          </div>
          <div class="flex min-w-0 flex-1 flex-col gap-1">
            <label class="text-xs font-medium">{{ $t('groupNameLabel') }}</label>
            <input
              v-model="builtinDraft.name"
              type="text"
              class="input input-sm w-full"
            />
          </div>
        </div>
        <p class="text-base-content/50 text-xs">{{ $t('groupBuiltinEditHint') }}</p>
      </div>
    </DialogWrapper>

    <DialogWrapper
      v-model="showEditor"
      :title="$t(editing?.id ? 'groupEditTitle' : 'groupAddTitle')"
      box-class="grid! w-full max-w-4xl grid-rows-[auto_minmax(0,max-content)_minmax(12rem,1fr)_auto] max-sm:grid-rows-[auto_minmax(0,max-content)_minmax(16rem,1fr)_auto]"
      content-class="flex flex-col overflow-hidden!"
      mobile-fullscreen
    >
      <!-- 弹窗分四块:标题 / 工具栏(基本设置,固定在上面)/ 成员区(占满剩余高度,只在列表里滚)/ 底栏(取消 保存)。
           弹窗本身不出滚动条;高度不够时只有穿梭框里的列表在滚 -->
      <template #toolbar>
        <div
          v-if="draft"
          class="app-card-gap flex flex-col"
        >
          <div class="flex flex-wrap items-end gap-2">
            <!-- 图标:和地区关键词那边同一个国旗选择器。节点组多半就是按国家/地区分的
                 (香港-自动、台湾-自动),给它配一面旗,列表里一眼就找得到。 -->
            <div class="flex min-w-0 flex-col gap-1 max-sm:flex-1">
              <label class="text-xs font-medium">{{ $t('groupIconLabel') }}</label>
              <!-- w-56:公司名(Google 云端硬盘)和通用图标名(拒绝(停止))比国名长得多,窄了就截断 -->
              <div class="w-56 max-sm:w-full">
                <CountrySelect
                  v-model="draft.icon"
                  clearable
                  globes
                  brands
                  :fill-name="draft.name"
                  :placeholder="$t('groupIconNone')"
                />
              </div>
            </div>
            <div class="flex flex-col gap-1">
              <label class="text-xs font-medium">{{ $t('iconScaleLabel') }}</label>
              <IconScaleInput v-model="draft.iconScale" />
            </div>
            <div class="flex min-w-0 flex-1 flex-col gap-1 max-sm:basis-full">
              <label class="text-xs font-medium">{{ $t('groupNameLabel') }}</label>
              <input
                v-model="draft.name"
                type="text"
                class="input input-sm w-full"
              />
            </div>
          </div>

          <div class="flex flex-wrap items-end gap-3 max-sm:gap-2">
            <div class="flex flex-col gap-1 max-sm:min-w-0 max-sm:flex-1">
              <label class="text-xs font-medium">{{ $t('groupTypeLabel') }}</label>
              <select
                v-model="draft.type"
                class="select select-sm max-sm:w-full"
                @change="onTypeChange"
              >
                <option value="selector">{{ $t('groupType_selector') }}</option>
                <option value="urltest">{{ $t('groupType_urltest') }}</option>
                <option value="failover">{{ $t('groupType_failover') }}</option>
                <option value="loadbalance">{{ $t('groupType_loadbalance') }}</option>
              </select>
            </div>
            <!-- 故障转移:检测间隔 / 容差 / 超时 / 回切收进「参数设定」弹窗,点确认才写回草稿 -->
            <button
              v-if="isFailover"
              ref="failoverParamsButton"
              type="button"
              class="btn btn-ghost btn-xs h-8 shrink-0 font-normal"
              aria-haspopup="dialog"
              :aria-expanded="showFailoverParams"
              @click="openFailoverParams"
            >
              {{ $t('failoverParameters') }}
              <Cog6ToothIcon
                class="h-4 w-4"
                aria-hidden="true"
              />
            </button>
            <!-- 检测间隔/容差只对 urltest 有意义:selector 是手动选,不会自己去测;负载均衡会测速但没有容差 -->
            <template v-if="draft.type === 'urltest' || isLoadBalance">
              <div class="flex flex-col gap-1">
                <label class="text-xs font-medium">{{ $t('groupInterval') }}</label>
                <div class="flex items-center gap-1">
                  <input
                    v-model.number="urltestIntervalSeconds"
                    type="number"
                    min="5"
                    max="86400"
                    class="input input-sm w-20 max-sm:w-14"
                    @blur="normalizeIntervalSeconds"
                  />
                  <span class="text-base-content/60 text-xs">{{ $t('groupUnitSecond') }}</span>
                </div>
              </div>
              <div
                v-if="draft.type === 'urltest'"
                class="flex flex-col gap-1"
                :title="$t('groupUrltestHint')"
              >
                <label class="text-xs font-medium">{{ $t('groupTolerance') }}</label>
                <div class="flex items-center gap-1">
                  <input
                    v-model.number="draft.tolerance"
                    type="number"
                    min="0"
                    class="input input-sm w-20 max-sm:w-14"
                  />
                  <span class="text-base-content/60 text-xs">{{ $t('groupUnitMs') }}</span>
                </div>
              </div>
            </template>
            <!-- 带宽择优:selector 是手动选,没有这项;周期是所有启用的组共用的,在「内核」页统一改 -->
            <div
              v-if="draft.type !== 'selector'"
              class="flex min-w-min flex-1 flex-wrap items-center gap-3"
            >
              <div class="flex shrink-0 items-center gap-1">
                <label
                  class="flex min-h-8 items-center gap-2 text-xs font-medium"
                  :class="bandwidthToggleDisabled ? 'cursor-not-allowed opacity-50' : 'cursor-pointer'"
                >
                  <span>{{ $t('bandwidthEnable') }}</span>
                  <input
                    v-model="bandwidthChecked"
                    type="checkbox"
                    class="toggle toggle-sm"
                    :disabled="bandwidthToggleDisabled"
                  />
                </label>
                <!-- 与上游一致:说明按钮用公共 HelpTrigger(圆圈 i) -->
                <HelpTrigger
                  aria-haspopup="dialog"
                  :aria-label="$t('bandwidthHelpTitle')"
                  @click.stop="showBandwidthHelp = true"
                />
              </div>
            </div>
            <button
              v-if="draft.type !== 'selector'"
              type="button"
              class="app-compact-action btn btn-ghost btn-xs ml-auto shrink-0 font-normal"
              :aria-controls="customTestUrlId"
              :aria-expanded="showCustomTestUrl"
              @click="showCustomTestUrl = !showCustomTestUrl"
            >
              {{ $t('groupCustomTestUrl') }}
              <ChevronDownIcon
                class="h-4 w-4 transition-transform"
                :class="{ 'rotate-180': showCustomTestUrl }"
                aria-hidden="true"
              />
            </button>
          </div>
          <!-- 测速地址 + 可接受状态码:默认折叠,点「自定义测速地址」展开;单独排一整行 -->
          <div
            v-if="draft.type !== 'selector'"
            v-show="showCustomTestUrl"
            :id="customTestUrlId"
            class="flex min-w-0 gap-3 max-sm:flex-col"
          >
            <div class="flex min-w-0 flex-1 flex-col gap-1">
              <label class="text-xs font-medium">{{ $t('groupTestUrl') }}</label>
              <input
                v-model="draft.testUrl"
                type="url"
                class="input input-sm w-full font-mono text-xs"
                :placeholder="$t('groupTestUrlPlaceholder')"
              />
            </div>
            <div class="flex shrink-0 flex-col gap-1 sm:w-40">
              <label
                :for="expectedStatusInputId"
                class="text-xs font-medium"
                v-tip="$t('groupExpectedStatusHint')"
              >{{ $t('groupExpectedStatus') }}</label>
              <TagInput
                ref="expectedStatusInput"
                :model-value="expectedStatusTags"
                :input-id="expectedStatusInputId"
                :label="$t('groupExpectedStatus')"
                :placeholder="$t('groupExpectedStatusPlaceholder')"
                :separator="EXPECTED_STATUS_SEPARATOR"
                @update:model-value="setExpectedStatusTags"
              />
            </div>
          </div>
          <!-- 从普通组切成故障转移时,原来引用了组的成员进不了页签(页签只放真实节点):列出来、拦住保存,
               由用户决定是移除它们还是切回原类型;不悄悄展开也不悄悄丢 -->
          <div
            v-if="isFailover && blockedMembers.length"
            class="fo-note flex flex-wrap items-center gap-2 rounded-lg px-3 py-2 text-xs"
          >
            <span class="min-w-0 flex-1">{{ $t('failoverBlockedMembers', { members: blockedMembers.join('、') }) }}</span>
            <button
              type="button"
              class="btn btn-xs"
              @click="blockedMembers = []"
            >
              {{ $t('failoverDropBlocked') }}
            </button>
          </div>
          <!-- 故障转移:主备页签和当前页签设置。对齐上游 526:整块在主工具栏占满一行,顺序即优先级
               (第一个主用,后面依次备用),拖拽排序;页签按稳定 id 认,拖完选中的还是原来那个 -->
          <template v-if="isFailover && draft.lanes">
            <div class="flex min-w-0 items-center justify-between gap-2">
              <Draggable
                v-model="draft.lanes"
                :animation="150"
                :force-fallback="true"
                :fallback-tolerance="5"
                :fallback-on-body="true"
                :delay="200"
                :delay-on-touch-only="true"
                ghost-class="opacity-40"
                item-key="id"
                role="tablist"
                :aria-label="$t('failoverLaneOrderHint')"
                v-segmented
                class="tabs-box tabs tabs-xs min-w-0 flex-nowrap overflow-x-auto overflow-y-hidden"
              >
                <template #item="{ element: lane, index }">
                  <button
                    type="button"
                    role="tab"
                    :class="['tab shrink-0 cursor-move whitespace-nowrap', lane.id === activeLaneId && 'tab-active']"
                    @click="selectLane(lane.id)"
                  >
                    <!-- 页签栏只标角色和有效节点数;自定义名在下面当前页签那行改,不占页签栏的宽度 -->
                    {{ laneRoleLabel(index) }}
                    <span class="opacity-70 tabular-nums">· {{ validCount(lane) }}</span>
                  </button>
                </template>
              </Draggable>
              <!-- 最多 3 个页签(主用 + 备用 1 + 备用 2),满了加号置灰 -->
              <button
                type="button"
                class="btn btn-ghost btn-circle btn-sm shrink-0"
                :disabled="draft.lanes.length >= FAILOVER_MAX_LANES"
                :aria-label="$t('failoverAddLane')"
                v-tip="draft.lanes.length >= FAILOVER_MAX_LANES ? $t('failoverMaxLanes', { n: FAILOVER_MAX_LANES }) : $t('failoverAddLane')"
                @click="addLane"
              >
                <PlusIcon class="h-4 w-4" />
              </button>
            </div>
            <!-- 当前页签一行:图标(默认显示分组的图标,单独挑了才存自己的)· 页签名 · 自动优选/手动选择 · 删除 -->
            <div
              v-if="activeLane"
              class="flex min-w-0 flex-wrap items-center gap-2 text-xs"
            >
              <div class="w-32 shrink-0">
                <CountrySelect
                  v-model="activeLaneIcon"
                  clearable
                  globes
                  brands
                  :fill-name="activeLane.name"
                  :placeholder="$t('groupIconLabel')"
                />
              </div>
              <input
                v-model="activeLane.name"
                type="text"
                class="input input-sm min-w-0 flex-1"
                :placeholder="$t('failoverLaneNamePlaceholder')"
              />
              <select
                v-model="activeLaneMode"
                v-tip="$t('failoverLaneModeHint')"
                class="select select-sm w-auto shrink-0"
                :aria-label="$t('failoverLaneModeHint')"
              >
                <option value="auto">{{ $t('failoverLaneModeAuto') }}</option>
                <option value="manual">{{ $t('failoverLaneModeManual') }}</option>
              </select>
              <button
                type="button"
                class="btn btn-ghost btn-square btn-sm shrink-0 hover:text-error"
                :aria-label="$t('failoverDeleteLane')"
                v-tip="$t('failoverDeleteLane')"
                @click="askDeleteLane(activeLane)"
              >
                <TrashIcon class="h-4 w-4" />
              </button>
            </div>
          </template>
          <!-- 成员怎么来:动态组按关键词现算,静态组手工挑。放在这儿是因为下面整块
               (穿梭框 / 关键词框)都归它管。对齐上游 526:故障转移也按当前页签切换动态组/静态组 -->
          <div
            v-if="modeTarget"
            class="flex flex-wrap items-center justify-between gap-2"
          >
            <div
              role="tablist"
              v-segmented
              class="tabs-box tabs tabs-xs w-fit shrink-0"
            >
              <button
                type="button"
                role="tab"
                :aria-selected="targetMode === 'dynamic'"
                :class="['tab', targetMode === 'dynamic' && 'tab-active']"
                @click="setTargetMode('dynamic')"
              >
                {{ $t('groupModeDynamic') }}
              </button>
              <button
                type="button"
                role="tab"
                :aria-selected="targetMode === 'static'"
                :class="['tab', targetMode === 'static' && 'tab-active']"
                @click="setTargetMode('static')"
              >
                {{ $t('groupModeStatic') }}
              </button>
            </div>
            <!-- 动态组:关键词 OR / AND(静态组没有) -->
            <div
              v-if="targetMode === 'dynamic'"
              class="ml-auto flex min-w-0 items-center gap-2"
            >
              <!-- 订阅范围:只在这条订阅的节点里按关键词匹配;存的订阅已被删掉时仍保留原值并提示 -->
              <SubscriptionFilter
                class="w-32"
                :model-value="targetSubscriptionIds"
                :options="subscriptionScopeOptions"
                @update:model-value="setTargetSubscriptionIds"
              />
              <div
                role="tablist"
                :aria-label="$t('groupKeywordsMode')"
                v-segmented
                class="tabs-box tabs tabs-xs w-fit shrink-0"
              >
                <button
                  type="button"
                  role="tab"
                  :aria-selected="targetKeywordMode !== 'and'"
                  :class="['tab', targetKeywordMode !== 'and' && 'tab-active']"
                  @click="setTargetKeywordMode('or')"
                >
                  OR
                </button>
                <button
                  type="button"
                  role="tab"
                  :aria-selected="targetKeywordMode === 'and'"
                  :class="['tab', targetKeywordMode === 'and' && 'tab-active']"
                  @click="setTargetKeywordMode('and')"
                >
                  AND
                </button>
              </div>
            </div>
          </div>
        </div>
      </template>
      <!-- 取消 / 保存放在底栏:内容再长也只滚中间那块,按钮始终在弹窗底部 -->
      <template #footer>
        <div class="flex justify-end gap-2">
          <button
            type="button"
            class="btn btn-sm"
            @click="showEditor = false"
          >
            {{ $t('cancel') }}
          </button>
          <button
            type="button"
            class="btn btn-primary btn-sm"
            :disabled="saving"
            @click="saveDraft()"
          >
            <span
              v-if="saving"
              class="loading loading-spinner loading-xs"
            />
            {{ $t('subscriptionSave') }}
          </button>
        </div>
      </template>
      <div
        v-if="draft"
        class="flex min-h-0 flex-1 flex-col gap-4"
      >
        <!-- 左右穿梭:左边是还没选的,右边是已选的,中间两个箭头搬运勾中的条目。
             每行的勾选框只表示"这条要不要搬",与"选没选中它当成员"是两回事——后者
             由它在左边还是右边表示,所以不会出现"几十个节点混在一列里看不出选了谁"
             的老问题。行末的 › ‹ 是单条快捷键:不用先勾再按箭头,一下就挪过去。
             两侧面板各自撑满剩余高度,列表在面板内部滚动。 -->
        <div
          v-if="targetMode === 'static'"
          class="grid min-h-0 flex-1 grid-cols-[minmax(0,1fr)_auto_minmax(0,1fr)] grid-rows-[minmax(0,1fr)] gap-3 max-sm:grid-cols-1 max-sm:grid-rows-[minmax(0,1fr)_auto_minmax(0,1fr)]"
        >
          <div class="group-member-panel border-base-content/10 grid min-h-0 min-w-0 grid-rows-[minmax(0,max-content)_minmax(4rem,1fr)] overflow-hidden rounded-lg border">
            <div class="group-member-controls border-base-content/10 flex min-h-0 flex-col gap-1 overflow-y-auto overscroll-contain border-b px-2 py-1.5 [&>*]:shrink-0">
              <div class="flex items-center gap-2">
                <span class="text-xs font-medium whitespace-nowrap">
                  {{ $t('groupAvailable') }} ({{ availableCandidates.length }})
                </span>
                <div class="relative min-w-0 flex-1">
                  <input
                    v-model="memberFilter"
                    type="text"
                    class="input input-xs join-item w-full"
                    :placeholder="$t('groupMemberFilter')"
                  />
                </div>
              </div>
              <BulkPick
                v-model:subscription="memberSub"
                :subscriptions="subscriptionOptions"
                :nodes-only="isFailover || isLoadBalance"
                @select-all="tickAll('available')"
                @invert="tickInvert('available')"
                @clear="tickNone('available')"
              />
            </div>
            <div class="group-member-list min-h-0 overflow-y-auto overscroll-contain">
              <p
                v-if="!filteredAvailable.length"
                class="text-base-content/50 p-3 text-center text-xs"
              >
                {{ $t('groupNoCandidates') }}
              </p>
              <label
                v-for="item in filteredAvailable"
                :key="item.kind + item.name"
                class="flex w-full cursor-pointer items-center gap-2 px-3 py-1.5 text-left text-sm"
                :class="pickRowHoverClass"
              >
                <input
                  v-model="checkedAvailable"
                  type="checkbox"
                  class="checkbox checkbox-xs shrink-0"
                  :value="item.name"
                />
                <span class="truncate">{{ item.name }}</span>
                <span
                  v-if="item.kind === 'group'"
                  class="badge badge-ghost badge-xs"
                >{{ $t('groupsTab') }}</span>
                <button
                  type="button"
                  class="btn btn-ghost btn-xs ml-auto shrink-0 px-1"
                  v-tip="$t('groupMoveRight')"
                  @click.prevent="addMember(item.name)"
                >
                  <ChevronRightIcon class="text-base-content/30 h-4 w-4" />
                </button>
              </label>
            </div>
          </div>

          <!-- 中间的搬运按钮:把勾中的条目整批挪过去。没勾任何东西时置灰,
               免得按下去什么都不发生还以为是坏的。窄屏上下排列,箭头转 90 度 -->
          <div class="flex flex-col items-center justify-center gap-2 max-sm:flex-row">
            <button
              type="button"
              class="btn btn-sm btn-square"
              :disabled="!checkedAvailable.length"
              v-tip="$t('groupMoveRight')"
              @click="moveRight"
            >
              <ChevronRightIcon class="h-4 w-4 max-sm:rotate-90" />
            </button>
            <button
              type="button"
              class="btn btn-sm btn-square"
              :disabled="!checkedSelected.length"
              v-tip="$t('groupMoveLeft')"
              @click="moveLeft"
            >
              <ChevronLeftIcon class="h-4 w-4 max-sm:rotate-90" />
            </button>
          </div>

          <div class="group-member-panel border-base-content/10 grid min-h-0 min-w-0 grid-rows-[minmax(0,max-content)_minmax(4rem,1fr)] overflow-hidden rounded-lg border">
            <div class="group-member-controls flex min-h-0 flex-col overflow-y-auto overscroll-contain [&>*]:shrink-0">
              <div class="border-base-content/10 flex flex-col gap-1 border-b px-2 py-1.5">
                <div class="flex items-center gap-2">
                  <span class="text-xs font-medium whitespace-nowrap">
                    {{ $t('groupSelected') }} ({{ members.length }})
                  </span>
                  <div class="relative min-w-0 flex-1">
                    <input
                      v-model="selectedFilter"
                      type="text"
                      class="input input-xs join-item w-full"
                      :placeholder="$t('groupMemberFilter')"
                    />
                  </div>
                </div>
                <BulkPick
                  v-model:subscription="selectedSub"
                  :subscriptions="selectedSubscriptionOptions"
                  :nodes-only="isFailover || isLoadBalance"
                  :kinds="selectedKinds"
                  @select-all="tickAll('selected')"
                  @invert="tickInvert('selected')"
                  @clear="tickNone('selected')"
                />
              </div>
            </div>
            <div class="group-member-list min-h-0 overflow-y-auto overscroll-contain">
              <p
                v-if="!filteredSelected.length"
                class="text-base-content/50 p-3 text-center text-xs"
              >
                {{ $t('groupNoSelected') }}
              </p>
              <label
                v-for="name in filteredSelected"
                :key="name"
                class="flex w-full cursor-pointer items-center gap-2 px-3 py-1.5 text-left text-sm"
                :class="pickRowHoverClass"
              >
                <input
                  v-model="checkedSelected"
                  type="checkbox"
                  class="checkbox checkbox-xs shrink-0"
                  :value="name"
                />
                <button
                  type="button"
                  class="btn btn-ghost btn-xs shrink-0 px-1"
                  v-tip="$t('groupMoveLeft')"
                  @click.prevent="removeMember(name)"
                >
                  <ChevronLeftIcon class="text-base-content/30 h-4 w-4" />
                </button>
                <span :class="['truncate', isFailover && !nodeNameSet.has(name) && 'line-through opacity-60']">{{ name }}</span>
                <!-- 订阅更新后已经不存在的节点:留着给用户看,不算有效节点、不进配置 -->
                <span
                  v-if="isFailover && !nodeNameSet.has(name)"
                  class="badge badge-ghost badge-xs shrink-0"
                >{{ $t('failoverInvalid') }}</span>
              </label>
            </div>
          </div>
        </div>

        <!-- 动态组:成员不落名单,只存关键词,生成配置时按当前节点现算。这样以后新加
             的订阅,只要节点名命中关键词,下次部署就自动进这个组,不用回来重勾一遍。
             下面实时列出"按现在的节点会选中谁",免得关键词写完还得靠猜。 -->
        <div
          v-else
          class="grid min-h-0 flex-1 grid-rows-[minmax(0,max-content)_minmax(4rem,1fr)] gap-2"
        >
          <div class="flex min-h-0 flex-col gap-1 overflow-y-auto overscroll-contain [&>*]:shrink-0">
            <div class="flex flex-wrap items-baseline justify-between gap-x-3 gap-y-1 text-xs">
              <span class="font-medium">{{ $t('groupKeywordsLabel') }}</span>
              <div class="ms-auto flex min-w-0 flex-wrap items-baseline justify-end gap-1">
                <span
                  v-if="excludeSummary"
                  class="text-base-content/70 min-w-0 break-words"
                >{{ $t('groupExcludeKeywordsSummary', { keywords: excludeSummary }) }}</span>
                <button
                  type="button"
                  class="app-compact-action btn btn-ghost btn-xs shrink-0 font-normal"
                  @click="showExclude = true"
                >
                  {{ $t(excludeSummary ? 'groupExcludeKeywordsEdit' : 'groupExcludeKeywords') }}
                  <ChevronRightIcon
                    aria-hidden="true"
                  />
                </button>
              </div>
            </div>
            <TagInput
              v-if="modeTarget"
              ref="keywordInput"
              v-model="targetKeywords"
              v-model:pending="keywordPending"
              unique
              clearable
              :label="$t('groupKeywordsLabel')"
              :placeholder="$t('groupKeywordsPlaceholder')"
            />
            <p class="text-base-content/50 text-xs">
              {{ $t(targetKeywordMode === 'and' ? 'groupKeywordsAllHint' : 'groupKeywordsHint') }}
            </p>
          </div>
          <div class="border-base-content/10 flex min-h-0 flex-col overflow-hidden rounded-lg border">
            <div class="border-base-content/10 shrink-0 border-b px-3 py-1.5 text-xs font-medium">
              {{ $t('groupDynamicMatched', { count: dynamicMatched.length }) }}
            </div>
            <div class="group-member-list min-h-0 flex-1 overflow-y-auto overscroll-contain">
              <p
                v-if="!dynamicMatched.length"
                class="text-base-content/50 p-3 text-center text-xs"
              >
                {{ $t('groupDynamicNoMatch') }}
              </p>
              <div
                v-for="name in dynamicMatched"
                :key="name"
                class="px-3 py-1.5 text-sm"
              >
                <span class="truncate">{{ name }}</span>
              </div>
            </div>
          </div>
        </div>
      </div>
    </DialogWrapper>

    <!-- 排除关键词:动态组先按关键词选节点,再把命中排除词的移出去 -->
    <DialogWrapper
      v-model="showExclude"
      :title="$t('groupExcludeKeywords')"
      box-class="w-full max-w-lg"
    >
      <div
        v-if="modeTarget"
        class="flex flex-col gap-3 p-2"
      >
        <div
          role="tablist"
          :aria-label="$t('groupExcludeKeywordsMode')"
          v-segmented
          class="tabs-box tabs tabs-xs w-fit"
        >
          <button
            v-for="m in (['or', 'and'] as const)"
            :key="m"
            type="button"
            role="tab"
            :aria-selected="(targetExcludeKeywordMode === 'and') === (m === 'and')"
            :class="['tab', (targetExcludeKeywordMode === 'and') === (m === 'and') && 'tab-active']"
            @click="targetExcludeKeywordMode = m"
          >
            {{ m.toUpperCase() }}
          </button>
        </div>
        <TagInput
          ref="excludeInput"
          v-model="targetExcludeKeywords"
          v-model:pending="excludePending"
          unique
          clearable
          :label="$t('groupExcludeKeywords')"
          :placeholder="$t('groupKeywordsPlaceholder')"
        />
        <p class="text-base-content/50 text-xs">
          {{ $t(targetExcludeKeywordMode === 'and' ? 'groupExcludeKeywordsAllHint' : 'groupExcludeKeywordsHint') }}
        </p>
      </div>
      <template #footer>
        <button
          type="button"
          class="btn btn-sm"
          @click="showExclude = false"
        >
          {{ $t('close') }}
        </button>
      </template>
    </DialogWrapper>

    <BandwidthSettingsHelpDialog
      v-model="showBandwidthHelp"
      section="nodeScoreWeights"
      :mode="draft?.type || 'urltest'"
      :switch-enabled="draft?.bandwidth === true"
      :profile="helpProfile"
      :loading="helpLoading"
    />

    <!-- 故障转移「参数设定」:在副本上改,确认才写回草稿;取消 / 关闭不留痕 -->
    <DialogWrapper
      v-model="showFailoverParams"
      :title="$t('failoverParameters')"
      box-class="w-full max-w-md"
    >
      <template #footer>
        <button
          type="button"
          class="btn btn-sm"
          @click="showFailoverParams = false"
        >
          {{ $t('cancel') }}
        </button>
        <button
          type="button"
          class="btn btn-primary btn-sm"
          @click="applyFailoverParams"
        >
          {{ $t('confirm') }}
        </button>
      </template>
      <div
        v-if="paramsDraft"
        class="flex flex-col gap-3"
      >
        <label class="flex flex-col gap-1">
          <span class="text-xs font-medium">{{ $t('groupInterval') }}</span>
          <span class="flex items-center gap-1">
            <input
              ref="failoverIntervalInput"
              v-model.number="paramsIntervalSeconds"
              type="number"
              min="5"
              max="86400"
              class="input input-sm min-w-0 flex-1"
            />
            <span class="text-base-content/60 text-xs">{{ $t('groupUnitSecond') }}</span>
          </span>
        </label>
        <label
          v-tip="toleranceTip"
          class="flex flex-col gap-1"
        >
          <span class="text-xs font-medium">{{ $t('failoverTolerance') }}</span>
          <span class="flex items-center gap-1">
            <input
              v-model.number="paramsDraft.tolerance"
              type="number"
              min="0"
              max="60000"
              class="input input-sm min-w-0 flex-1"
              :disabled="allLanesSingle"
            />
            <span class="text-base-content/60 text-xs">{{ $t('groupUnitMs') }}</span>
          </span>
        </label>
        <label class="flex flex-col gap-1">
          <span class="text-xs font-medium">{{ $t('failoverTimeout') }}</span>
          <span class="flex items-center gap-1">
            <input
              v-model.number="paramsTimeoutSeconds"
              type="number"
              min="1"
              max="60"
              class="input input-sm min-w-0 flex-1"
            />
            <span class="text-base-content/60 text-xs">{{ $t('groupUnitSecond') }}</span>
          </span>
        </label>
        <label
          v-if="paramsDraft.failover.restorePrimary"
          v-tip="$t('failoverHoldHint')"
          class="flex flex-col gap-1"
        >
          <span class="text-xs font-medium">{{ $t('failoverHold') }}</span>
          <span class="flex items-center gap-1">
            <input
              v-model.number="paramsHoldSeconds"
              type="number"
              min="0"
              max="86400"
              class="input input-sm min-w-0 flex-1"
            />
            <span class="text-base-content/60 text-xs">{{ $t('groupUnitSecond') }}</span>
          </span>
        </label>
        <label class="flex cursor-pointer items-center gap-2">
          <input
            v-model="paramsDraft.failover.restorePrimary"
            type="checkbox"
            class="toggle toggle-sm"
          />
          <span
            v-tip="$t('failoverRestoreHint')"
            class="text-xs font-medium"
          >{{ $t('failoverRestore') }}</span>
        </label>
      </div>
    </DialogWrapper>

    <!-- 删有成员的页签先确认(草稿内的动作,取消整个弹窗也不会落库) -->
    <DialogWrapper
      v-model="showLaneDelete"
      :title="$t('failoverDeleteLane')"
    >
      <div class="flex flex-col gap-4 p-2">
        <p class="text-sm">
          {{ $t('failoverDeleteLaneConfirm', { lane: pendingLane ? laneLabelOf(pendingLane) : '' }) }}
        </p>
        <div class="flex justify-end gap-2">
          <button
            type="button"
            class="btn btn-sm"
            @click="showLaneDelete = false"
          >
            {{ $t('cancel') }}
          </button>
          <button
            type="button"
            class="btn btn-error btn-sm"
            @click="confirmDeleteLane"
          >
            {{ $t('confirm') }}
          </button>
        </div>
      </div>
    </DialogWrapper>

    <!-- 已保存的故障转移组改成普通类型再保存:主备层次会丢,明确确认一次 -->
    <DialogWrapper
      v-model="showTypeChangeConfirm"
      :title="$t('failoverTypeChangeTitle')"
    >
      <div class="flex flex-col gap-4 p-2">
        <p class="text-sm">{{ $t('failoverTypeChangeConfirm') }}</p>
        <div class="flex justify-end gap-2">
          <button
            type="button"
            class="btn btn-sm"
            @click="showTypeChangeConfirm = false"
          >
            {{ $t('cancel') }}
          </button>
          <button
            type="button"
            class="btn btn-error btn-sm"
            @click="showTypeChangeConfirm = false; void saveDraft(true)"
          >
            {{ $t('confirm') }}
          </button>
        </div>
      </div>
    </DialogWrapper>

    <!-- 删掉一个组是不可撤销的(而且组名可能已经被分流规则指着),和删订阅一样
         先确认一次,样式沿用同一个 DialogWrapper。 -->
    <DialogWrapper
      v-model="showDeleteDialog"
      :title="$t('groupDeleteTitle')"
    >
      <div class="flex flex-col gap-4 p-2">
        <p class="text-sm">
          {{ $t('groupDeleteConfirm', { name: pendingDelete?.name || '' }) }}
        </p>
        <div class="flex justify-end gap-2">
          <button
            type="button"
            class="btn btn-sm"
            @click="showDeleteDialog = false"
          >
            {{ $t('cancel') }}
          </button>
          <button
            type="button"
            class="btn btn-error btn-sm"
            :disabled="deleting"
            @click="confirmDelete"
          >
            <span
              v-if="deleting"
              class="loading loading-spinner loading-xs"
            />
            {{ $t('confirm') }}
          </button>
        </div>
      </div>
    </DialogWrapper>

    <!-- 自动分组:按国家批量建组。手工建的话,一个国家要点开弹窗、挑规则、写关键词、
         选图标,十个国家就是十遍——而这些信息国家目录里全都有。 -->
    <DialogWrapper
      v-model="showAuto"
      :title="$t('groupAutoTitle')"
      box-class="w-full max-w-xl"
    >
      <template #footer>
        <button
          type="button"
          class="btn btn-sm"
          @click="showAuto = false"
        >
          {{ $t('cancel') }}
        </button>
        <button
          type="button"
          class="btn btn-primary btn-sm"
          :disabled="autoSaving || !autoCountries.length || !autoTypes.length"
          @click="createAutoGroups"
        >
          <span
            v-if="autoSaving"
            class="loading loading-spinner loading-xs"
          />
          {{ $t('groupAutoCreate', { count: autoCountries.length * autoTypes.length }) }}
        </button>
      </template>
      <div class="app-card-gap flex flex-col">
        <div class="flex flex-col gap-1">
          <label class="text-xs font-medium">{{ $t('groupAutoTypesLabel') }}</label>
          <div class="flex items-center app-inline-gap">
            <label class="flex cursor-pointer items-center gap-2 text-sm">
              <input
                v-model="autoTypes"
                type="checkbox"
                value="urltest"
                class="checkbox checkbox-sm"
              />
              {{ $t('groupType_urltest') }}
            </label>
            <label class="flex cursor-pointer items-center gap-2 text-sm">
              <input
                v-model="autoTypes"
                type="checkbox"
                value="selector"
                class="checkbox checkbox-sm"
              />
              {{ $t('groupType_selector') }}
            </label>
          </div>
        </div>

        <div class="flex flex-col gap-1">
          <div class="flex items-center gap-2">
            <label class="text-xs font-medium">{{ $t('groupAutoCountriesLabel') }}</label>
            <!-- 用下拉框往里加,而不是把几十个国家铺成一列勾选框:常用的那几个已经
                 默认摆好了,剩下的按需搜索添加。 -->
            <div class="ml-auto w-36">
              <CountrySelect
                model-value=""
                :only="addableCountries"
                :placeholder="$t('groupAutoAddCountry')"
                @update:model-value="addAutoCountry"
              />
            </div>
            <button
              type="button"
              class="btn btn-ghost btn-xs"
              :disabled="!autoCountries.length"
              @click="autoCountries = []"
            >
              {{ $t('groupSelectNone') }}
            </button>
          </div>
          <div class="border-base-content/10 max-h-64 overflow-y-auto rounded-lg border">
            <p
              v-if="!autoCountries.length"
              class="text-base-content/50 p-4 text-center text-xs"
            >
              {{ $t('groupAutoEmpty') }}
            </p>
            <Draggable
              v-model="autoCountries"
              :animation="150"
              :force-fallback="true"
              :fallback-tolerance="5"
              :fallback-on-body="true"
              handle=".drag-handle"
              ghost-class="opacity-40"
              item-key="self"
            >
              <template #item="{ element: code }">
              <div
                v-if="autoRow(code)"
                class="flex items-center gap-2 px-3 py-1.5 text-sm"
              >
                <Bars3Icon class="drag-handle text-base-content/40 h-4 w-4 shrink-0 cursor-move" />
                <CountryFlag
                  :code="code"
                  :size="16"
                />
                <span class="truncate">{{ autoRow(code)?.label }}</span>
                <!-- 当前节点数只是参考:0 也照样能建,动态组等的就是以后会有的节点 -->
                <span class="text-base-content/50 ml-auto text-xs whitespace-nowrap">
                  {{ $t('groupAutoNodeCount', { count: autoRow(code)?.count ?? 0 }) }}
                </span>
                <button
                  type="button"
                  class="btn btn-ghost btn-square btn-sm shrink-0 hover:text-error"
                  :aria-label="$t('subscriptionRenameRemoveRow')"
                  v-tip="$t('subscriptionRenameRemoveRow')"
                  @click="autoCountries = autoCountries.filter((x) => x !== code)"
                >
                  <TrashIcon class="h-4 w-4" />
                </button>
              </div>
              </template>
            </Draggable>
          </div>
        </div>

        <p class="text-base-content/50 text-xs">{{ $t('groupAutoHint') }}</p>
      </div>
    </DialogWrapper>
  </div>
</template>

<script setup lang="ts">
import type {
  OpenboxFailoverLane,
  OpenboxFailoverSettings,
  OpenboxGroupMode,
  OpenboxGroupType,
  OpenboxKeywordMode,
  OpenboxProfile,
  OpenboxUserGroup,
} from '@/api/openbox'
import { fetchDefaultNodeGroups, fetchNodeGroups, fetchProfile, saveNodeGroups } from '@/api/openbox'
import BulkPick from '@/components/subscription/BulkPick.vue'
import SubscriptionFilter from '@/components/subscription/SubscriptionFilter.vue'
import TagInput from '@/components/common/TagInput.vue'
import CountryFlag from '@/components/common/CountryFlag.vue'
import HelpTrigger from '@/components/common/HelpTrigger.vue'
import CountrySelect from '@/components/common/CountrySelect.vue'
import { kernelTestUrl } from '@/helper/testUrl'
import IconScaleInput from '@/components/common/IconScaleInput.vue'
import { AUTO_GROUP_DEFAULT_COUNTRIES, COUNTRIES, countryName, findCountry } from '@/constant/countries'
import { keywordMatches, normalizeForMatch } from '@/helper/keywordMatch'
import { showNotification } from '@/helper/notification'
import { DARK_THEME, theme } from '@/store/settings'
import { loadNodeScores } from '@/store/nodeScore'
import { fetchProxies } from '@/store/proxies'
import DialogWrapper from '@/components/common/DialogWrapper.vue'
import BandwidthSettingsHelpDialog from '@/components/kernel/BandwidthSettingsHelpDialog.vue'
import {
  Bars3Icon,
  ChevronDownIcon,
  ChevronLeftIcon,
  ChevronRightIcon,
  Cog6ToothIcon,
  PencilSquareIcon,
  PlusIcon,
  PowerIcon,
  TrashIcon,
} from '@heroicons/vue/24/outline'
import { computed, onMounted, ref, watch } from 'vue'
import StatusBadge from '@/components/common/StatusBadge.vue'
import Draggable from 'vuedraggable'
import { useI18n } from 'vue-i18n'

const { t, locale } = useI18n()

// 穿梭框每一行的 hover 底色对齐上游的 --app-interactive-hover(亮色 #f1ead6 / 暗色 #264b3d),
// 和 ProxyGroup.vue 一样用具体色值;改主题色时要一起改。
const pickRowHoverClass = computed(() =>
  theme.value === DARK_THEME ? 'hover:bg-[#264b3d]' : 'hover:bg-[#f1ead6]',
)

const groups = ref<OpenboxUserGroup[]>([])
const availableNodes = ref<
  Array<{ name: string; subscription: string; subscriptionId?: string; chain?: boolean; upstream?: string; region?: string }>
>([])
// 动态组的「订阅范围」下拉:订阅 id + 名字
const groupSubscriptions = ref<Array<{ id: string; name: string }>>([])
const loading = ref(false)
const showBandwidthHelp = ref(false)
// 帮助弹窗要看档案里已保存的评分权重和测速参数;每次打开取一次最新的
const helpProfile = ref<OpenboxProfile | null>(null)
const helpLoading = ref(false)
watch(showBandwidthHelp, (open) => {
  if (!open) return
  helpLoading.value = true
  fetchProfile()
    .then((profile) => {
      helpProfile.value = profile
    })
    .catch(() => {
      helpProfile.value = null
    })
    .finally(() => {
      helpLoading.value = false
    })
})

// 关键词标签输入:还没回车提交的文字放在 pending 里,保存 / 关弹窗时由 commit() 收进标签
const keywordInput = ref<InstanceType<typeof TagInput> | null>(null)
const excludeInput = ref<InstanceType<typeof TagInput> | null>(null)
const expectedStatusInput = ref<InstanceType<typeof TagInput> | null>(null)
const keywordPending = ref('')
const excludePending = ref('')
const showExclude = ref(false)
watch(showExclude, (open) => {
  if (!open) excludeInput.value?.commit()
})
// 编辑器标题行里的排除词摘要:OR / AND 连接
const excludeSummary = computed(() =>
  (modeTarget.value?.excludeKeywords || []).join(modeTarget.value?.excludeKeywordMode === 'and' ? ' AND ' : ' OR '),
)
// 提示一律走右上角那套 toast(zashboard 自带的 showNotification),不在页面里挂
// 内联文字:内联的会把列表往下顶、切走再回来还在,而且同一屏里两种提示样式看着
// 像两套东西。
// content 传 i18n 键,params 交给 t();传原始错误串也行(t 找不到键就原样返回),
// api/index.ts 里报网络错误就是这么干的。
const notifyError = (err: unknown) =>
  showNotification({
    content: err instanceof Error ? err.message : String(err),
    type: 'alert-error',
  })

// 服务端把「按当前节点跑一遍」的结果一并返回:落地不了的组必须说出来。成员是按
// 名字引用的,节点一改名引用就会悬空,组会被静默丢掉——不提示的话,用户只会发现
// 配置里少了个组,却不知道为什么。同一个原因的合成一条,免得建十个空组刷十行。
const reportDropped = (list: Array<{ name: string; reason: string }>) => {
  const empty = list.filter((d) => d.reason !== 'cycle').map((d) => d.name)
  const cycle = list.filter((d) => d.reason === 'cycle').map((d) => d.name)
  if (empty.length) {
    showNotification({ content: 'groupDroppedEmpty', params: { names: empty.join('、') } })
  }
  if (cycle.length) {
    showNotification({ content: 'groupDroppedCycle', params: { names: cycle.join('、') } })
  }
}

const load = async () => {
  loading.value = true
  try {
    const data = await fetchNodeGroups()
    groups.value = data.groups
    availableNodes.value = data.availableNodes
    groupSubscriptions.value = data.subscriptions || []
  } catch (err) {
    notifyError(err)
  } finally {
    loading.value = false
  }
}
onMounted(load)

// 动态组报"按当前节点算出来是几个",静态组报名单里有几个。动态组的数字会随订阅
// 变化,这正是它的意义所在,所以列表里就该显示算出来的那个数,而不是关键词条数。
// 订阅范围里代表「链式代理」的那一项(和服务端、core 的 chain-proxy 一致)
const CHAIN_PROXY_SCOPE = 'chain-proxy'

// 动态组的候选:所有节点(含链式代理);范围里选订阅 /「链式代理」时按范围过滤(见 matchedNodes)。
// 匹配文本 = 地区名 + 节点名,和服务端一致
const allMatchNodes = computed(() =>
  availableNodes.value.map((n) => ({
    name: n.name,
    chain: Boolean(n.chain),
    upstream: n.upstream,
    // 链式节点的范围 id 统一是 chain-proxy,订阅节点用自己的订阅 id
    scopeId: n.chain ? CHAIN_PROXY_SCOPE : n.subscriptionId,
    text: normalizeForMatch(`${n.region || ''} ${n.name}`),
  })),
)
const matchableNodes = computed(() => allMatchNodes.value.filter((n) => !n.chain))
const hasChainNodes = computed(() => availableNodes.value.some((n) => n.chain))
const nodeNameSet = computed(() => new Set(availableNodes.value.map((n) => n.name)))

// 订阅范围:新字段 subscriptionIds(可多选);老记录只有单个 subscriptionId,折成数组
type MemberModeTarget = {
  mode?: OpenboxGroupMode
  keywords?: string[]
  keywordMode?: OpenboxKeywordMode
  excludeKeywords?: string[]
  excludeKeywordMode?: OpenboxKeywordMode
  subscriptionIds?: string[]
  subscriptionId?: string
}
const scopeIdsOf = (group: MemberModeTarget) => [
  ...new Set(
    (group.subscriptionIds ?? (group.subscriptionId ? [group.subscriptionId] : []))
      .map((id) => id.trim())
      .filter(Boolean),
  ),
]

// 订阅范围筛选的选项;存的订阅已被删掉时仍保留原值并提示
const subscriptionScopeOptions = computed(() => {
  const chosen = modeTarget.value ? scopeIdsOf(modeTarget.value) : []
  return [
    ...groupSubscriptions.value.map((sub) => ({ value: sub.id, label: sub.name })),
    // 「链式代理」:节点池里有链式代理节点,或这个组已经选了它(链式代理删光了也别把选项吞掉)
    ...(hasChainNodes.value || chosen.includes(CHAIN_PROXY_SCOPE)
      ? [{ value: CHAIN_PROXY_SCOPE, label: t('groupChainSource') }]
      : []),
    ...chosen
      .filter((id) => id !== CHAIN_PROXY_SCOPE && !groupSubscriptions.value.some((sub) => sub.id === id))
      .map((id) => ({ value: id, label: t('groupSubscriptionMissing') })),
  ]
})

// 链式节点的上游线路会不会绕回这个动态组(会成环就不收,和 core 一致):
// 边 = 链式节点 → 它的上游;静态组 / 故障转移 → 成员;别的动态组 → 它按范围和关键词挑出的节点(不再套环检测,近似)。
const chainReachesGroup = (chainName: string, group: OpenboxUserGroup) => {
  const chainUpstream = new Map(allMatchNodes.value.filter((n) => n.chain).map((n) => [n.name, n.upstream ?? '']))
  const others = groups.value.filter((g) => (group.id ? g.id !== group.id : g.name !== group.name))
  const edgesOf = (name: string): string[] => {
    if (chainUpstream.has(name)) return chainUpstream.get(name) ? [chainUpstream.get(name) as string] : []
    const g = others.find((x) => x.name === name)
    if (!g) return []
    if (g.type === 'failover') {
      return (g.lanes || []).flatMap((l) => (l.mode === 'dynamic' ? scopedMatches(l, false, g) : l.members))
    }
    if (g.mode === 'dynamic') return scopedMatches(g, false, g)
    return g.members || []
  }
  const seen = new Set<string>()
  const walk = (cur: string): boolean => {
    for (const next of edgesOf(cur)) {
      if (next === group.name) return true
      if (seen.has(next)) continue
      seen.add(next)
      if (walk(next)) return true
    }
    return false
  }
  return walk(chainName)
}

// 动态组按订阅范围和关键词挑出的节点名(skipCycle = false 时不做链式环检测,给 chainReachesGroup 里别的动态组用)
const scopedMatches = (group: MemberModeTarget, skipCycle = true, owner?: OpenboxUserGroup): string[] => {
  const keywords = group.keywords || []
  // 没选订阅范围 = 所有节点(含链式代理);选了就只在范围里的节点里匹配,范围含「链式代理」时链式节点也是候选
  const scopeIds = scopeIdsOf(group)
  const self = owner ?? (group as OpenboxUserGroup)
  const scoped = allMatchNodes.value.filter((n) => {
    if (scopeIds.length && !(n.scopeId && scopeIds.includes(n.scopeId))) return false
    if (skipCycle && n.chain && chainReachesGroup(n.name, self)) return false
    return true
  })
  // 排除词:全是空词时不排除任何节点(与 core 一致);or 命中任一就移出,and 要全部命中才移出
  const excludes = (group.excludeKeywords || []).filter((kw) => kw.trim())
  const excluded = (text: string) =>
    excludes.length > 0 &&
    (group.excludeKeywordMode === 'and'
      ? excludes.every((kw) => keywordMatches(text, kw))
      : excludes.some((kw) => keywordMatches(text, kw)))
  if (!keywords.length) return scoped.filter((n) => !excluded(n.text)).map((n) => n.name)
  return scoped
    .filter((n) =>
      (group.keywordMode === 'and'
        ? keywords.every((kw) => keywordMatches(n.text, kw))
        : keywords.some((kw) => keywordMatches(n.text, kw))) && !excluded(n.text),
    )
    .map((n) => n.name)
}

const matchedNodes = (group: OpenboxUserGroup) => scopedMatches(group, true, group)
const matchedLaneNodes = (group: OpenboxUserGroup, lane: OpenboxFailoverLane) =>
  lane.mode === 'dynamic' ? scopedMatches(lane, true, group) : lane.members

const memberSummary = (group: OpenboxUserGroup) => {
  if (group.type === 'failover') {
    const lanes = group.lanes || []
    const nodes = new Set(lanes.flatMap((l) => matchedLaneNodes(group, l).filter((m) => nodeNameSet.value.has(m))))
    return t('failoverSummary', { lanes: lanes.length, count: nodes.size })
  }
  return group.mode === 'dynamic'
    ? t('groupDynamicSummary', { count: matchedNodes(group).length })
    : t('groupMembersSummary', { count: group.members.length })
}

const showEditor = ref(false)
const editing = ref<OpenboxUserGroup | null>(null)
const draft = ref<OpenboxUserGroup | null>(null)
const memberFilter = ref('')
const selectedFilter = ref('')
// 两栏各自的订阅筛选(可多选),空数组 = 全部
const memberSub = ref<string[]>([])
const selectedSub = ref<string[]>([])
// 两栏各自的勾选状态(按名字记)。勾选 ≠ 成员:勾只表示"这条要不要被箭头搬走"。
const checkedAvailable = ref<string[]>([])
const checkedSelected = ref<string[]>([])
const saving = ref(false)

const openEditor = (group: OpenboxUserGroup | null) => {
  editing.value = group
  // 深拷贝:直接编辑列表里的对象会让"取消"也留下改动
  // 新建默认静态组:新建一个组多半是为了挑几个特定节点,默认成"不带关键词的动态组"
  // 等于一上来就把全部节点圈进去,不是人想要的。
  draft.value = group
    ? JSON.parse(JSON.stringify(group))
    : {
        id: '',
        name: '',
        type: 'urltest',
        mode: 'static',
        icon: '',
        keywords: [],
        members: [],
        interval: '300s',
        tolerance: 100,
        testUrl: '',
        expectedStatus: '',
      }
  // 老记录可能没有这几个字段(服务端读的时候会补,但这里编辑的是本地副本)
  if (draft.value) {
    if (!draft.value.mode) draft.value.mode = 'static'
    if (!draft.value.keywords) draft.value.keywords = []
    if (!draft.value.excludeKeywords) draft.value.excludeKeywords = []
    if (draft.value.excludeKeywordMode !== 'and') draft.value.excludeKeywordMode = 'or'
    keywordPending.value = ''
    excludePending.value = ''
    showExclude.value = false
    draft.value.subscriptionIds = scopeIdsOf(draft.value)
    delete draft.value.subscriptionId
    if (draft.value.icon === undefined) draft.value.icon = ''
    if (draft.value.expectedStatus === undefined) draft.value.expectedStatus = ''
    if (draft.value.type === 'failover') ensureFailoverFields(draft.value)
  }
  lastType.value = draft.value?.type ?? 'urltest'
  normalBackup = null
  failoverBackup = null
  blockedMembers.value = []
  activeLaneId.value = draft.value?.lanes?.[0]?.id ?? ''
  memberFilter.value = ''
  selectedFilter.value = ''
  memberSub.value = []
  selectedSub.value = []
  checkedAvailable.value = []
  checkedSelected.value = []
  showEditor.value = true
}

// ---------- 故障转移(主备页签) ----------
const isFailover = computed(() => draft.value?.type === 'failover')
// 负载均衡:只接真实节点(不能放组),最多 64 个;检测间隔 + 测速地址 + 可接受状态码,没有容差
const isLoadBalance = computed(() => draft.value?.type === 'loadbalance')
const LOADBALANCE_MAX_NODES = 64
const FAILOVER_DEFAULTS: OpenboxFailoverSettings = { timeoutMs: 5000, failureThreshold: 2, restorePrimary: true, recoveryHoldMs: 60000 }
// 主备页签上限,和服务端 engine/user-groups.mjs 的 FAILOVER_MAX_LANES 同一个数
const FAILOVER_MAX_LANES = 3
const newLaneId = () => `lane-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 7)}`
const makeLane = (members: string[] = []): OpenboxFailoverLane => ({ id: newLaneId(), name: '', icon: '', members })
// 故障转移草稿必须有的字段:页签(默认「主用」「备用 1」两个)、按秒的检测间隔、容差、高级参数
const ensureFailoverFields = (d: OpenboxUserGroup) => {
  d.mode = 'static'
  if (!d.lanes || !d.lanes.length) d.lanes = [makeLane(), makeLane()]
  for (const lane of d.lanes) if (lane.icon === undefined) lane.icon = ''
  if (!d.interval || !/^\d+s$/.test(d.interval)) d.interval = '300s'
  if (typeof d.tolerance !== 'number') d.tolerance = 100
  if (d.testUrl === undefined) d.testUrl = ''
  if (d.expectedStatus === undefined) d.expectedStatus = ''
  d.failover = { ...FAILOVER_DEFAULTS, ...(d.failover || {}) }
}
const activeLaneId = ref('')
const activeLane = computed(() => draft.value?.lanes?.find((l) => l.id === activeLaneId.value) ?? null)
// 动态/静态目标:普通组是整个组,故障转移是当前页签(对齐 526,页签也能按关键词动态挑节点)
const modeTarget = computed<MemberModeTarget | null>(() => (isFailover.value ? activeLane.value : draft.value))
const targetMode = computed<OpenboxGroupMode>(() => modeTarget.value?.mode ?? 'static')
const setTargetMode = (mode: OpenboxGroupMode) => {
  if (!modeTarget.value || targetMode.value === mode) return
  modeTarget.value.mode = mode
  checkedAvailable.value = []
  checkedSelected.value = []
}
const targetKeywords = computed<string[]>({
  get: () => modeTarget.value?.keywords ?? [],
  set: (v) => { if (modeTarget.value) modeTarget.value.keywords = v },
})
const targetKeywordMode = computed<OpenboxKeywordMode>({
  get: () => (modeTarget.value?.keywordMode === 'and' ? 'and' : 'or'),
  set: (v) => { if (modeTarget.value) modeTarget.value.keywordMode = v },
})
const setTargetKeywordMode = (mode: OpenboxKeywordMode) => { targetKeywordMode.value = mode }
const targetExcludeKeywords = computed<string[]>({
  get: () => modeTarget.value?.excludeKeywords ?? [],
  set: (v) => { if (modeTarget.value) modeTarget.value.excludeKeywords = v },
})
const targetExcludeKeywordMode = computed<OpenboxKeywordMode>({
  get: () => (modeTarget.value?.excludeKeywordMode === 'and' ? 'and' : 'or'),
  set: (v) => { if (modeTarget.value) modeTarget.value.excludeKeywordMode = v },
})
const targetSubscriptionIds = computed<string[]>({
  get: () => (modeTarget.value ? scopeIdsOf(modeTarget.value) : []),
  set: (v) => {
    if (!modeTarget.value) return
    modeTarget.value.subscriptionIds = [...v]
    delete modeTarget.value.subscriptionId
  },
})
const setTargetSubscriptionIds = (v: string[]) => { targetSubscriptionIds.value = v }
const validCount = (lane: OpenboxFailoverLane) => {
  if (lane.mode === 'dynamic' && draft.value) return scopedMatches(lane, true, draft.value).length
  return lane.members.filter((m) => nodeNameSet.value.has(m)).length
}
const laneRoleLabel = (index: number) => (index === 0 ? t('failoverPrimary') : t('failoverBackupN', { n: index }))
const laneLabelOf = (lane: OpenboxFailoverLane) => {
  const index = draft.value?.lanes?.findIndex((l) => l.id === lane.id) ?? 0
  const role = laneRoleLabel(Math.max(0, index))
  return lane.name ? `${role} · ${lane.name}` : role
}
// 页签全是单节点(或空)时容差没有用武之地:容差只给多节点页签的内部自动择优用
const allLanesSingle = computed(() => (draft.value?.lanes ?? []).every((l) => validCount(l) <= 1))
// 有多节点、且那个页签是「自动优选」的页签:容差只在这种页签里参与比较(对齐上游 v0.1.488 的四态提示)
const anyAutoLaneMulti = computed(() =>
  (draft.value?.lanes ?? []).some((l) => !l.manual && validCount(l) > 1),
)
// 526:故障转移只有「至少一个自动页签且含多个有效节点」才允许开启节点评分;其余页签下置灰并显示为关
const bandwidthToggleDisabled = computed(() => isFailover.value && !anyAutoLaneMulti.value)
const bandwidthChecked = computed({
  get: () => !!draft.value?.bandwidth && !bandwidthToggleDisabled.value,
  set: (v: boolean) => {
    if (draft.value && !bandwidthToggleDisabled.value) draft.value.bandwidth = v
  },
})
// 容差项的悬浮说明:开了带宽择优(综合评分)→ 容差不参与比较;否则按「全单节点 / 有自动多节点页签 / 只有手动多节点页签」分三种
const toleranceTip = computed(() => {
  if (draft.value?.bandwidth) return t('groupToleranceDisabledByScoring')
  if (allLanesSingle.value) return t('failoverToleranceUnused')
  return anyAutoLaneMulti.value ? t('failoverToleranceHint') : t('failoverAutoLaneRequiredHint')
})
// 切换页签时清掉两栏的勾选:上一个页签勾的东西不能误搬到下一个
const selectLane = (id: string) => {
  if (activeLaneId.value === id) return
  activeLaneId.value = id
  checkedAvailable.value = []
  checkedSelected.value = []
}
const addLane = () => {
  if (!draft.value?.lanes || draft.value.lanes.length >= FAILOVER_MAX_LANES) return
  const lane = makeLane()
  draft.value.lanes = [...draft.value.lanes, lane]
  selectLane(lane.id)
}
// 当前页签的图标:没单独挑就显示(并继承)分组的图标;挑成和分组一样的就存空,继续跟着分组走
const activeLaneIcon = computed<string>({
  get: () => activeLane.value?.icon || draft.value?.icon || '',
  set: (v: string) => {
    if (!activeLane.value) return
    activeLane.value.icon = v && v !== (draft.value?.icon || '') ? v : ''
  },
})
// 当前页签怎么挑节点:自动优选(按测速自己选)/ 手动选择(在代理页点选);自动 = 不写 manual
const activeLaneMode = computed<'auto' | 'manual'>({
  get: () => (activeLane.value?.manual ? 'manual' : 'auto'),
  set: (v) => {
    if (!activeLane.value) return
    if (v === 'manual') activeLane.value.manual = true
    else delete activeLane.value.manual
  },
})
const showLaneDelete = ref(false)
const pendingLane = ref<OpenboxFailoverLane | null>(null)
const deleteLane = (id: string) => {
  const lanes = draft.value?.lanes
  if (!lanes) return
  const i = lanes.findIndex((l) => l.id === id)
  const next = lanes.filter((l) => l.id !== id)
  draft.value!.lanes = next
  if (activeLaneId.value === id) {
    const neighbour = next[Math.min(Math.max(0, i), next.length - 1)]
    activeLaneId.value = neighbour?.id ?? ''
    checkedAvailable.value = []
    checkedSelected.value = []
  }
}
const laneHasContent = (lane: OpenboxFailoverLane) => {
  const hasText = (list?: Array<string | undefined>) => (list || []).some((v) => typeof v === 'string' && v.trim() !== '')
  return lane.mode === 'dynamic' || hasText(lane.members) || hasText(lane.keywords) || hasText(lane.subscriptionIds) || Boolean(lane.subscriptionId?.trim())
}
const askDeleteLane = (lane: OpenboxFailoverLane) => {
  if (!laneHasContent(lane)) {
    deleteLane(lane.id)
    return
  }
  pendingLane.value = lane
  showLaneDelete.value = true
}
const confirmDeleteLane = () => {
  if (pendingLane.value) deleteLane(pendingLane.value.id)
  pendingLane.value = null
  showLaneDelete.value = false
}
// 故障转移「参数设定」弹窗:界面按秒填,存的是 sing-box 认的 "Ns"。弹窗里改的是副本,确认才写回草稿。
// 输入过程中不套最小值,否则输入 120 会先经过 1、12,每一步都被钳成 5;确认时再统一校正。
type FailoverParamsDraft = { interval: string; tolerance: number; failover: OpenboxFailoverSettings }
const showFailoverParams = ref(false)
const paramsDraft = ref<FailoverParamsDraft | null>(null)
const failoverParamsButton = ref<HTMLButtonElement | null>(null)
const failoverIntervalInput = ref<HTMLInputElement | null>(null)
const clampInt = (v: number, min: number, max: number, fallback: number) =>
  Number.isFinite(v) ? Math.min(max, Math.max(min, Math.floor(v))) : fallback
const openFailoverParams = () => {
  const d = draft.value
  if (d?.type !== 'failover' || !d.failover) return
  paramsDraft.value = { interval: d.interval ?? '', tolerance: d.tolerance ?? 100, failover: { ...d.failover } }
  showFailoverParams.value = true
}
const applyFailoverParams = () => {
  const d = draft.value
  const p = paramsDraft.value
  if (d?.type !== 'failover' || !p) return
  d.interval = p.interval
  d.tolerance = clampInt(p.tolerance ?? 100, 0, 60000, 100)
  d.failover = { ...p.failover }
  normalizeIntervalSeconds()
  showFailoverParams.value = false
}
// 弹窗打开时焦点落在第一个输入框,关闭后回到「参数设定」按钮
watch(
  showFailoverParams,
  (open) => {
    if (open) failoverIntervalInput.value?.focus()
    else failoverParamsButton.value?.focus()
  },
  { flush: 'post' },
)
const paramsIntervalSeconds = computed<number>({
  get: () => {
    const m = /^(\d+)s$/.exec(paramsDraft.value?.interval || '')
    return m ? Number(m[1]) : 300
  },
  set: (v: number) => {
    if (!paramsDraft.value) return
    paramsDraft.value.interval = `${clampInt(v, 0, 86400, 300)}s`
  },
})
const paramsTimeoutSeconds = computed<number>({
  get: () => Math.round((paramsDraft.value?.failover.timeoutMs ?? 5000) / 1000),
  set: (v: number) => {
    if (paramsDraft.value) paramsDraft.value.failover.timeoutMs = clampInt(v, 1, 60, 5) * 1000
  },
})
const paramsHoldSeconds = computed<number>({
  get: () => Math.round((paramsDraft.value?.failover.recoveryHoldMs ?? 60000) / 1000),
  set: (v: number) => {
    if (paramsDraft.value) paramsDraft.value.failover.recoveryHoldMs = clampInt(v, 0, 86400, 60) * 1000
  },
})
// 「自定义测速地址」折叠区:默认收起
const showCustomTestUrl = ref(false)
const customTestUrlId = `group-test-url-${Math.random().toString(36).slice(2, 8)}`
const expectedStatusInputId = `group-expected-status-${Math.random().toString(36).slice(2, 8)}`

// 类型切换:普通 ↔ 故障转移之间成员形状不同,两边各留一份草稿便于切回;组成员进不了页签的列出来拦住保存
const lastType = ref<OpenboxGroupType>('urltest')
const blockedMembers = ref<string[]>([])
let normalBackup: { mode: OpenboxUserGroup['mode']; members: string[]; keywords: string[]; excludeKeywords: string[]; interval?: string } | null = null
let failoverBackup: { lanes: OpenboxFailoverLane[]; interval?: string; blockedMembers: string[] } | null = null
const cloneLane = (l: OpenboxFailoverLane): OpenboxFailoverLane => ({
  ...l,
  members: [...l.members],
  ...(l.keywords ? { keywords: [...l.keywords] } : {}),
  ...(l.excludeKeywords ? { excludeKeywords: [...l.excludeKeywords] } : {}),
  ...(l.subscriptionIds ? { subscriptionIds: [...l.subscriptionIds] } : {}),
})
const onTypeChange = () => {
  const d = draft.value
  if (!d) return
  const prev = lastType.value
  const next = d.type
  lastType.value = next
  if (prev === next) return
  if (next === 'failover') {
    normalBackup = { mode: d.mode, members: [...d.members], keywords: [...(d.keywords || [])], excludeKeywords: [...(d.excludeKeywords || [])], interval: d.interval }
    if (failoverBackup) {
      d.lanes = failoverBackup.lanes.map(cloneLane)
      blockedMembers.value = [...failoverBackup.blockedMembers]
    } else {
      // 已有的真实节点放进主用页签;引用了组的成员不能悄悄展开或丢掉,列出来等用户处理;
      // 只有动态规则的组进入空草稿,不自动取全量节点
      const nodes = d.mode === 'static' ? d.members.filter((m) => nodeNameSet.value.has(m)) : []
      blockedMembers.value = d.mode === 'static' ? d.members.filter((m) => !nodeNameSet.value.has(m)) : []
      d.lanes = [makeLane(nodes), makeLane()]
    }
    d.members = []
    d.interval = failoverBackup?.interval ?? ''
    ensureFailoverFields(d)
    activeLaneId.value = d.lanes?.[0]?.id ?? ''
  } else if (prev === 'failover') {
    failoverBackup = { lanes: (d.lanes ?? []).map(cloneLane), interval: d.interval, blockedMembers: [...blockedMembers.value] }
    blockedMembers.value = []
    d.mode = normalBackup?.mode ?? 'static'
    d.members = normalBackup ? [...normalBackup.members] : []
    d.keywords = normalBackup ? [...normalBackup.keywords] : []
    d.excludeKeywords = normalBackup ? [...normalBackup.excludeKeywords] : []
    d.interval = normalBackup?.interval && /^(\d+)(s|m|h)$/.test(normalBackup.interval) ? normalBackup.interval : '300s'
    if (typeof d.tolerance !== 'number') d.tolerance = 100
  }
  // 负载均衡:检测间隔默认 300s(对齐 526);编辑已保存的负载均衡组时保留它原来的间隔
  if (next === 'loadbalance' && prev !== 'loadbalance') {
    const saved = editing.value?.type === 'loadbalance' && editing.value.interval?.trim()
    d.interval = saved ? editing.value!.interval!.trim() : '300s'
  }
  // 手动选择不会自己测速,没有带宽择优这项:切过去就清掉,免得带着旧开关存下去
  if (next === 'selector') delete d.bandwidth
  checkedAvailable.value = []
  checkedSelected.value = []
}

// 穿梭框操作的成员表:故障转移是当前页签的成员,普通组是 draft.members
const members = computed<string[]>({
  get: () => (isFailover.value ? activeLane.value?.members ?? [] : draft.value?.members ?? []),
  set: (list: string[]) => {
    if (isFailover.value) {
      if (activeLane.value) activeLane.value.members = list
    } else if (draft.value) {
      draft.value.members = list
    }
  },
})

// 候选成员 = 所有节点 + 除自己以外的其它组(组可以套组,但不能套自己)。
// 故障转移的页签只放真实节点:候选里没有组、站点集、内置出站或别的故障转移组
const candidates = computed(() => {
  const nodeItems = availableNodes.value.map((n) => ({
    kind: 'node' as const, name: n.name, subscription: n.subscription,
  }))
  if (isFailover.value || isLoadBalance.value) return nodeItems
  const groupItems = groups.value
    .filter((g) => g.name !== draft.value?.name)
    .map((g) => ({ kind: 'group' as const, name: g.name, subscription: '' }))
  return [...groupItems, ...nodeItems]
})

// 订阅下拉框的选项:节点实际来自的订阅,去重后按出现顺序排。空字符串(来源未知的
// 老节点)不进下拉框——给一个选不出东西的选项没有意义。
const subscriptionOptions = computed(() => {
  const seen: string[] = []
  for (const n of availableNodes.value) {
    if (n.subscription && !seen.includes(n.subscription)) seen.push(n.subscription)
  }
  return seen
})

// 右栏(已选)的下拉框只列已选成员涉及的订阅和类别:左边没移过来的组、订阅不出现,
// 移过来之后才出现;已选为空时只剩「全部」。
const selectedSubscriptionOptions = computed(() => {
  const subOf = new Map(candidates.value.map((c) => [c.name, c.subscription]))
  const used = new Set(members.value.map((m) => subOf.get(m)).filter(Boolean))
  return subscriptionOptions.value.filter((sub) => used.has(sub))
})
const selectedKinds = computed(() => {
  const kindOf = new Map(candidates.value.map((c) => [c.name, c.kind]))
  return [...new Set(members.value.map((m) => kindOf.get(m)).filter(Boolean))] as ('group' | 'node')[]
})
// 已选里不再有的订阅 / 类别,从右栏已选中的筛选值里去掉,免得留着一个看不见的筛选把列表筛空
watch([selectedSubscriptionOptions, selectedKinds], ([subs, kinds]) => {
  selectedSub.value = selectedSub.value.filter((v) =>
    v.startsWith('sub:') ? subs.includes(v.slice(4)) : v === 'kind:group' ? kinds.includes('group') : v === 'kind:node' && kinds.includes('node'),
  )
})

// 一栏的"作用范围" = 该栏下拉框 + 过滤框共同框定的候选集。三个批量按钮就按这个
// 范围来:下拉框选中某条订阅、再按「全选」,勾中的正好是那条订阅的节点——这也是
// 加这个下拉框的用处。两个都不设时,范围就是整份候选集。
// 筛选的值(多选,命中任意一项即算):[] 全部 / 'kind:group' 全部节点组 /
// 'kind:node' 全部节点 / 'sub:<订阅名>' 单条订阅(前缀见 BulkPick.vue 里的说明)。
const scopeOf = (sel: string[], keyword: string) => {
  const kw = keyword.trim().toLowerCase()
  const matchKind = (item: { kind: string; subscription: string }) =>
    !sel.length ||
    sel.some((v) => v === `kind:${item.kind}` || v === `sub:${item.subscription}`)
  return candidates.value.filter(
    (item) => matchKind(item) && (!kw || item.name.toLowerCase().includes(kw)),
  )
}

// 左侧只列"还没选的":选走一个左边就少一个,不必再靠打勾去分辨状态。
// 故障转移按当前页签算:同一节点可以出现在不同页签,同一页签内不重复
const availableCandidates = computed(() =>
  candidates.value.filter((item) => !members.value.includes(item.name)),
)

const filteredAvailable = computed(() => {
  const inScope = new Set(scopeOf(memberSub.value, memberFilter.value).map((c) => c.name))
  return availableCandidates.value.filter((item) => inScope.has(item.name))
})

const addMember = (name: string) => {
  if (!draft.value || members.value.includes(name)) return
  members.value = [...members.value, name]
  checkedAvailable.value = checkedAvailable.value.filter((n) => n !== name)
}

const removeMember = (name: string) => {
  if (!draft.value) return
  members.value = members.value.filter((m) => m !== name)
  checkedSelected.value = checkedSelected.value.filter((n) => n !== name)
}

// 界面上统一填秒数,存进去是 sing-box 认的 "Ns" 形式。旧配置里的分钟 / 小时
// 仍能换算成秒显示,保存时统一成秒,这样 120 秒等值可以直接设置。
const intervalToSeconds = (value: string | undefined, fallback: number) => {
  const m = /^(\d+)(ms|s|m|h)$/.exec(value || '')
  if (!m) return fallback
  const n = Number(m[1])
  if (!Number.isFinite(n)) return fallback
  return Math.round(n * (m[2] === 'ms' ? 0.001 : m[2] === 's' ? 1 : m[2] === 'm' ? 60 : 3600))
}

const urltestIntervalSeconds = computed<number>({
  get: () => {
    return intervalToSeconds(draft.value?.interval, 300)
  },
  set: (v: number) => {
    if (!draft.value) return
    // 不在每次按键时套用最小值:用户输入 120 时会先经过 1、12,立即钳成 5
    // 就永远输不出 120。失焦时再统一校正到 5~86400。
    const n = Number.isFinite(v) ? Math.min(86400, Math.max(0, Math.floor(v))) : 300
    draft.value.interval = `${n}s`
  },
})

const normalizeIntervalSeconds = () => {
  if (!draft.value) return
  const n = intervalToSeconds(draft.value.interval, 300)
  draft.value.interval = `${Math.min(86400, Math.max(5, n))}s`
}

const filteredSelected = computed(() => {
  const list = members.value
  const inScope = new Set(scopeOf(selectedSub.value, selectedFilter.value).map((c) => c.name))
  // 故障转移里已经失效的引用(订阅更新删掉的节点)不在候选表里,过滤 / 订阅筛选为空时照样列出来给用户看
  if (isFailover.value && !selectedSub.value.length && !selectedFilter.value.trim()) return list
  return list.filter((name) => inScope.has(name))
})

// 三个批量动作改的是**勾选状态**,不是成员归属:成员归属由"在左边还是右边"表示,
// 勾选只回答"这条要不要被箭头搬走"。作用范围是按下它的那一栏**当前列出来的那些**
// (下拉框 + 过滤框筛过之后),所见即所动;栏外、被筛掉的一条都不动。
type Pane = 'available' | 'selected'
const visibleOf = (pane: Pane) =>
  pane === 'available' ? filteredAvailable.value.map((i) => i.name) : filteredSelected.value
const checkedOf = (pane: Pane) => (pane === 'available' ? checkedAvailable : checkedSelected)

const tickAll = (pane: Pane) => {
  const box = checkedOf(pane)
  box.value = [...new Set([...box.value, ...visibleOf(pane)])]
}
const tickNone = (pane: Pane) => {
  const box = checkedOf(pane)
  const visible = new Set(visibleOf(pane))
  box.value = box.value.filter((n) => !visible.has(n))
}
const tickInvert = (pane: Pane) => {
  const box = checkedOf(pane)
  const ticked = new Set(box.value)
  const visible = visibleOf(pane)
  const add = visible.filter((n) => !ticked.has(n))
  const remove = new Set(visible.filter((n) => ticked.has(n)))
  box.value = [...box.value.filter((n) => !remove.has(n)), ...add]
}

// 两个箭头:把勾中的整批搬到另一边,搬完清掉这一侧的勾(它们已经不在这一栏了)
const moveRight = () => {
  if (!draft.value) return
  const chosen = new Set(members.value)
  members.value = [
    ...members.value,
    ...checkedAvailable.value.filter((n) => !chosen.has(n)),
  ]
  checkedAvailable.value = []
}
const moveLeft = () => {
  if (!draft.value) return
  const drop = new Set(checkedSelected.value)
  members.value = members.value.filter((n) => !drop.has(n))
  checkedSelected.value = []
}

// 按当前节点实时算一遍:关键词写完能立刻看到会选中谁,不用保存了再回来看
const dynamicMatched = computed(() => {
  const target = modeTarget.value
  if (!target || targetMode.value !== 'dynamic' || !draft.value) return []
  return scopedMatches(target, true, draft.value)
})
watch([modeTarget, targetMode], () => {
  keywordPending.value = ''
  excludePending.value = ''
})

// ---------- 自动分组 ----------
const showAuto = ref(false)
const autoTypes = ref<OpenboxGroupType[]>(['urltest'])
const autoCountries = ref<string[]>([])
const autoSaving = ref(false)

// 每个已选国家当前命中几个节点(只是参考,0 也能建)。列表顺序由 autoCountries
// 本身决定——它就是拖拽排序的那个数组,所以不能再套一层 computed 去重排。
const autoNodeCount = computed(() => {
  const texts = matchableNodes.value.map((n) => n.text)
  const out: Record<string, number> = {}
  for (const c of COUNTRIES) {
    out[c.code] = texts.filter((n) => c.keywords.some((kw) => keywordMatches(n, kw))).length
  }
  return out
})

const autoRow = (code: string) => {
  const c = findCountry(code)
  if (!c) return null
  return { code: c.code, label: countryName(c, locale.value), count: autoNodeCount.value[c.code] ?? 0 }
}

// 下拉框里只给"当前节点里真有的国家",并且已经加过的不再出现:选了也没用的选项
// 不该摆在那儿。按节点数从多到少排,常用的在最上面。
const addableCountries = computed(() => {
  const counts = autoNodeCount.value
  return COUNTRIES.map((c) => c.code)
    .filter((code) => (counts[code] ?? 0) > 0 && !autoCountries.value.includes(code))
    .sort((a, b) => (counts[b] ?? 0) - (counts[a] ?? 0))
})

const addAutoCountry = (code: string) => {
  if (!code || autoCountries.value.includes(code)) return
  autoCountries.value = [...autoCountries.value, code]
}

const openAutoDialog = () => {
  autoTypes.value = ['urltest']
  autoCountries.value = [...AUTO_GROUP_DEFAULT_COUNTRIES]
  showAuto.value = true
}

// 自动分组只建自动 / 手动两种;故障转移要用户自己排主备,这里只是让类型表完整
const AUTO_SUFFIX_KEY: Record<OpenboxGroupType, string> = {
  urltest: 'groupAutoSuffixUrltest',
  selector: 'groupAutoSuffixSelector',
  failover: 'groupAutoSuffixFailover',
  loadbalance: 'groupAutoSuffixLoadBalance',
}

// 同一个国家的组要挨在一起,自动排在手动前面。分两次生成(先建一批自动,过几天
// 再补手动)的话,新的会被追加到末尾,同一个国家就被拆到列表的两头了。
// 认国家靠 icon 里的两位国家代码——自动分组生成时一定会写上它。
const TYPE_ORDER: Record<string, number> = { urltest: 0, selector: 1 }
const countryOf = (g: OpenboxUserGroup) =>
  g.icon && /^[A-Za-z]{2}$/.test(g.icon) ? g.icon.toUpperCase() : ''

// 把这次涉及到的国家整理成块:同国家的(已有的 + 新建的)聚到一起,放在该国家
// 第一个已有组的位置上;没有已有组的国家整块追加到末尾。不碰其它国家的顺序——
// 用户可能是自己拖成那样的。
const mergeByCountry = (current: OpenboxUserGroup[], added: OpenboxUserGroup[]) => {
  const codes = [...new Set(added.map(countryOf).filter(Boolean))]
  const byType = (a: OpenboxUserGroup, b: OpenboxUserGroup) =>
    (TYPE_ORDER[a.type] ?? 9) - (TYPE_ORDER[b.type] ?? 9)

  let out = [...current]
  for (const code of codes) {
    const mine = [...out.filter((g) => countryOf(g) === code), ...added.filter((g) => countryOf(g) === code)]
    mine.sort(byType)
    const anchor = out.findIndex((g) => countryOf(g) === code)
    out = out.filter((g) => countryOf(g) !== code)
    out.splice(anchor === -1 ? out.length : anchor, 0, ...mine)
  }
  // 认不出国家的(比如图标被改成地球)照旧追加到末尾
  return [...out, ...added.filter((g) => !countryOf(g))]
}

const createAutoGroups = async () => {
  if (autoSaving.value) return
  const existing = new Set(groups.value.map((g) => g.name))
  const next: OpenboxUserGroup[] = []
  let skipped = 0
  for (const code of autoCountries.value) {
    const country = findCountry(code)
    if (!country) continue
    for (const type of autoTypes.value) {
      const name = `${countryName(country, locale.value)}-${t(AUTO_SUFFIX_KEY[type])}`
      // 同名的跳过:组名就是内核里的出站名,重名会生成两个同名出站
      if (existing.has(name)) {
        skipped += 1
        continue
      }
      existing.add(name)
      next.push({
        id: `auto-${code.toLowerCase()}-${type}-${Date.now()}-${next.length}`,
        name,
        type,
        mode: 'dynamic',
        icon: code,
        // 关键词直接用国家目录里的那份,和地区词典是同一套词
        keywords: [...country.keywords],
        members: [],
        ...(type === 'urltest' ? { interval: '300s', tolerance: 100 } : {}),
      })
    }
  }

  if (!next.length) {
    showNotification({ content: 'groupAutoAllExist', type: 'alert-error' })
    return
  }

  autoSaving.value = true
  try {
    await persist(mergeByCountry(groups.value, next))
    showAuto.value = false
    if (skipped) {
      showNotification({
        content: 'groupAutoSkipped',
        params: { count: String(skipped) },
        type: 'alert-info',
      })
    }
  } catch (err) {
    notifyError(err)
  } finally {
    autoSaving.value = false
  }
}

// 两个入口都在父组件的页签行上,弹窗在这里,所以要把它们暴露出去
// 恢复默认:拿到随包默认的节点组,整体覆盖当前列表(走正常的保存,校验、落库不另开一条路)。
// 自己建的组会被删掉,所以先确认。
const restoreDefaults = async () => {
  if (!window.confirm(t('groupRestoreConfirm'))) return
  try {
    const defaults = await fetchDefaultNodeGroups()
    await persist(defaults)
    showNotification({ content: 'groupRestored', type: 'alert-success' })
  } catch (err) {
    notifyError(err)
  }
}

defineExpose({ openEditor, openAutoDialog, restoreDefaults })

// 拖完就存:顺序也是配置的一部分(策略组在内核里的排列),不存下来刷新就白拖了
const persistOrder = async () => {
  try {
    await persist([...groups.value])
  } catch (err) {
    notifyError(err)
  }
}

const persist = async (next: OpenboxUserGroup[]) => {
  const res = await saveNodeGroups(next)
  groups.value = res.groups
  // 分组落库后刷新代理列表:代理页、站点集里的出站选择器马上看到新增 / 删除 / 改名的分组
  void fetchProxies()
    .then(() => loadNodeScores(true))
    .catch(() => {})
  reportDropped(res.dropped || [])
  // 悬空引用:组没空的话 dropped 不会提到它,单独说
  for (const d of res.dangling || []) {
    showNotification({ content: 'groupDanglingMembers', params: { group: d.name, members: d.members.join('、') }, type: 'alert-warning' })
  }
  return res
}

// 「可接受状态码」:200-399 或 204,多段用 / 连接;空 / * = 用全局设置。写法不对返回 null(服务端校验同一套规则)
const EXPECTED_STATUS_SEPARATOR = /[/,，\r\n]+/
const expectedStatusTags = computed(() =>
  (draft.value?.expectedStatus || '')
    .split(EXPECTED_STATUS_SEPARATOR)
    .map((s) => s.trim())
    .filter(Boolean),
)
const setExpectedStatusTags = (tags: string[]) => {
  if (draft.value) draft.value.expectedStatus = tags.join('/')
}
const normalizeExpectedStatus = (raw: string | undefined): string | null => {
  const text = (raw ?? '').trim().replace(/\s+/g, '')
  if (!text || text === '*') return ''
  const parts = text.split('/')
  for (const part of parts) {
    const m = /^(\d{3})(?:-(\d{3}))?$/.exec(part)
    if (!m) return null
    const lo = Number(m[1])
    const hi = m[2] ? Number(m[2]) : lo
    if (lo < 100 || hi > 599 || lo > hi) return null
  }
  return parts.join('/')
}

const showTypeChangeConfirm = ref(false)
const saveDraft = async (typeChangeConfirmed = false) => {
  if (!draft.value || saving.value) return
  // 还停在输入框里没回车的关键词先收进标签,免得保存时丢掉
  keywordInput.value?.commit()
  excludeInput.value?.commit()
  expectedStatusInput.value?.commit()
  // 保存时再做一次范围校正,避免输入框尚未触发 blur 时把临时值写进配置。
  if (draft.value.type === 'urltest' || draft.value.type === 'failover' || draft.value.type === 'loadbalance') normalizeIntervalSeconds()
  if (draft.value.type === 'selector') delete draft.value.bandwidth
  const name = draft.value.name.trim()
  if (!name) {
    showNotification({ content: 'groupNameRequired', type: 'alert-error' })
    return
  }
  // 组名就是 sing-box 的出站 tag,重名会生成两个同名出站——在这里就拦住,别等部署时才炸
  if (groups.value.some((g) => g.name === name && g.id !== draft.value?.id)) {
    showNotification({ content: 'groupNameDuplicate', type: 'alert-error' })
    return
  }
  if (isFailover.value) {
    // 从普通组带过来的组成员还没处理:不能悄悄丢
    if (blockedMembers.value.length) {
      showNotification({ content: 'failoverBlockedMembersRequired', type: 'alert-error' })
      return
    }
    const lanes = draft.value.lanes ?? []
    // 526:动态页签本身就算已配置;静态页签在新建时只算当前有效节点,编辑旧组时沿用已保存成员
    const nonEmpty = lanes.filter((l) => l.mode === 'dynamic' || (editing.value ? l.members.length > 0 : validCount(l) > 0)).length
    // 新建至少两个非空候选(只有一个候选就不是故障转移);已保存的组允许历史失效后只剩一个,
    // 但不能一个都没有
    if ((editing.value ? nonEmpty < 1 : nonEmpty < 2)) {
      showNotification({ content: editing.value ? 'failoverLanesRequiredOne' : 'failoverLanesRequired', type: 'alert-error' })
      return
    }
  } else if (draft.value.mode === 'static' && !draft.value.members.length) {
    // 动态组不需要成员名单:关键词为空就是"全部节点",本身是合法的一种组
    showNotification({ content: 'groupMembersRequired', type: 'alert-error' })
    return
  }
  // 负载均衡只接真实节点、最多 64 个:成员里有分组 / 已失效的名字,或数量超了,都拦住
  if (isLoadBalance.value) {
    const dynamic = draft.value.mode === 'dynamic'
    const picked = dynamic ? matchedNodes(draft.value) : draft.value.members
    if (picked.length > LOADBALANCE_MAX_NODES || (!dynamic && picked.some((m) => !nodeNameSet.value.has(m)))) {
      showNotification({ content: 'loadBalanceNodesOnly', type: 'alert-error' })
      return
    }
  }
  // 可接受状态码只对会自己测速的组(自动择优 / 故障转移 / 负载均衡)有意义,写法不对就拦住
  const expectedStatus = normalizeExpectedStatus(draft.value.expectedStatus)
  if (expectedStatus === null && (draft.value.type === 'urltest' || draft.value.type === 'failover' || draft.value.type === 'loadbalance')) {
    showNotification({ content: 'expectedStatusInvalid', type: 'alert-error' })
    return
  }
  // 已保存的故障转移组改成普通类型:主备层次会丢,先确认
  if (!isFailover.value && editing.value?.type === 'failover' && !typeChangeConfirmed) {
    showTypeChangeConfirm.value = true
    return
  }

  saving.value = true
  try {
    // 组自己的测速地址保留用户选择的 HTTP / HTTPS 协议
    const base: OpenboxUserGroup = { ...draft.value, name, id: draft.value.id || `g-${Date.now()}`, testUrl: kernelTestUrl(draft.value.testUrl), expectedStatus: expectedStatus ?? '' }
    // 排除词只对动态组有意义;空数组不写,和服务端 / 上游的序列化一致
    const excludes = (base.excludeKeywords || []).map((k) => k.trim()).filter(Boolean)
    if (base.mode === 'dynamic' && !isFailover.value && excludes.length) {
      base.excludeKeywords = excludes
      base.excludeKeywordMode = base.excludeKeywordMode === 'and' ? 'and' : 'or'
    } else {
      delete base.excludeKeywords
      delete base.excludeKeywordMode
    }
    let item: OpenboxUserGroup
    if (isFailover.value) {
      // 页签是唯一的成员来源:members / keywords 清空;页签名去掉首尾空白
      item = {
        ...base, mode: 'static', members: [], keywords: [],
        ...(anyAutoLaneMulti.value ? {} : { bandwidth: false }),
        lanes: (base.lanes ?? []).map((l) => ({
          ...cloneLane(l),
          name: l.name.trim(),
          icon: l.icon || '',
        })),
        failover: { ...FAILOVER_DEFAULTS, ...(base.failover || {}) },
      }
    } else {
      const { lanes: _lanes, failover: _failover, ...rest } = base
      void _lanes
      void _failover
      item = rest
    }
    const next = editing.value
      ? groups.value.map((g) => (g.id === editing.value?.id ? item : g))
      : [...groups.value, item]
    await persist(next)
    showEditor.value = false
  } catch (err) {
    notifyError(err)
  } finally {
    saving.value = false
  }
}

// ---- 启用/停用 ----
const toggling = ref<string | null>(null)
const toggleEnabled = async (group: OpenboxUserGroup) => {
  if (toggling.value) return
  toggling.value = group.id
  try {
    await persist(groups.value.map((g) => (g.id === group.id ? { ...g, enabled: g.enabled === false } : g)))
  } catch (err) {
    notifyError(err)
  } finally {
    toggling.value = null
  }
}

// ---- 内置出站:只改名字、图标和图标缩放 ----
const showBuiltinEditor = ref(false)
const builtinDraft = ref<OpenboxUserGroup | null>(null)
const openBuiltinEditor = (group: OpenboxUserGroup) => {
  builtinDraft.value = JSON.parse(JSON.stringify(group))
  showBuiltinEditor.value = true
}
const saveBuiltin = async () => {
  const d = builtinDraft.value
  if (!d || saving.value) return
  const name = d.name.trim()
  if (!name) {
    showNotification({ content: 'groupNameRequired', type: 'alert-error' })
    return
  }
  // 名字就是内核里的出站 tag,和别的组重名同样不行
  if (groups.value.some((g) => g.name === name && g.id !== d.id)) {
    showNotification({ content: 'groupNameDuplicate', type: 'alert-error' })
    return
  }
  saving.value = true
  try {
    await persist(groups.value.map((g) => (g.id === d.id ? { ...g, name, icon: d.icon, iconScale: d.iconScale || 0 } : g)))
    showBuiltinEditor.value = false
  } catch (err) {
    notifyError(err)
  } finally {
    saving.value = false
  }
}

const showDeleteDialog = ref(false)
const pendingDelete = ref<OpenboxUserGroup | null>(null)
const deleting = ref(false)

const askDelete = (group: OpenboxUserGroup) => {
  pendingDelete.value = group
  showDeleteDialog.value = true
}

const confirmDelete = async () => {
  const group = pendingDelete.value
  if (!group || deleting.value) return
  deleting.value = true
  try {
    await persist(groups.value.filter((g) => g.id !== group.id))
    showDeleteDialog.value = false
    pendingDelete.value = null
  } catch (err) {
    notifyError(err)
  } finally {
    deleting.value = false
  }
}
</script>

<style scoped>
/* 提醒句用淡黄底 + 正常文字色(和规则页的 .route-note 同一套),不用黄字——浅色主题上黄字看不清 */
.fo-note {
  border-left: 2px solid var(--color-warning);
  background-color: color-mix(in srgb, var(--color-warning) 12%, transparent);
  color: color-mix(in srgb, var(--color-base-content) 85%, transparent);
}
</style>
