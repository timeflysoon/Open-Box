<template>
  <!-- 规则页顶上的访问路径:左边「规则路由」按查询条件推算,右边「真实路由」是一次真实的测试。
       右边有两种测法:默认「模拟终端」——面板在路由器上建一台虚拟 LAN 终端(独立网络命名空间 + veth 接到 LAN
       网桥 + DHCP 取址),让它像普通设备一样问 LAN 的 DNS、从 LAN 入口进入路由器,入口旁路还是进内核由实际入口
       规则决定,并给出系统转发证据;「内核诊断」是原来的回环 mixed 入站测试,只看内核内部的分流,不经过 LAN 入口。
       设备不具备模拟条件时如实提示,不悄悄退回内核诊断。
       两列都是同一套五站、自下而上(① 发起访问 → ⑤ 最终出口),同一站左右同一行。
       整块是一个网格:桌面两列,每一行是同一站的左右两格,所以展开详情时另一列同一站跟着变高、始终对齐;
       窄屏改成单列,按 --m-order 先排完左列再排右列,各自还是从下往上。 -->
  <!-- text-sm:整块的基准字号,大字(font-medium)、ProxyName / ProxyGroupNow 的名字和 16px 图标都按它对齐 -->
  <div
    ref="gridRef"
    v-ease-height="[rule, terminal, actual, hidden.left, hidden.right]"
    class="route-grid grid grid-cols-1 gap-x-[var(--app-card-space)] text-sm md:grid-cols-2"
    :class="{ 'route-hide-left': hidden.left, 'route-hide-right': hidden.right }"
  >
        <!-- 列头:左 = 规则路由 · 依据查询条件推算;右 = 真实路由 · 模拟终端 / 内核诊断 -->
        <!-- 列头:图标放在站号圆圈那一列、和圆圈同大;标题从各站文字的左边缘起(pl-12),上下对齐 -->
        <div
          class="route-cell route-head relative flex items-start gap-2 border-x border-t py-[var(--app-card-space)] pr-[var(--app-card-space)] pl-12"
          :style="{ '--m-order': 0 }"
        >
          <MapIcon class="route-head-icon text-base-content/50" />
          <div class="flex min-w-0 flex-col gap-1">
            <!-- 标题后面紧跟状态徽章(推算 / 实测的总体结果) -->
            <div class="flex flex-wrap items-center gap-2">
              <span class="font-medium">{{ $t('ruleLookupTitle') }}</span>
              <span
                class="badge badge-sm whitespace-nowrap"
                :class="toneClass(rulePill.tone)"
              >
                <span
                  v-if="ruleLoading"
                  class="loading loading-spinner loading-xs"
                />
                <template v-else>{{ rulePill.text }}</template>
              </span>
            </div>
            <div class="text-base-content/50 text-xs">{{ $t('routeCmpRuleSub') }}</div>
          </div>
        </div>
        <div
          class="route-cell route-head relative mt-[var(--app-card-space)] flex flex-wrap items-start gap-2 border-x border-t py-[var(--app-card-space)] pr-[var(--app-card-space)] pl-12 md:mt-0"
          :style="{ '--m-order': 10 }"
        >
          <BoltIcon class="route-head-icon text-base-content/50" />
          <div class="flex min-w-0 flex-1 basis-32 flex-col gap-1">
            <div class="flex flex-wrap items-center gap-2">
              <span class="font-medium">{{ $t('routeTestTitle') }}</span>
              <span
                class="badge badge-sm whitespace-nowrap"
                :class="toneClass(actualPill.tone)"
              >
                <span
                  v-if="actualLoading"
                  class="loading loading-spinner loading-xs"
                />
                <template v-else>{{ actualPill.text }}</template>
              </span>
            </div>
            <div class="text-base-content/50 text-xs">{{ mode === 'terminal' ? $t('routeCmpTerminalSub') : $t('routeCmpActualSub') }}</div>
          </div>
          <!-- 测法切换 + 重新测试,靠右 -->
          <div class="ml-auto flex flex-wrap items-center justify-end gap-2">
            <!-- 探测方式:GET 取内容 / HEAD 只看响应头 / TCP 只测连通 / TLS 连通加握手;换了立刻重测 -->
            <select
              v-model="probeMethod"
              class="select select-sm w-auto"
              :aria-label="$t('routeProbeMethod')"
              :disabled="actualLoading"
              @change="runActual"
            >
              <option value="GET">GET</option>
              <option value="HEAD">HEAD</option>
              <option value="TCP">TCP</option>
              <option value="TLS">TLS</option>
            </select>
            <div
              role="tablist"
              v-segmented
              class="tabs-box tabs tabs-xs flex-nowrap"
            >
              <button
                v-if="!isContainer"
                type="button"
                role="tab"
                class="tab"
                :class="mode === 'terminal' && 'tab-active'"
                :disabled="actualLoading"
                :aria-description="$t('routeCmpTerminalSub')"
                v-tip="$t('routeCmpTerminalSub')"
                @click="switchMode('terminal')"
              >{{ $t('routeModeTerminal') }}</button>
              <button
                type="button"
                role="tab"
                class="tab"
                :class="mode === 'kernel' && 'tab-active'"
                :disabled="actualLoading"
                :aria-description="$t('routeModeKernelHint')"
                v-tip="$t('routeModeKernelHint')"
                @click="switchMode('kernel')"
              >{{ $t('routeModeKernel') }}</button>
            </div>
            <button
              type="button"
              class="btn btn-ghost btn-sm"
              :disabled="actualLoading"
              :aria-label="$t('routeTestRerun')"
              v-tip="$t('routeTestRerun')"
              @click="runActual"
            >
              <ArrowPathIcon class="h-3.5 w-3.5" />
              <span class="hidden sm:inline">{{ $t('routeTestRerun') }}</span>
            </button>
          </div>
        </div>

        <!-- ⑤ 最终出口 -->
        <RouteStage
          :index="5"
          side="left"
          :mobile-order="1"
          :label="$t('routeStageExit')"
          :state="ruleExit.state"
          :badge="ruleExit.badge"
          :badge-tone="ruleExit.tone"
          last
        >
          <template v-if="ruleError">
            <span class="text-base-content/50 text-xs">—</span>
          </template>
          <template v-else-if="!rule">
            <span class="text-base-content/50 text-xs">{{ $t('routeCmpWaiting') }}</span>
          </template>
          <template v-else-if="ruleExit.state === 'pending'">
            <span class="font-medium">{{ $t('routeExitPending') }}</span>
          </template>
          <template v-else-if="ruleReject">
            <span class="text-error inline-flex items-center gap-1 font-medium"><NoSymbolIcon class="h-4 w-4" />{{ $t('routeExitBlocked') }}</span>
          </template>
          <template v-else-if="ruleChain.length">
            <div class="flex flex-wrap items-center gap-x-2 gap-y-1">
              <RouteChainHops
                :chain="ruleChain"
                show-latency
                arrow-class="text-base-content/40 -ml-0.5 h-4 w-4 shrink-0"
              />
            </div>
          </template>
          <template v-else>
            <span class="text-base-content/50 text-xs">{{ $t('routeEntryUnknown') }}</span>
          </template>
          <template
            v-if="rule && !ruleError && (rule.chainError || ruleExit.state === 'pending')"
            #details
          >
            <p v-if="ruleExit.state === 'pending'">{{ $t('routeExitPendingSub') }}</p>
            <p
              v-if="rule.chainError"
              class="route-note"
            >{{ $t('penetrationChainError', { message: rule.chainError }) }}</p>
          </template>
        </RouteStage>
        <RouteStage
          :index="5"
          side="right"
          :mobile-order="11"
          :label="$t('routeStageExitActual')"
          :state="actualExit.state"
          :badge="actualExit.badge"
          :badge-tone="actualExit.tone"
          last
        >
          <template v-if="actualError">
            <span class="text-base-content/50 text-xs">—</span>
          </template>
          <template v-else-if="!hasResult">
            <span class="text-base-content/50 text-xs">{{ placeholderText }}</span>
          </template>
          <template v-else>
            <!-- 链路(或"系统转发")、HTTP 状态、结果文字放在同一个行盒里;目标 IP / 来源端口 / IPv6 结果 / 节点怎么连进「连接详情」 -->
            <div class="flex flex-wrap items-center gap-x-2 gap-y-1">
              <template v-if="exitView.forward">
                <span class="font-medium">{{ $t('routeTermExitForward') }}</span>
                <span class="text-base-content/60 text-xs">{{ $t('routeTermExitForwardVia', { device: exitView.forward.device }) }}</span>
              </template>
              <template v-else-if="exitView.chains.length">
                <RouteChainHops
                  :chain="exitView.chains"
                  show-latency
                  arrow-class="text-base-content/40 -ml-0.5 h-4 w-4 shrink-0"
                />
              </template>
              <span
                v-else
                class="text-base-content/50 text-xs"
              >{{ $t('routeExitChainUnknown') }}</span>
              <span
                v-if="exitView.status !== undefined"
                class="badge badge-sm"
                :class="toneClass(statusTone(exitView.status))"
              >HTTP {{ exitView.status }}</span>
              <span
                v-if="exitView.status !== undefined && !exitView.challenge"
                class="text-base-content/70 basis-full text-xs"
              >{{ statusText(exitView.status) }}</span>
              <span
                v-if="exitView.error"
                class="text-error basis-full text-xs"
              >{{ $t('routeExitStatusFailed') }}</span>
            </div>
          </template>
          <template
            v-if="hasResult && !actualError && exitDetails.length"
            #details
          >
            <p
              v-for="(d, i) in exitDetails"
              :key="`${i}-${d.text}`"
              :class="[d.mono ? 'font-mono' : '', d.warn ? 'route-note' : '']"
            >{{ d.text }}</p>
          </template>
        </RouteStage>

        <!-- ④ 规则匹配 -->
        <RouteStage
          :index="4"
          side="left"
          :mobile-order="2"
          :label="$t('routeStageRule')"
          :state="ruleMatch.state"
          :badge="ruleMatch.badge"
          :badge-tone="ruleMatch.tone"
        >
          <template v-if="!rule || ruleError">
            <span class="text-base-content/50 text-xs">{{ ruleError ? '—' : $t('routeCmpWaiting') }}</span>
          </template>
          <template v-else-if="rule.matchError">
            <span class="font-medium">{{ $t('penetrationRuleUnknown') }}</span>
            <span class="text-base-content/60 text-xs">{{ rule.matchError }}</span>
          </template>
          <template v-else-if="rule.matched">
            <div class="flex flex-wrap items-center gap-x-2 gap-y-1">
              <span class="text-base-content/60 text-xs">{{ $t('ruleLookupSiteSet') }}</span>
              <span
                v-if="ownerView.text"
                class="font-medium"
              >{{ ownerView.text }}</span>
              <ProxyName
                v-else-if="ownerView.proxy"
                :name="ownerView.proxy"
                class="font-medium"
              />
              <span
                v-if="ruleReject"
                class="badge badge-sm badge-error badge-soft"
              >{{ $t('penetrationBlockedTitle') }}</span>
            </div>
          </template>
          <template v-else>
            <span class="font-medium">{{ $t('routeRuleNoMatchFallback') }}</span>
          </template>
          <!-- 改这个目标的分流:查询结果是当前目标的才给(结果还是上一个目标的时候不显示) -->
          <ConnectionTargetRoutingButton
            v-if="rule && !ruleError && ruleTarget === target"
            :target="target"
          />
          <template
            v-if="rule && !ruleError && !rule.matchError && (rule.matched || rule.routingStale || ruleAssumptions.relevant.length || ruleAssumptions.same.length)"
            #details
          >
            <!-- 分流改了内核还没重启:推算和下面的实测会对不上,放在详情里说明,主行只留结果 -->
            <p
              v-if="rule.routingStale"
              class="route-note"
            >{{ $t('ruleLookupRoutingStale') }}</p>
            <template v-if="rule.matched">
              <p v-if="rule.matched.viaIp">{{ $t('routeRuleHitByIp', { ip: rule.matched.viaIp }) }}</p>
              <p class="text-base-content/50 font-mono text-[11px] break-all">{{ conditionText }}</p>
              <div
                v-for="(e, i) in (rule.matched?.entries || []).slice(0, 9)"
                :key="`${e.source}-${e.type}-${e.value}-${i}`"
                class="flex flex-wrap items-center gap-x-2"
              >
                <span class="badge badge-sm badge-ghost font-mono">{{ typeLabel(e.type) }}</span>
                <span class="text-main font-mono">{{ e.value }}</span>
                <span class="text-base-content/50">{{ e.source === 'custom' ? $t('ruleSourceCustom') : e.source }}</span>
              </div>
              <p v-if="(rule.matched?.entriesTotal || 0) > 9">{{ $t('ruleLookupMoreEntries', { count: (rule.matched?.entriesTotal || 0) - 9 }) }}</p>
            </template>
            <!-- 推算时按"不满足它"跳过的规则(要看终端来源 / 端口 / 地址族而查询没给):会改变出口的用提示框,和结果一样的一句带过 -->
            <p
              v-for="line in ruleAssumptions.relevant"
              :key="line"
              class="route-note"
            >{{ line }}</p>
            <p
              v-for="line in ruleAssumptions.same"
              :key="line"
            >{{ line }}</p>
          </template>
        </RouteStage>
        <RouteStage
          :index="4"
          side="right"
          :mobile-order="12"
          :label="$t('routeStageRule')"
          :state="actualRule.state"
          :badge="actualRule.badge"
          :badge-tone="actualRule.tone"
        >
          <template v-if="!hasResult || actualError">
            <span class="text-base-content/50 text-xs">{{ placeholderText }}</span>
          </template>
          <!-- 命中入口旁路:没进内核,这一站整个跳过 -->
          <template v-else-if="ruleView.skipped">
            <span class="text-base-content/60 font-medium">{{ $t('routeTermRuleSkippedText') }}</span>
          </template>
          <template v-else-if="ruleView.notSeen">
            <span class="font-medium">{{ $t('routeTermRuleNotSeen') }}</span>
          </template>
          <!-- 和左列同一个结构:第一行"连接归属 + 站点集名"(对应左列的"站点集 + 名字"),内核的规则原文在「规则详情」里 -->
          <template v-else-if="ruleView.owner || ruleView.rule">
            <div class="flex flex-wrap items-center gap-x-2 gap-y-1">
              <span class="text-base-content/60 text-xs">{{ $t('routeRuleOwnerLabel') }}</span>
              <ProxyName
                v-if="ruleView.owner && proxyMap[ruleView.owner]"
                :name="ruleView.owner"
                class="font-medium"
              />
              <span
                v-else-if="ruleView.owner"
                class="font-medium"
              >{{ ruleView.owner }}</span>
              <span
                v-else
                class="text-base-content/50 text-xs"
              >{{ $t('routeEntryUnknown') }}</span>
            </div>
          </template>
          <template v-else>
            <span class="text-base-content/50 text-xs">{{ $t('routeTestRuleUnknown') }}</span>
          </template>
          <!-- 改分流:测试结果是当前目标的才给 -->
          <ConnectionTargetRoutingButton
            v-if="hasResult && !actualError && actualTargetIsCurrent"
            :target="target"
          />
          <template
            v-if="hasResult && !actualError && !ruleView.skipped && (!ruleView.notSeen || mode === 'kernel')"
            #details
          >
            <template v-if="!ruleView.notSeen">
              <p
                v-if="ruleView.rule"
                class="text-base-content/50 font-mono text-[11px] break-all"
              >{{ ruleView.rule }}</p>
              <p v-else>{{ $t('routeRuleNoIndex') }}</p>
              <p v-if="ruleView.noDomain">{{ $t('routeRuleNoDomainNote') }}</p>
            </template>
            <!-- 「不能用右列补齐左列缺失的终端条件」只在内核诊断模式(左列没有终端来源)时成立,上游同此条件 -->
            <p v-if="mode === 'kernel'">{{ $t('routeRuleDiffBody') }}</p>
          </template>
        </RouteStage>

        <!-- ③ 业务入口 -->
        <RouteStage
          :index="3"
          side="left"
          :mobile-order="3"
          :label="$t('routeStageEntry')"
          :state="ruleEntry.state"
          :badge="rule ? $t('routeEntryConfigPredicted') : undefined"
          badge-tone="muted"
        >
          <template v-if="!rule || ruleError">
            <span class="text-base-content/50 text-xs">{{ ruleError ? '—' : $t('routeCmpWaiting') }}</span>
          </template>
          <template v-else>
            <span class="font-medium">{{ ruleEntry.value }}</span>
            <span class="text-base-content/60 text-xs">{{ ruleEntry.sub }}</span>
          </template>
          <template
            v-if="ruleEntry.detail.length"
            #details
          >
            <p
              v-for="line in ruleEntry.detail"
              :key="line"
            >
              {{ line }}
            </p>
          </template>
        </RouteStage>
        <RouteStage
          :index="3"
          side="right"
          :mobile-order="13"
          :label="$t('routeStageEntry')"
          :state="actualEntry.state"
          :badge="actualEntry.badge"
          :badge-tone="actualEntry.tone"
        >
          <template v-if="!hasResult || actualError">
            <span class="text-base-content/50 text-xs">{{ placeholderText }}</span>
          </template>
          <template v-else>
            <span class="font-medium">{{ actualEntry.value }}</span>
            <span
              v-if="actualEntry.sub"
              class="text-base-content/60 text-xs"
            >{{ actualEntry.sub }}</span>
          </template>
          <!-- 模拟终端:列出这条连接的系统转发证据(conntrack 原文、路由查询、NAT、nft 旁路集合、内核连接表) -->
          <template
            v-if="hasResult && !actualError && (actualEntry.detail || (mode === 'terminal' ? entryEvidence.length > 0 : !dnsSkipped))"
            #details
          >
            <!-- 内核诊断:一句话说明放在详情里(主行只留「面板回环入站」) -->
            <p
              v-if="actualEntry.detail"
              :class="actualEntry.state === 'pending' ? 'route-note' : ''"
            >{{ actualEntry.detail }}</p>
            <template v-if="mode === 'terminal'">
              <p
                v-for="(e, i) in entryEvidence"
                :key="`${i}-${e.text}`"
                :class="[e.mono ? 'font-mono text-[11px]' : '', e.warn ? 'route-note' : '']"
              ><span
                v-if="e.label"
                class="text-base-content/50 mr-1"
              >{{ e.label }}</span>{{ e.text }}</p>
            </template>
            <p v-else-if="!dnsSkipped">{{ $t('routeTestDomainTargetNote') }}</p>
          </template>
        </RouteStage>

        <!-- ② DNS 解析 -->
        <RouteStage
          :index="2"
          side="left"
          :mobile-order="4"
          :label="$t('routeStageDns')"
          :state="ruleDns.state"
          :badge="ruleDns.badge"
          :badge-tone="ruleDns.tone"
        >
          <template v-if="!rule || ruleError">
            <span class="text-base-content/50 text-xs">{{ ruleError ? '—' : $t('routeCmpWaiting') }}</span>
          </template>
          <template v-else-if="ruleDns.kind === 'skip'">
            <span class="font-medium">{{ $t('routeDnsNone') }}</span>
            <span class="text-base-content/60 text-xs">{{ $t('routeDnsNoneSub', { kind: kindText }) }}</span>
          </template>
          <template v-else-if="ruleDns.kind === 'error'">
            <span class="font-medium">{{ $t('routeDnsUnknown') }}</span>
            <span class="text-base-content/60 text-xs">{{ ruleDns.message }}</span>
          </template>
          <template v-else-if="ruleDns.kind === 'reject'">
            <span class="badge badge-sm badge-error badge-soft w-fit">{{ $t('penetrationBlockedTitle') }}</span>
          </template>
          <template v-else>
            <span class="font-medium">{{ ruleDns.rewrite ? $t('routeDnsRewrite') : ruleDns.viaProxy ? $t('routeTestDnsProxy') : $t('routeTestDnsDirect') }}</span>
            <span class="text-base-content/60 font-mono text-xs">{{ ruleDns.serverLine }}</span>
            <span
              v-if="ruleDns.resolvedShort"
              class="text-base-content/60 text-xs"
            >{{ ruleDns.resolvedShort }}</span>
            <span
              v-if="ruleDns.rewrite"
              class="basis-full text-xs"
            >{{ ruleDns.rewrite }}</span>
          </template>
          <template
            v-if="ruleDns.kind === 'decision'"
            #details
          >
            <p><span class="text-base-content/50">{{ $t('routeDnsResolver') }}</span> <span class="font-mono">{{ ruleDns.tag }}</span></p>
            <p v-if="ruleDns.resolvedLine">{{ ruleDns.resolvedLine }}</p>
            <div
              v-if="ruleDns.detour"
              class="flex flex-wrap items-center gap-x-1.5"
            >
              <span class="text-base-content/50">{{ $t('routeDnsPolicyVia') }}</span>
              <ProxyName :name="ruleDns.detour" />
            </div>
            <p>{{ $t('routeDnsTerminalNote') }}</p>
            <p
              v-for="line in ruleDns.assumptions || []"
              :key="line"
              class="route-note"
            >{{ line }}</p>
            <p
              v-for="line in ruleDns.assumptionsSame || []"
              :key="line"
            >{{ line }}</p>
          </template>
        </RouteStage>
        <RouteStage
          :index="2"
          side="right"
          :mobile-order="14"
          :label="$t('routeStageDns')"
          :state="actualDns.state"
          :badge="actualDns.badge"
          :badge-tone="actualDns.tone"
        >
          <template v-if="!hasResult || actualError">
            <span class="text-base-content/50 text-xs">{{ placeholderText }}</span>
          </template>
          <template v-else-if="actualDns.kind === 'skip'">
            <span class="font-medium">{{ $t('routeDnsNone') }}</span>
            <span class="text-base-content/60 text-xs">{{ $t('routeDnsNoneSub', { kind: kindText }) }}</span>
          </template>
          <template v-else-if="actualDns.kind === 'error'">
            <span class="font-medium">{{ $t('routeDnsUnknown') }}</span>
            <span class="text-base-content/60 text-xs">{{ actualDns.message }}</span>
          </template>
          <template v-else-if="actualDns.kind === 'reject'">
            <span class="badge badge-sm badge-error badge-soft w-fit">{{ $t('penetrationBlockedTitle') }}</span>
          </template>
          <template v-else>
            <!-- 模拟终端问的是 LAN 的 DNS(DHCP 发下来的那台);内核诊断是内核自己的直连 / 代理解析器 -->
            <span class="font-medium">{{ actualDns.label || (actualDns.lan ? $t('routeTermDnsLan') : actualDns.rewrite ? $t('routeDnsRewrite') : actualDns.viaProxy ? $t('routeTestDnsProxy') : $t('routeTestDnsDirect')) }}</span>
            <span class="text-base-content/60 font-mono text-xs">{{ actualDns.serverLine }}</span>
            <span
              v-if="actualDns.rewrite"
              class="basis-full text-xs"
            >{{ actualDns.rewrite }}</span>
            <span
              v-if="actualDns.v4"
              class="text-xs"
              :class="actualDns.v4.tone === 'pending' ? 'text-base-content/80 font-medium' : actualDns.v4.tone === 'good' ? 'text-success' : 'text-base-content/60'"
            >{{ actualDns.v4.text }}</span>
            <span
              v-if="actualDns.v6 && actualDns.v6.queried"
              class="text-xs"
              :class="actualDns.v6.tone === 'pending' ? 'text-base-content/80 font-medium' : actualDns.v6.tone === 'good' ? 'text-success' : 'text-base-content/60'"
            >· {{ actualDns.v6.text }}</span>
          </template>
          <template
            v-if="actualDns.kind === 'decision'"
            #details
          >
            <p
              v-if="actualDns.kernelLine"
              :class="actualDns.kernelWarn ? 'route-note' : 'text-base-content/80'"
            >{{ actualDns.kernelLine }}</p>
            <p
              v-if="actualDns.stale"
              class="route-note"
            >{{ actualDns.stale }}</p>
            <p v-if="actualDns.v6 && !actualDns.v6.queried">{{ actualDns.v6.text }}</p>
            <p v-if="actualDns.tag"><span class="text-base-content/50">{{ $t('routeDnsResolver') }}</span> <span class="font-mono">{{ actualDns.tag }}</span></p>
            <div
              v-if="actualDns.chain?.length"
              class="flex flex-wrap items-center gap-x-1.5 gap-y-1"
            >
              <span class="text-base-content/50">{{ $t('routeDnsPolicyVia') }}</span>
              <template
                v-for="(hop, i) in actualDns.chain"
                :key="`${hop}-${i}`"
              >
                <ArrowRightCircleIcon
                  v-if="i > 0"
                  class="text-base-content/40 h-4 w-4 shrink-0"
                />
                <ProxyName :name="hop" />
              </template>
            </div>
            <p
              v-for="note in actualDns.notes || []"
              :key="note.text"
              :class="note.warn ? 'route-note' : ''"
            >{{ note.text }}</p>
            <p
              v-for="line in actualDns.assumptions || []"
              :key="line"
              class="route-note"
            >{{ line }}</p>
            <p
              v-for="line in actualDns.assumptionsSame || []"
              :key="line"
            >{{ line }}</p>
            <div
              v-if="actualDns.answers?.length"
              class="flex flex-wrap items-center gap-1"
            >
              <span class="text-base-content/50">A</span>
              <span
                v-for="ip in actualDns.answers"
                :key="ip"
                class="badge badge-sm badge-ghost font-mono"
              >{{ ip }}</span>
            </div>
            <div
              v-if="actualDns.answers6?.length"
              class="flex flex-wrap items-center gap-1"
            >
              <span class="text-base-content/50">AAAA</span>
              <span
                v-for="ip in actualDns.answers6"
                :key="'6' + ip"
                class="badge badge-sm badge-outline font-mono"
              >{{ ip }}</span>
            </div>
          </template>
        </RouteStage>

        <!-- ① 发起访问 -->
        <RouteStage
          :index="1"
          side="left"
          :mobile-order="5"
          :label="$t('routeStageStart')"
          :badge="kindText"
          badge-tone="muted"
          first
        >
          <span class="font-mono font-medium break-all">{{ target }}</span>
          <span class="text-base-content/60 basis-full text-xs">{{ $t('routeStartSourceUnspecified') }} · {{ port ? $t('routeStartPort', { port }) : $t('routeStartPortUnspecified') }}</span>
        </RouteStage>
        <RouteStage
          :index="1"
          side="right"
          :mobile-order="15"
          :label="$t('routeStageStart')"
          :state="termBlock ? 'pending' : 'ok'"
          :badge="kindText"
          badge-tone="muted"
          first
        >
          <!-- 设备不具备模拟条件 / 虚拟终端没建起来:主行只留结论和改用内核诊断的按钮,原因放详情,不自动退回 -->
          <template v-if="termBlock">
            <span class="font-medium">{{ termBlock.kind === 'incapable' ? $t('routeTermNotCapable') : $t('routeTermSetupFailed') }}</span>
            <button
              type="button"
              class="btn btn-outline btn-xs"
              @click="switchMode('kernel')"
            >{{ $t('routeTermUseKernel') }}</button>
          </template>
          <template v-else-if="mode === 'terminal'">
            <span class="font-medium">{{ terminal?.source ? $t('routeStartVirtual', { name: terminal.source.name }) : $t('routeModeTerminal') }}</span>
            <span class="text-base-content/60 font-mono text-xs break-all">{{ terminal?.exit?.method || probeMethod }} {{ terminal?.exit?.url || `${target}${port ? `:${port}` : ''}` }}</span>
            <span
              v-if="!terminal?.source"
              class="text-base-content/60 basis-full text-xs"
            >{{ $t('routeStartVirtualPending') }}</span>
          </template>
          <template v-else>
            <span class="font-medium">{{ $t('routeStartPanel') }}</span>
            <span
              v-if="actual?.exit.url"
              class="text-base-content/60 font-mono text-xs break-all"
            >{{ actual.exit.method || probeMethod }} {{ actual.exit.url }}</span>
            <span
              v-else
              class="text-base-content/60 text-xs"
            >{{ target }}{{ port ? `:${port}` : '' }}</span>
          </template>
          <template #details>
            <template v-if="termBlock">
              <p class="route-note">{{ termBlock.kind === 'incapable' ? $t('routeTermNotCapableSub', { missing: missingText }) : termBlock.message }}</p>
              <!-- 虚拟化平台(ESXi 等)要把端口组的「混杂模式」设为接受,否则虚拟网口收不到回包 -->
              <p v-if="termBlock.kind === 'setup'">{{ $t('routeTermSetupFailedHint') }}</p>
              <p>{{ $t('routeTermNoFallbackNote') }}</p>
            </template>
            <template v-else-if="mode === 'terminal'">
              <p v-if="terminal?.source">{{ $t('routeStartVirtualSub', { ip: terminal.source.ip }) }}</p>
              <p>{{ $t('routeStartVirtualDetail') }}</p>
              <p
                v-if="terminal?.source"
                class="font-mono"
              >{{ $t('routeStartVirtualLease', { mac: terminal.source.mac, gateway: terminal.source.gateway, dns: terminal.source.dns.join(' ') }) }}</p>
              <p
                v-if="terminal?.source?.override"
                class="route-note"
              >{{ $t('routeStartVirtualOverride', { gateway: terminal.source.override.gateway, ip: terminal.source.gateway }) }}</p>
            </template>
            <template v-else>
              <p>{{ $t('routeStartPanelDetail') }}</p>
              <p>{{ $t('routeModeKernelHint') }}</p>
              <p
                v-if="actual?.context"
                class="route-note"
              >{{ $t('routeTestSourceNotProbed', { ip: actual.context.sourceIp }) }}</p>
            </template>
          </template>
        </RouteStage>

  </div>
  <ConnectionTargetRoutingDialog v-model="routingTarget" :port="port ?? undefined" />
</template>

<script lang="ts">
import type { OpenboxTerminalCapability } from '@/api/openbox'
// 设备能力只问一次(同一次会话里不会变),各个查询共用
let capabilityPromise: Promise<OpenboxTerminalCapability> | null = null
</script>

<script setup lang="ts">
import type { OpenboxDnsAssumption, OpenboxPenetrationResult, OpenboxRouteTest, OpenboxRuleAssumption, OpenboxTerminalEntry, OpenboxTerminalMissing, OpenboxTerminalTest } from '@/api/openbox'
import { fetchTerminalCapability, queryPenetration, testRoute, testTerminal, type OpenboxProbeMethod } from '@/api/openbox'
import ConnectionTargetRoutingButton from '@/components/connections/ConnectionTargetRoutingButton.vue'
import ConnectionTargetRoutingDialog from '@/components/connections/ConnectionTargetRoutingDialog.vue'
import { OPEN_TARGET_ROUTING } from '@/components/connections/targetRoutingKey'
import ProxyName from '@/components/proxies/ProxyName.vue'
import RouteChainHops from '@/components/proxies/RouteChainHops.vue'
import RouteStage from '@/components/rules/RouteStage.vue'
import type { RouteStageState, RouteStageTone } from '@/components/rules/RouteStage.vue'
import { serviceStatus } from '@/composables/kernelService'
import { vEaseHeight } from '@/directives/easeHeight'
import { dismissNotification, showNotification } from '@/helper/notification'
import { ruleTypeLabelKey } from '@/helper/ruleType'
import { outboundDisplayName, proxyMap } from '@/store/proxies'
import { ArrowPathIcon, ArrowRightCircleIcon, BoltIcon, MapIcon, NoSymbolIcon } from '@heroicons/vue/24/outline'
import { computed, nextTick, onBeforeUnmount, provide, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'

// target 是拿去查规则 / DNS 的主机名;port 只给真实访问用
const props = defineProps<{ target: string; port?: number | null }>()
const emit = defineEmits<{ matched: [index: number | null] }>()
const { t } = useI18n()
// 请求失败统一走右上角通知（v0.1.512，与上游同 key）；站内只留「—」，不再内联错误原文
const RULE_ERROR_KEY = 'route-comparison-rule-error'
const ACTUAL_ERROR_KEY = 'route-comparison-actual-error'

// 「改分流」按钮点开的弹窗:按钮是从祖先 provide 的函数打开的,这个页面自己接住
const routingTarget = ref('')
provide(OPEN_TARGET_ROUTING, (target: string) => {
  routingTarget.value = target
})

// ---------- 规则路由(推算) ----------
const rule = ref<OpenboxPenetrationResult | null>(null)
// 现在显示的规则查询结果是针对哪个目标的(输入已经变了、结果还是上一个目标的时候,不给「改分流」)
const ruleTarget = ref('')
const ruleLoading = ref(false)
const ruleError = ref('')
let ruleTimer = 0
let ruleSeq = 0
let disposed = false
const runRule = async () => {
  window.clearTimeout(ruleTimer)
  const mine = ++ruleSeq
  const queried = props.target
  const queriedPort = props.port ?? undefined
  ruleLoading.value = true
  ruleError.value = ''
  dismissNotification(RULE_ERROR_KEY)
  try {
    const r = await queryPenetration(queried, queriedPort)
    if (disposed || mine !== ruleSeq || queried !== props.target || queriedPort !== (props.port ?? undefined)) return
    rule.value = r
    ruleTarget.value = queried
    dismissNotification(RULE_ERROR_KEY)
    emit('matched', r.matched ? r.matched.index : null)
  } catch (err) {
    if (disposed || mine !== ruleSeq || queried !== props.target || queriedPort !== (props.port ?? undefined)) return
    rule.value = null
    emit('matched', null)
    const message = t('penetrationQueryFailed', { message: err instanceof Error ? err.message : String(err) })
    ruleError.value = message
    showNotification({ content: message, key: RULE_ERROR_KEY, type: 'alert-error', raw: true })
  } finally {
    if (!disposed && mine === ruleSeq) {
      ruleLoading.value = false
      void nextTick(() => {
        if (!disposed && mine === ruleSeq && !ruleLoading.value) startReveal('left')
      })
    }
  }
}

// ---------- 真实路由:模拟终端(默认)/ 内核诊断 ----------
type ActualMode = 'terminal' | 'kernel'
// Docker 旁路由(容器)里建不了虚拟 LAN 终端:默认内核诊断,并隐藏「模拟终端」
const isContainer = computed(() => serviceStatus.value?.platform === 'container')
const mode = ref<ActualMode>(serviceStatus.value?.platform === 'container' ? 'kernel' : 'terminal')
watch(isContainer, (c) => {
  if (c && mode.value === 'terminal') switchMode('kernel')
})
const probeMethod = ref<OpenboxProbeMethod>('GET')
const capability = ref<OpenboxTerminalCapability | null>(null)
const terminal = ref<OpenboxTerminalTest | null>(null)
const actual = ref<OpenboxRouteTest | null>(null)
const actualLoading = ref(false)
const actualError = ref('')
let actualTimer = 0
let actualSeq = 0
const loadCapability = async () => {
  if (!capabilityPromise) {
    capabilityPromise = fetchTerminalCapability().catch((err) => {
      capabilityPromise = null
      throw err
    })
  }
  const cap = await capabilityPromise
  capability.value = cap
  return cap
}
const runActual = async () => {
  window.clearTimeout(actualTimer)
  const mine = ++actualSeq
  const queried = props.target
  const queriedPort = props.port ?? undefined
  const queriedMode = mode.value
  const queriedMethod = probeMethod.value
  const current = () => !disposed && mine === actualSeq && queried === props.target && queriedPort === (props.port ?? undefined) && queriedMode === mode.value && queriedMethod === probeMethod.value
  actualLoading.value = true
  actualError.value = ''
  dismissNotification(ACTUAL_ERROR_KEY)
  resetReveal('right')
  try {
    if (queriedMode === 'terminal') {
      const cap = await loadCapability()
      if (!current()) return
      // 不具备条件:停在这里如实提示,不悄悄改跑内核诊断
      if (!cap.ok) { terminal.value = null; dismissNotification(ACTUAL_ERROR_KEY); return }
      const r = await testTerminal(queried, queriedPort, queriedMethod)
      if (!current()) return
      terminal.value = r
      dismissNotification(ACTUAL_ERROR_KEY)
    } else {
      const r = await testRoute(queried, queriedPort, queriedMethod)
      if (!current()) return
      actual.value = r
      dismissNotification(ACTUAL_ERROR_KEY)
    }
  } catch (err) {
    if (!current()) return
    actual.value = null
    terminal.value = null
    const message = (err instanceof Error ? err.message : String(err)) || t('routeCmpPillFailed')
    actualError.value = message
    showNotification({ content: message, key: ACTUAL_ERROR_KEY, type: 'alert-error', raw: true })
  } finally {
    if (current()) {
      actualLoading.value = false
      void nextTick(() => {
        if (current() && !actualLoading.value) startReveal('right')
      })
    }
  }
}
const switchMode = (m: ActualMode) => {
  if (mode.value === m) return
  mode.value = m
  actualError.value = ''
  dismissNotification(ACTUAL_ERROR_KEY)
  window.clearTimeout(actualTimer)
  void runActual()
}
// 规则推算 400ms、真实访问 600ms 去抖;目标变化时立刻让旧请求失效、收起 loading 和结果,防止旧结果写回新目标
watch(
  () => [props.target, props.port] as const,
  () => {
    window.clearTimeout(ruleTimer)
    window.clearTimeout(actualTimer)
    ++ruleSeq
    ++actualSeq
    ruleLoading.value = false
    actualLoading.value = false
    rule.value = null
    ruleError.value = ''
    actual.value = null
    terminal.value = null
    actualError.value = ''
    dismissNotification(RULE_ERROR_KEY)
    dismissNotification(ACTUAL_ERROR_KEY)
    ruleTimer = window.setTimeout(runRule, 400)
    actualTimer = window.setTimeout(runActual, 600)
  },
  { immediate: true },
)
onBeforeUnmount(() => {
  disposed = true
  ++ruleSeq
  ++actualSeq
  window.clearTimeout(ruleTimer)
  window.clearTimeout(actualTimer)
  dismissNotification(RULE_ERROR_KEY)
  dismissNotification(ACTUAL_ERROR_KEY)
})

// ---------- 通用 ----------
type Tone = RouteStageTone
// ② 这一站的显示模型:左右两列共用一个形状,没有的字段就空着(模板里不做联合类型收窄)
interface DnsView {
  kind: 'none' | 'skip' | 'error' | 'reject' | 'decision'
  state: RouteStageState
  badge?: string
  tone: Tone
  message?: string
  viaProxy?: boolean
  // lan:模拟终端问的是 LAN 的 DNS(不是内核的解析器)
  lan?: boolean
  serverLine?: string
  tag?: string
  detour?: string
  // 命中的 DNS 重写:「原域名 → 目标」
  rewrite?: string
  // 规则推算时向内核 DNS 解析到的结果:resolvedShort 跟在主行后面,resolvedLine 是详情里的完整一句
  resolvedShort?: string
  resolvedLine?: string
  v4?: { text: string; tone: Tone }
  // queried:档案开了 IPv6、这次真的查了 AAAA;没查的(未开启 IPv6)不占主行,进详情
  v6?: { text: string; tone: Tone; queried: boolean }
  notes?: Array<{ text: string; warn?: boolean }>
  chain?: string[]
  // 模拟终端:主行标签按内核实际用的解析器写(代理 DNS / 直连 DNS / FakeIP …),截不到内核过程时才是 LAN DNS
  label?: string
  // 模拟终端:内核侧的解析流程一句(从内核日志截的):节点(X) → TCP 1.1.1.1 / 10.0.0.1 → UDP 上游
  kernelLine?: string
  kernelWarn?: boolean
  answers?: string[]
  answers6?: string[]
  stale?: string
  // 没给来源时按"不在该来源"跳过的 DNS 规则:assumptions 是会改变解析器的(提示),assumptionsSame 是结果一样的(一句带过)
  assumptions?: string[]
  assumptionsSame?: string[]
}
interface DetailLine { text: string; mono?: boolean; warn?: boolean; label?: string }
const toneClass = (tone: Tone | undefined) => {
  switch (tone) {
    case 'good': return 'badge-success badge-soft'
    case 'proxy': return 'badge-info badge-soft'
    // 待确认用实底(黄底深字):badge-soft 的黄字在浅色主题上看不清
    case 'pending': return 'badge-warning'
    case 'error': return 'badge-error badge-soft'
    default: return 'badge-ghost'
  }
}
const typeLabel = (type: string) => t(ruleTypeLabelKey(type))
// 查询目标是域名 / IPv4 / IPv6:决定 ① 的标签和 ②「无需 DNS」的措辞
const targetKind = computed<'domain' | 'ipv4' | 'ipv6'>(() => {
  const v = props.target
  if (/^\d{1,3}(\.\d{1,3}){3}$/.test(v)) return 'ipv4'
  if (v.includes(':')) return 'ipv6'
  return 'domain'
})
const kindText = computed(() => t(targetKind.value === 'domain' ? 'routeKindDomain' : targetKind.value === 'ipv4' ? 'routeKindIpv4' : 'routeKindIpv6'))
const listOf = (v: unknown): string[] => (Array.isArray(v) ? v.map(String) : v === undefined || v === null ? [] : [String(v)])
// 命中 DNS 重写时的一句:「DNS 重写:services.googleapis.cn → services.googleapis.com」
const rewriteLineOf = (r?: { source: string; domain: string; addresses: string[] }) => {
  if (!r || !r.source) return ''
  return t('routeDnsRewriteHit', { source: r.source, target: r.domain || r.addresses.join(', ') })
}
const serverLineOf = (s?: { tag: string; type?: string; server?: string }) => {
  if (!s) return ''
  const type = s.type === 'local' ? 'local' : s.type || ''
  return [type && s.server ? `${type.toUpperCase()} ${s.server}` : type || s.server].filter(Boolean).join(' ')
}
// HTTP 状态码翻译成人话:2xx 正常;3xx 跳转;4xx 站点能到但拒了请求;5xx 站点能到但它自己出错
const statusText = (code: number) => {
  const exact = t(`httpStatus_${code}`)
  if (exact !== `httpStatus_${code}`) return exact
  const family = `httpStatus_${Math.floor(code / 100)}xx`
  const text = t(family)
  return text === family ? '' : text
}
const statusTone = (code: number): Tone => (code < 400 ? 'good' : 'pending')
// 访问失败的原因翻译成人话
const errorText = (raw: string) => {
  if (/^dns: /i.test(raw)) return t('routeTermDnsFailed', { message: raw.replace(/^dns:\s*/i, '') })
  if (/timeout/i.test(raw)) return t('routeTestErrTimeout')
  if (/^inbound:/i.test(raw)) return t('routeTestErrInbound')
  if (/^CONNECT:/i.test(raw)) return t('routeTestErrConnect', { detail: raw.replace(/^CONNECT:\s*/i, '') })
  if (/connection closed|ECONNRESET/i.test(raw)) return t('routeTestErrClosed')
  if (/ECONNREFUSED/i.test(raw)) return t('routeTestErrRefused')
  return raw
}

// ---------- 左列:规则路由 ----------
// 链路:策略组站点集的名字已经在「规则匹配」那一站写过了,链路第一跳和它同名就去掉,只留后面的
const ruleChain = computed(() => {
  const r = rule.value
  if (!r) return []
  const base = r.chain?.length ? r.chain : r.finalOutbound ? [r.finalOutbound] : []
  const rest = r.owner?.kind === 'policy' && base[0] === r.owner.name ? base.slice(1) : base
  return rest.length ? rest : base
})
// 这次查询最终是不是走直连出口(链路最后一跳的类型是 direct);推算失败或被规则拒绝算否
const exitsDirect = computed(() => {
  const r = rule.value
  if (!r || r.matchError || r.matched?.action === 'reject') return false
  const leaf = r.chain?.length ? r.chain[r.chain.length - 1] : r.finalOutbound || ''
  return Boolean(leaf) && proxyMap.value[leaf]?.type?.toLowerCase() === 'direct'
})
// 命中规则的归属:站点集在代理页里有同名组就显示成组名,没有就当文字;前置自定义分流直接显示名字;
// 内置规则按 name 取文案;服务端没给 owner 的老版本,退回 ownerName / 最终出站
const BUILTIN_OWNER_KEYS: Record<string, string> = {
  private: 'routeOwnerBuiltinPrivate',
  ntp: 'routeOwnerBuiltinNtp',
  nodes: 'routeOwnerBuiltinNodes',
  clients: 'routeOwnerBuiltinClients',
  kernel: 'routeOwnerBuiltinKernel',
  other: 'routeOwnerBuiltinOther',
}
const ownerView = computed<{ proxy: string; text: string }>(() => {
  const owner = rule.value?.owner
  if (owner) {
    if (owner.kind === 'policy') {
      return proxyMap.value[owner.name] ? { proxy: owner.name, text: '' } : { proxy: '', text: owner.name }
    }
    if (owner.kind === 'custom') return { proxy: '', text: owner.name }
    return { proxy: '', text: t(BUILTIN_OWNER_KEYS[owner.name] || 'routeOwnerBuiltinOther') }
  }
  const fallback = rule.value?.matched?.ownerName || rule.value?.finalOutbound || ''
  if (!fallback) return { proxy: '', text: '' }
  return proxyMap.value[fallback] ? { proxy: fallback, text: '' } : { proxy: '', text: fallback }
})
// 具体命中的第一条条目(规则集解码出来的,或站点集里手写的),跟在站点集名后面显示
const ruleReject = computed(() => rule.value?.matched?.action === 'reject')
// 推算里按"不满足它"跳过的规则,写成一行人话:第 N 条只在<条件>时生效(<去向>);查询没给<信息>,按不满足它的情况推算
const needWord = (n: string) =>
  t(n === 'sourceIp' ? 'routeNeedSourceIp' : n === 'sourceMac' ? 'routeNeedSourceMac' : n === 'port' ? 'routeNeedPort' : n === 'destIp' ? 'routeNeedDestIp' : 'routeNeedIpVersion')
// 单个地址的 /32、/128 不显示,多个用顿号连
const hostList = (list: string[]) => list.map((c) => c.replace(/\/(32|128)$/, '')).join(t('routeListJoin'))
const assumptionLine = (a: OpenboxRuleAssumption) => {
  const r = a.rule
  const scope = a.needs.map((n) => {
    if (n === 'sourceIp') return t('routeAssumeSource', { cidrs: hostList(listOf(r.source_ip_cidr)) })
    if (n === 'sourceMac') return t('routeAssumeSourceMac', { macs: listOf(r.source_mac_address).join(t('routeListJoin')) })
    if (n === 'port') return t('routeAssumePort', { ports: [...listOf(r.port), ...listOf(r.port_range)].join(t('routeListJoin')) })
    if (n === 'destIp') {
      // 目标 IP 落在这些集合 / 网段里:规则集名、手写的网段、私有地址
      const sets = [...listOf(r.rule_set)]
      if (listOf(r.ip_cidr).length) sets.push(hostList(listOf(r.ip_cidr)))
      if (r.ip_is_private) sets.push(t('penetrationRulePrivateIp'))
      return t('routeAssumeDestIp', { sets: sets.join(t('routeListJoin')) })
    }
    return t('routeAssumeIpVersion', { v: String(r.ip_version ?? '') })
  }).join(t('routeNeedJoin'))
  const outcome = a.action === 'reject' ? t('routeAssumeReject') : a.outbound ? t('routeAssumeOutbound', { outbound: outboundDisplayName(a.outbound) }) : a.action || ''
  const needs = a.needs.map(needWord).join(t('routeNeedJoin'))
  if (a.sameOutcome) return t('routeRuleAssumedSame', { index: a.index + 1, scope, outcome })
  // 只差目标 IP 的规则:这次没有解析到域名的地址,不用再列「查询没给什么」
  if (a.needs.length === 1 && a.needs[0] === 'destIp') return t('routeRuleAssumedDestIp', { index: a.index + 1, scope, outcome })
  return t('routeRuleAssumed', { index: a.index + 1, scope, outcome, needs })
}
// 会改变出口的前提(relevant)才影响这次推算的结论;去向和结果一样的(same)只在详情里一句带过
const ruleAssumptions = computed(() => {
  const list = rule.value?.assumed || []
  return { relevant: list.filter((a) => !a.sameOutcome).map(assumptionLine), same: list.filter((a) => a.sameOutcome).map(assumptionLine) }
})
const dnsAssumptionLines = (list?: OpenboxDnsAssumption[]) => {
  const line = (a: OpenboxDnsAssumption) => {
    const outcome = a.action === 'reject' ? t('routeAssumeReject') : a.server ? t('routeAssumeDnsServer', { server: a.server }) : ''
    // 按终端 MAC 分流的规则:没给终端来源,认不出是哪台终端
    if (a.sourceMac?.length) {
      const macs = a.sourceMac.join(t('routeListJoin'))
      return a.sameOutcome ? t('routeDnsAssumedSameMac', { index: a.ruleIndex + 1, macs, outcome }) : t('routeDnsAssumedMac', { index: a.ruleIndex + 1, macs, outcome })
    }
    const cidrs = hostList(a.sourceIpCidr || [])
    return a.sameOutcome ? t('routeDnsAssumedSame', { index: a.ruleIndex + 1, cidrs, outcome }) : t('routeDnsAssumed', { index: a.ruleIndex + 1, cidrs, outcome })
  }
  return { relevant: (list || []).filter((a) => !a.sameOutcome).map(line), same: (list || []).filter((a) => a.sameOutcome).map(line) }
}
const conditionText = computed(() => {
  const r = (rule.value?.matched?.rule || {}) as Record<string, unknown>
  if (r.ip_is_private) return t('penetrationRulePrivateIp')
  return Object.entries(r)
    .filter(([k]) => !['outbound', 'action'].includes(k))
    .map(([k, v]) => `${k}=${Array.isArray(v) ? v.join(' ') : String(v)}`)
    .join('  ')
})
const rulePill = computed<{ text: string; tone: Tone }>(() => {
  if (ruleError.value) return { text: t('routeCmpPillFailed'), tone: 'error' }
  if (!rule.value) return { text: '…', tone: 'muted' }
  if (rule.value.matchError) return { text: t('routeCmpPillUnknown'), tone: 'pending' }
  if (ruleAssumptions.value.relevant.length) return { text: t('routeCmpPillAssumed'), tone: 'pending' }
  return { text: t('routeCmpPillPredicted'), tone: 'good' }
})
const ruleDns = computed<DnsView>(() => {
  const d = rule.value?.dns
  if (!rule.value || ruleError.value) return { kind: 'none', state: 'ok', tone: 'muted' }
  if (!d || 'skipped' in d) return { kind: 'skip', state: 'skip', badge: t('routeDnsSkippedBadge'), tone: 'muted' }
  if ('error' in d) return { kind: 'error', state: 'pending', badge: t('routeDnsUnknown'), tone: 'pending', message: d.error }
  if (d.rejected) return { kind: 'reject', state: 'ok', badge: t('routeDnsPredicted'), tone: 'muted' }
  // 推算时向内核 DNS 解析到了什么:占位地址 / N 个地址 / 没解析到
  const res = rule.value.resolved
  const resolvedShort = res ? (res.fakeIp ? t('routeDnsResolvedFakeIpShort') : res.addresses.length ? t('routeDnsResolvedShort', { count: res.addresses.length }) : t('routeDnsResolveFailedShort')) : ''
  const resolvedLine = res
    ? res.fakeIp
      ? t('routeDnsResolvedFakeIp')
      : res.addresses.length
        ? t('routeDnsResolvedAddresses', { list: res.addresses.join(t('routeListJoin')) })
        : t('routeDnsResolveFailed', { error: res.error || '' })
    : ''
  return {
    kind: 'decision', state: 'ok', badge: t('routeDnsPredicted'), tone: 'muted',
    viaProxy: Boolean(d.viaProxy), serverLine: serverLineOf(d.server) || d.server?.tag || '', tag: d.server?.tag || '', detour: d.server?.detour || '',
    rewrite: rewriteLineOf(d.rewrite),
    assumptions: dnsAssumptionLines(d.assumed).relevant, assumptionsSame: dnsAssumptionLines(d.assumed).same,
    resolvedShort, resolvedLine,
  }
})
// ③ 左:入口是配置状态,不是本目标的观测——只有目标是 IP、且命中的规则集正好在旁路集合里,才能说它会在入口旁路
const ruleEntry = computed(() => {
  const f = rule.value?.firstLayer
  if (!rule.value || ruleError.value) return { state: 'ok' as RouteStageState, value: '', sub: '', detail: [] as string[] }
  if (!f) return { state: 'pending' as RouteStageState, value: t('routeEntryUnknown'), sub: t('routeEntryNoMeta'), detail: [] as string[] }
  // 入口预匹配:新连接的首包由内核按前置自定义分流规则预判(节点服务器 / 直连终端直接在入口放行,
  // 其余要看是不是命中前置规则才进内核)。服务端给了 preMatch 就按它说,不再按旁路集合推算。
  const pre = rule.value.preMatch
  if (pre) {
    const why =
      pre.reason === 'fakeip'
        ? t('routePreMatchWhyFakeIp')
        : pre.reason === 'port'
          ? pre.port === 53
            ? t('routePreMatchWhyDns')
            : t('routePreMatchWhyPort', { port: pre.port ?? '' })
          : pre.reason === 'ip'
            ? t('routePreMatchWhyIp', { cidr: pre.cidr || '' })
            : pre.reason === 'set'
              ? t('routePreMatchWhySet', { tag: pre.tag || '' })
              : ''
    const detail = [t('routePreMatchDetail'), pre.ipUnknown ? t('routePreMatchIpUnknown') : ''].filter(Boolean)
    if (pre.verdict === 'bypass') {
      return { state: 'ok' as RouteStageState, value: t(pre.kind === 'nodes' ? 'routePreMatchNodes' : 'routePreMatchTerminal'), sub: '', detail }
    }
    if (pre.verdict === 'kernel') {
      return { state: 'ok' as RouteStageState, value: t('routePreMatchKernel', { why }), sub: '', detail }
    }
    return { state: 'pending' as RouteStageState, value: t('routePreMatchUnknown', { error: pre.error || '' }), sub: '', detail }
  }
  // 入口默认放行:走代理的域名拿占位地址进内核,其余地址不在「进内核」名单里就在入口放行
  if (f.entryMode?.mode === 'whitelist') {
    const need = [
      t('routeEntryNeedFakeIp'),
      ...(f.entryMode.needSets || []),
      ...(f.entryMode.needCidrs ? [t('routeEntryNeedCidrs', { count: f.entryMode.needCidrs })] : []),
    ].join(', ')
    return {
      state: 'ok' as RouteStageState,
      value: t('routeEntryWhitelist'),
      sub: '',
      detail: [t('routeEntryWhitelistNeed', { list: need }), t('routeEntryWhitelistDetail')],
    }
  }
  // 没用默认放行时,服务端说明了原因,跟在各条详情后面
  const whyBlacklist = f.entryMode?.reason ? t('routeEntryWhyBlacklist', { reason: f.entryMode.reason }) : ''
  if (!f.nativeBypass?.enabled) {
    // 按 IP 查、最终走直连、而且有直连 IP 规则:入口旁路没开,这个地址会先进内核再放行
    if (targetKind.value !== 'domain' && exitsDirect.value && Number(f.directIpBypassCount) > 0) {
      return { state: 'pending' as RouteStageState, value: t('routeEntryDirectIp'), sub: '', detail: [t('routeEntryDirectIpDetail'), whyBlacklist].filter(Boolean) }
    }
    // 按域名查、最终不走直连:域名在内核里就分流了,和旁路无关
    if (targetKind.value === 'domain' && !exitsDirect.value) {
      return { state: 'ok' as RouteStageState, value: t('routeEntryKernel'), sub: '', detail: [whyBlacklist].filter(Boolean) }
    }
    // 按域名查、最终走直连、内核直接回真实地址(直连应答):是否放行要看应答,这里说不准
    if (targetKind.value === 'domain' && f.entryMode?.directAnswer) {
      return { state: 'pending' as RouteStageState, value: t('routeEntryDirectAnswer'), sub: t('routeEntryNoBypass'), detail: [t('routeEntryDirectAnswerDetail'), whyBlacklist].filter(Boolean) }
    }
    return { state: 'ok' as RouteStageState, value: t('routeEntryKernel'), sub: t('routeEntryNoBypass'), detail: [t('ruleLookupFirstLayerBypassOff', { reason: f.nativeBypass?.reason || '' }), whyBlacklist].filter(Boolean) }
  }
  const sets = f.nativeBypass.sets
  const bypassOn = t('ruleLookupFirstLayerBypassOn', { sets: sets.join(', '), via: f.nativeBypass.via === 'route' ? t('ruleLookupFirstLayerViaRoute') : 'nft' })
  const hit = targetKind.value === 'domain' ? '' : listOf((rule.value.matched?.rule as Record<string, unknown> | undefined)?.rule_set).find((s) => sets.includes(s)) || ''
  if (hit) return { state: 'ok' as RouteStageState, value: t('routeEntryBypassHit', { set: hit }), sub: '', detail: [bypassOn, whyBlacklist].filter(Boolean) }
  return { state: 'pending' as RouteStageState, value: t('routeEntryBypassUndetermined'), sub: '', detail: [bypassOn, t('routeEntryBypassUndeterminedDetail'), whyBlacklist].filter(Boolean) }
})
const ruleMatch = computed<{ state: RouteStageState; badge?: string; tone: Tone }>(() => {
  const r = rule.value
  if (!r || ruleError.value) return { state: 'ok', tone: 'muted' }
  if (r.matchError) return { state: 'pending', badge: t('penetrationRuleUnknown'), tone: 'pending' }
  if (r.matched) return { state: 'ok', badge: t('routeRuleMatchedBadge', { index: r.matched.index + 1 }), tone: r.matched.action === 'reject' ? 'error' : 'good' }
  return { state: 'ok', badge: t('routeRuleFallbackBadge'), tone: 'muted' }
})
const ruleExit = computed<{ state: RouteStageState; badge?: string; tone: Tone }>(() => {
  const r = rule.value
  if (!r || ruleError.value) return { state: 'ok', tone: 'muted' }
  if (r.matchError) return { state: 'pending', badge: t('routeExitStatusPending'), tone: 'pending' }
  if (ruleReject.value) return { state: 'ok', badge: t('routeExitBlocked'), tone: 'error' }
  const out = r.finalOutbound || ''
  const leaf = r.chain?.length ? r.chain[r.chain.length - 1] : out
  const isDirect = Boolean(leaf) && proxyMap.value[leaf]?.type?.toLowerCase() === 'direct'
  return { state: 'ok', badge: t(isDirect ? 'routeExitDirect' : 'routeExitProxy'), tone: isDirect ? 'good' : 'proxy' }
})

// ---------- 右列:两种测法共用的骨架 ----------
// 模拟终端的有效结果:具备条件、虚拟终端建起来了、真的发了一次访问
const termResult = computed(() => {
  const tr = terminal.value
  return tr && tr.capable && !tr.setupError && tr.exit ? tr : null
})
// 模拟终端跑不了的原因:设备不具备条件(列出缺什么)/ 虚拟终端没建起来(原因原文)
const termBlock = computed<{ kind: 'incapable'; missing: OpenboxTerminalMissing[] } | { kind: 'setup'; message: string } | null>(() => {
  if (mode.value !== 'terminal') return null
  if (capability.value && !capability.value.ok) return { kind: 'incapable', missing: capability.value.missing }
  const tr = terminal.value
  if (tr && !tr.capable) return { kind: 'incapable', missing: tr.missing || [] }
  if (tr && tr.setupError) return { kind: 'setup', message: tr.setupError }
  return null
})
const missingText = computed(() => {
  const b = termBlock.value
  const list = b && b.kind === 'incapable' ? b.missing : []
  return list.map((m) => t(`routeTermMissing_${m}`)).join(t('routeListJoin'))
})
const hasResult = computed(() => (mode.value === 'terminal' ? Boolean(termResult.value) : Boolean(actual.value)))
// 真实路由的测试结果是不是针对当前目标的(输入变了、结果还是上一个目标的时候,不给「改分流」)
const actualTargetIsCurrent = computed(() => {
  const r = mode.value === 'terminal' ? termResult.value : actual.value
  return !!r?.target && r.target.toLowerCase() === props.target.toLowerCase()
})
const placeholderText = computed(() => (actualError.value ? '—' : actualLoading.value ? t('routeExitStatusTesting') : termBlock.value ? '—' : t('routeCmpWaiting')))
const actualPill = computed<{ text: string; tone: Tone }>(() => {
  if (actualError.value) return { text: t('routeCmpPillFailed'), tone: 'error' }
  const b = termBlock.value
  if (b) return b.kind === 'incapable' ? { text: t('routeTermPillIncapable'), tone: 'pending' } : { text: t('routeTermPillSetupFailed'), tone: 'error' }
  const e = mode.value === 'terminal' ? termResult.value?.exit : actual.value?.exit
  if (!e) return { text: t('routeExitStatusTesting'), tone: 'muted' }
  if (e.error) return { text: t('routeExitStatusFailed'), tone: 'error' }
  if (e.status !== undefined && e.status < 300) return { text: t('routeExitStatusSuccess'), tone: 'good' }
  if (e.status !== undefined && e.status < 400) return { text: t('routeExitStatusReachable'), tone: 'good' }
  if (e.status !== undefined) return { text: t('routeExitStatusReachable'), tone: 'pending' }
  return { text: t('routeExitStatusPending'), tone: 'pending' }
})

// ---------- 右列:内核诊断(回环 mixed 入站) ----------
const dnsSkipped = computed(() => Boolean(actual.value && actual.value.dns && 'skipped' in actual.value.dns))
const actualDecision = computed(() => {
  const d = actual.value?.dns
  return d && 'ruleIndex' in d ? d : null
})
const actualExitIp = computed(() => actual.value?.exit.destinationIP || actual.value?.exit.connectTo || '')
// 本地这次解析的答案是线路对端的 fake-ip:应答者就是 detour 此刻落到的那个节点
const fakeIpHop = computed(() => (actual.value?.resolve?.fakeIp && !actual.value.resolve.fakeIpLocal && actual.value.resolve.fakeIpFrom) || '')
const kernelDns = computed<DnsView>(() => {
  const a = actual.value
  if (!a || actualError.value) return { kind: 'none', state: 'ok', tone: 'muted' }
  const d = a.dns
  if (!d || 'skipped' in d) return { kind: 'skip', state: 'skip', badge: t('routeDnsSkippedBadge'), tone: 'muted' }
  if ('error' in d) return { kind: 'error', state: 'pending', badge: t('routeDnsUnknown'), tone: 'pending', message: d.error }
  if (d.rejected) return { kind: 'reject', state: 'ok', badge: t('routeDnsMeasured'), tone: 'muted' }
  const r = a.resolve
  const answers = r?.answers || []
  const answers6 = r?.answers6 || []
  const v4 = answers.length
    ? { text: t('routeDnsV4Ok', { count: answers.length }), tone: 'good' as Tone }
    : r?.error ? { text: t('routeDnsV4Failed', { message: r.error }), tone: 'pending' as Tone } : { text: t('routeDnsV4Empty'), tone: 'pending' as Tone }
  const v6 = !r || r.answers6 === undefined
    ? { text: t('routeDnsV6NotQueried'), tone: 'muted' as Tone, queried: false }
    : answers6.length ? { text: t('routeDnsV6Ok', { count: answers6.length }), tone: 'good' as Tone, queried: true }
      : r.error6 ? { text: t('routeDnsV6Failed', { message: r.error6 }), tone: 'muted' as Tone, queried: true } : { text: t('routeDnsV6Empty'), tone: 'muted' as Tone, queried: true }
  const notes: Array<{ text: string; warn?: boolean }> = []
  const serverAddr = d.server?.server || d.server?.tag || ''
  if (fakeIpHop.value) {
    notes.push({ text: `${fakeIpHop.value}:${t('routeTestFakeIpAnswered')}`, warn: true })
    notes.push({ text: t('routeTestFakeIpIntercepted', { server: serverAddr }) })
  } else if (r?.cached) notes.push({ text: t('routeTestDnsCached', { ttl: r.ttl ?? '?' }), warn: true })
  else if (answers.length) notes.push({ text: t('routeTestAnsweredBy', { server: serverAddr }) })
  if (r?.fakeIpLocal) notes.push({ text: t('routeTestFakeIpLocal') })
  else if (r?.fakeIp && !fakeIpHop.value) notes.push({ text: t('routeTestFakeIpUpstream'), warn: true })
  const chain = d.server?.detour ? (d.runtimeChain?.length ? d.runtimeChain : [d.server.detour]) : []
  const failed = !answers.length && !answers6.length
  return {
    kind: 'decision',
    state: failed ? 'pending' : 'ok',
    badge: r ? `${r.ms} ms` : t('routeDnsMeasured'),
    tone: failed ? 'pending' : 'good',
    viaProxy: Boolean(d.viaProxy), serverLine: serverLineOf(d.server) || d.server?.tag || '', tag: d.server?.tag || '',
    rewrite: rewriteLineOf(d.rewrite),
    v4, v6, notes, chain, answers, answers6,
    stale: d.stale ? t(d.stale === 'direct' ? 'routeTestDnsStaleDirect' : 'routeTestDnsStaleProxy') : '',
    assumptions: dnsAssumptionLines(d.assumed).relevant, assumptionsSame: dnsAssumptionLines(d.assumed).same,
  }
})
// ③ 右(内核诊断):只有连接表里认出了这条连接,才能说"经过了内核"
const kernelEntry = computed(() => {
  const e = actual.value?.exit
  if (!e || actualError.value) return { state: 'ok' as RouteStageState, value: '', sub: '', detail: '', badge: undefined as string | undefined, tone: 'muted' as Tone }
  if (e.chains?.length || e.rule || e.destinationIP) return { state: 'ok' as RouteStageState, value: t('routeEntryPanelInbound'), sub: '', detail: t('routeEntryPanelKernel'), badge: t('routeEntryEntered'), tone: 'good' as Tone }
  if (e.error && /^inbound:/i.test(e.error)) return { state: 'pending' as RouteStageState, value: t('routeEntryUnknown'), sub: '', detail: t('routeTestErrInbound'), badge: t('routeEntryUnknown'), tone: 'pending' as Tone }
  if (e.notSeen) return { state: 'pending' as RouteStageState, value: t('routeEntryPanelNotSeen'), sub: '', detail: t(e.error ? 'routeTestNotSeenFailed' : 'routeTestNotSeen'), badge: t('routeEntryUnknown'), tone: 'pending' as Tone }
  return { state: 'pending' as RouteStageState, value: t('routeEntryUnknown'), sub: '', detail: e.connectionsError || '', badge: t('routeEntryUnknown'), tone: 'pending' as Tone }
})
// 走节点、拿到的是真实 IP:节点按它直接连。这个地址是不是节点位置就近的 CDN,看那次解析是经节点问的还是直连问的
const exitNodeNote = computed(() => {
  const e = actual.value?.exit
  // 答案是内核自己发的占位地址(FakeIP)时,出口 IP 是占位地址,不是这条线路解析出来的真实 CDN 地址,
  // 这里不能按「节点拿到的是 IP」去说(上游 Mn 里同样有 resolve.fakeIp 这一条)
  if (!e?.viaProxy || actual.value?.resolve?.fakeIp || fakeIpHop.value) return null
  const ip = e.destinationIP || e.connectTo
  if (!ip) return null
  const viaProxyDns = Boolean(actualDecision.value?.viaProxy)
  if (actual.value?.resolve?.cached) return { text: t('routeTestExitByIpCached', { ip }), warn: true }
  return { text: t(viaProxyDns ? 'routeTestExitByIp' : 'routeTestExitByIpDirectDns', { ip }), warn: !viaProxyDns }
})

// ---------- 右列:模拟终端 ----------
// ② 模拟终端的 DNS:问的是 LAN 的 DNS(DHCP 发下来的那台,一般就是路由器的 dnsmasq);
//    详情里说这条查询是谁应答的(conntrack 证据)以及 dnsmasq 按转发清单会把它交给谁(配置推算)
const termDns = computed<DnsView>(() => {
  const tr = termResult.value
  if (!tr) return { kind: 'none', state: 'ok', tone: 'muted' }
  const d = tr.dns
  if (!d || 'skipped' in d) return { kind: 'skip', state: 'skip', badge: t('routeDnsSkippedBadge'), tone: 'muted' }
  const answers = d.answers || []
  const answers6 = d.answers6 || []
  const v4 = answers.length
    ? { text: t('routeDnsV4Ok', { count: answers.length }), tone: 'good' as Tone }
    : d.error ? { text: t('routeDnsV4Failed', { message: d.error }), tone: 'pending' as Tone } : { text: t('routeDnsV4Empty'), tone: 'pending' as Tone }
  const v6 = d.answers6 === undefined
    ? { text: t('routeDnsV6NotQueried'), tone: 'muted' as Tone, queried: false }
    : answers6.length ? { text: t('routeDnsV6Ok', { count: answers6.length }), tone: 'good' as Tone, queried: true }
      : d.error6 ? { text: t('routeDnsV6Failed', { message: d.error6 }), tone: 'muted' as Tone, queried: true } : { text: t('routeDnsV6Empty'), tone: 'muted' as Tone, queried: true }
  const notes: Array<{ text: string; warn?: boolean }> = []
  const ev = tr.dnsEvidence
  if (ev) {
    if (ev.hijacked) notes.push({ text: t('routeTermDnsHijacked', { server: ev.answeredBy }), warn: true })
    else if (ev.flows) notes.push({ text: t('routeTermDnsAnsweredBy', { server: ev.answeredBy }) })
    else notes.push({ text: t('routeTermDnsNoFlow'), warn: true })
  }
  const f = tr.dnsForward
  if (f) {
    if (f.plan === 'all') notes.push({ text: t('routeTermDnsForwardAll') })
    else if (f.forward === 'kernel') notes.push({ text: t('routeTermDnsForwardKernel', { suffix: f.suffix || '', to: f.to || '' }) })
    else if (f.forward === 'upstream') notes.push({ text: t('routeTermDnsForwardUpstream') })
  }
  // 下一层:进内核之后的实际处理(内核日志实录)。主行标签和地址按内核实际用的解析器写,第二行一句流程:
  // 节点(自建 | 美国-TUD-01) → TCP 1.1.1.1 / 10.0.0.1 → UDP 211.139.29.150。没截到就说清楚为什么看不到,不推算
  const k = tr.kernelDns
  let kernelLine = ''
  let kernelWarn = false
  let tag = ''
  let chain: string[] = []
  let label = ''
  let serverLine = `UDP ${d.server}`
  if (k && k.seen) {
    tag = k.server?.tag || ''
    chain = k.viaProxy ? (k.chain.length ? k.chain : [k.server?.detour || '']).filter(Boolean) : []
    const server = k.server && k.server.server ? `${(k.server.type || '').toUpperCase()} ${k.server.server}${k.server.port ? `:${k.server.port}` : ''}`.trim() : tag
    // 内核自己的 FakeIP:域名不在这边解析,连接进内核后把域名交给出站节点(连接记录里的叶子),由节点那边的 DNS 解析
    const exitNode = tr.kernel?.chains?.length ? tr.kernel.chains[tr.kernel.chains.length - 1] : ''
    if (k.result === 'action') { label = t('routeTermKdnsLabelAction'); serverLine = ''; kernelLine = t('routeTermKdnsFlowAction', { action: k.action }) }
    else if (k.fakeIpLocal) { label = t('routeTermKdnsLabelFakeIp'); serverLine = t('routeTermKdnsFakeIpServer'); kernelLine = exitNode ? t('routeTermKdnsFlowFakeIpLocal', { node: exitNode }) : t('routeTermKdnsFlowFakeIpLocalNoNode', { ip: k.answers[0] || '' }) }
    else if (k.fakeIp && k.viaProxy) { label = t('routeTestDnsProxy'); serverLine = server; kernelLine = t('routeTermKdnsFlowProxy', { node: k.outbound || chain[chain.length - 1] || '', server }); kernelWarn = true }
    else if (k.rewrite) { label = t('routeDnsRewrite'); serverLine = server; kernelLine = t('routeTermKdnsFlowRewrite', { server }) }
    else if (k.viaProxy) { label = t('routeTestDnsProxy'); serverLine = server; kernelLine = k.outbound ? t('routeTermKdnsFlowProxy', { node: k.outbound, server }) : t('routeTermKdnsFlowProxyGroup', { detour: k.server?.detour || '', server }) }
    else { label = t('routeTestDnsDirect'); serverLine = server; kernelLine = t('routeTermKdnsFlowDirect', { lan: d.server, server }) }
    // 上游 v0.1.496:规则序号为 null 但日志里给了规则文本时,用「内核 DNS 规则命中」而不是「没有命中任何规则」——
    // 有些内核版本只给规则内容不给序号,当成「没命中」会误导。
    if (k.ruleIndex === null && k.ruleText) notes.push({ text: t('routeTermKdnsRuleMatched', { cond: k.ruleText }) })
    else notes.push({ text: k.ruleIndex === null ? t('routeTermKdnsFinal') : t('routeTermKdnsRule', { index: k.ruleIndex + 1, cond: k.ruleText }) })
    if (k.fakeIpLocal) notes.push({ text: t('routeTermKdnsFakeIpNote', { ip: k.answers[0] || '', node: exitNode || '?' }) })
    else if (k.fakeIp && k.viaProxy) notes.push({ text: `${k.outbound || chain[chain.length - 1] || ''}:${t('routeTestFakeIpAnswered')}`, warn: true })
    else if (k.result === 'exchanged') notes.push({ text: t('routeTermKdnsExchanged', { rcode: k.rcode, ttl: k.ttl ?? '?', ms: k.ms ?? '?' }) })
    else if (k.result === 'cached') notes.push({ text: t('routeTermKdnsCached', { ttl: k.ttl ?? '?' }), warn: true })
    else if (k.result === 'optimistic') notes.push({ text: t('routeTermKdnsOptimistic'), warn: true })
    else if (k.result === 'failed') notes.push({ text: t('routeTermKdnsFailed', { message: k.error }), warn: true })
    else if (k.result === 'pending') notes.push({ text: t('routeTermKdnsPending'), warn: true })
    if (k.fakeIp && !k.viaProxy && !k.fakeIpLocal) notes.push({ text: t('routeTestFakeIpUpstream'), warn: true })
    if (k.v6) {
      if (k.v6.result === 'rejected') notes.push({ text: t('routeTermKdnsV6Rejected') })
      else if (k.v6.result === 'failed') notes.push({ text: t('routeTermKdnsFailed', { message: k.v6.error }), warn: true })
      else if (k.v6.answers.length) notes.push({ text: t('routeTermKdnsV6Ok', { count: k.v6.answers.length }) })
    }
  } else if (k) {
    if (k.reason === 'no-log') notes.push({ text: t('routeTermKdnsNoLog', { error: k.error || '' }), warn: true })
    else if (k.reason === 'unsupported-log') {
      // 内核是 mihomo:日志里没有 DNS 追踪记录。能按已部署配置推算就显示推算走向,
      // 探测拿到 FakeIP 占位地址时单独说明(它不是真解析结果)。
      const c = k.configured
      if (k.probeFakeIp) {
        kernelLine = t('routeTermKdnsMihomoLegacyFakeIp', { ip: answers[0] || '' })
      } else if (c) {
        const srv = c.server
        const target = srv
          ? [
            srv.type === 'LOCAL' && !srv.server ? 'local' : `${(srv.type || '').toUpperCase()} ${srv.server || ''}${srv.port ? `:${srv.port}` : ''}`.trim() || srv.tag || '',
          ].filter(Boolean).join(' ')
          : ''
        const head = t('routeTestDnsProxy')
        kernelLine = t('routeTermKdnsMihomoLegacyConfigured', { target: [head, target].filter(Boolean).join(' ') })
        if (c.ruleKey) notes.push({ text: t('routeTermKdnsMihomoConfiguredRule', { cond: c.ruleKey }) })
      }
      notes.push({ text: t('routeTermKdnsMihomoUnsupportedLog'), warn: true })
    } else if (f && f.forward === 'upstream') notes.push({ text: t('routeTermKdnsNotEntered') })
    else notes.push({ text: t('routeTermKdnsNotSeen'), warn: true })
  }
  const failed = !answers.length && !answers6.length
  return {
    kind: 'decision',
    state: failed ? 'pending' : 'ok',
    badge: `${d.ms} ms`,
    tone: failed ? 'pending' : 'good',
    lan: true, label, serverLine, tag,
    v4, v6, notes, chain, kernelLine, kernelWarn, answers, answers6,
  }
})
// ③ 模拟终端的入口:按系统证据判(见 server/system/lan-probe.mjs 的 classifyEntry)
const reasonKey: Record<string, string> = {
  'no-conntrack': 'routeTermReasonNoConntrack',
  'dnat-elsewhere': 'routeTermReasonDnatElsewhere',
  'no-route': 'routeTermReasonNoRoute',
  'route-tun': 'routeTermReasonRouteTun',
  'not-connected': 'routeTermReasonNotConnected',
  'no-connection': 'routeTermReasonNoConnection',
  'evidence-failed': 'routeTermReasonEvidenceFailed',
}
const reasonText = (e: OpenboxTerminalEntry) => {
  const key = reasonKey[e.reason || '']
  return key ? t(key, { to: e.rewrittenTo || '', error: e.error || '' }) : e.reason || ''
}
const termEntry = computed(() => {
  const tr = termResult.value
  const e = tr?.entry
  if (!tr || !e) return { state: 'ok' as RouteStageState, value: '', sub: '', detail: '', badge: undefined as string | undefined, tone: 'muted' as Tone }
  if (e.kind === 'bypass') return { state: 'ok' as RouteStageState, value: t('routeTermEntryBypass'), sub: t('routeTermEntryBypassSub', { device: e.device || '' }), detail: '', badge: t('routeTermBypassed'), tone: 'good' as Tone }
  if (e.kind === 'kernel') {
    const sub = e.via === 'redirect'
      ? t('routeTermEntryRedirectSub', { port: e.redirectPort ?? '' })
      : e.via === 'tun' ? t('routeTermEntryTunSub', { device: e.evidence.tunDevice || 'tun' }) : t('routeTermEntrySeenSub')
    return { state: 'ok' as RouteStageState, value: t('routeEntryKernel'), sub, detail: '', badge: t('routeEntryEntered'), tone: 'good' as Tone }
  }
  return { state: 'pending' as RouteStageState, value: t('routeTermEntryUnknown'), sub: reasonText(e), detail: '', badge: t('routeEntryUnknown'), tone: 'pending' as Tone }
})
const entryEvidence = computed<DetailLine[]>(() => {
  const tr = termResult.value
  const e = tr?.entry
  if (!tr || !e) return []
  const ev = e.evidence || {}
  const out: DetailLine[] = []
  if (ev.autoRedirect !== undefined) out.push({ text: t(ev.autoRedirect ? 'routeTermEvAutoRedirect' : 'routeTermEvTunOnly') })
  if (ev.conntrack) out.push({ label: 'conntrack', text: ev.conntrack, mono: true })
  else out.push({ text: t('routeTermReasonNoConntrack'), warn: true })
  if (ev.route) out.push({ label: t('routeTermEvRoute'), text: ev.route, mono: true })
  if (e.kind === 'bypass') out.push({ text: e.masquerade ? t('routeTermEvMasq', { device: e.device || '', address: tr.exit?.forward?.address || '' }) : t('routeTermEvNoMasq') })
  const ip = tr.exit?.connectTo || ''
  if (ev.set) out.push({ text: t(ev.setHit ? 'routeTermEvSetHit' : 'routeTermEvSetMiss', { ip, set: ev.set }), warn: e.kind === 'bypass' && !ev.setHit })
  else out.push({ text: t('routeTermEvNoSet') })
  out.push({ text: ev.kernelConn ? t('routeTermEvKernelSeen', { inbound: tr.kernel?.inbound || '' }) : t('routeTermEvKernelNone') })
  if (ev.kernelError) out.push({ text: ev.kernelError, warn: true })
  if (e.kind === 'unknown') out.push({ text: reasonText(e), warn: true })
  return out
})

// ---------- 右列:按当前测法选一份 ----------
const actualDns = computed<DnsView>(() => (mode.value === 'terminal' ? termDns.value : kernelDns.value))
const actualEntry = computed(() => (mode.value === 'terminal' ? termEntry.value : kernelEntry.value))
// ④:旁路命中 → 跳过;进了内核 → 连接表里的归属和规则原文;进了内核却没找到 → 说明
const ruleView = computed(() => {
  if (mode.value === 'terminal') {
    const tr = termResult.value
    const e = tr?.entry
    if (!tr || !e) return { skipped: false, notSeen: false, owner: '', rule: '', noDomain: false }
    if (e.kind === 'bypass') return { skipped: true, notSeen: false, owner: '', rule: '', noDomain: false }
    const k = tr.kernel
    if (e.kind === 'kernel' && !k?.seen) return { skipped: false, notSeen: true, owner: '', rule: '', noDomain: false }
    return { skipped: false, notSeen: false, owner: k?.chains?.[0] || '', rule: k?.rule || '', noDomain: Boolean(k?.noDomain) }
  }
  const e = actual.value?.exit
  return { skipped: false, notSeen: false, owner: e?.chains?.[0] || '', rule: e?.rule || '', noDomain: Boolean(e?.noDomain) }
})
const actualRule = computed<{ state: RouteStageState; badge?: string; tone: Tone }>(() => {
  if (!hasResult.value || actualError.value) return { state: 'ok', tone: 'muted' }
  const v = ruleView.value
  if (v.skipped) return { state: 'skip', badge: t('routeTermRuleSkipped'), tone: 'muted' }
  if (v.notSeen) return { state: 'pending', badge: t('routeEntryUnknown'), tone: 'pending' }
  if (v.rule || v.owner) return { state: 'ok', badge: t('routeRuleRecord'), tone: 'muted' }
  return { state: 'pending', badge: t('routeEntryUnknown'), tone: 'pending' }
})
// ⑤:旁路 → "系统转发,经 WAN 设备直接出去";进内核 → 内核记录的链路;都带 HTTP 结果
// 「规则匹配」那一站已经写了连接归属(链路第一跳),出口这一站就不再重复,只留后面的;只有一跳时原样保留
const withoutOwnerHop = (chains: string[]) => (chains.length > 1 ? chains.slice(1) : chains)
const exitView = computed(() => {
  if (mode.value === 'terminal') {
    const tr = termResult.value
    const x = tr?.exit
    if (!tr || !x) return { chains: [] as string[], status: undefined as number | undefined, error: '', ms: undefined as number | undefined, forward: null as { device: string; gateway: string } | null, challenge: '' }
    const forward = tr.entry?.kind === 'bypass' ? { device: x.forward?.device || tr.entry.device || '', gateway: x.forward?.gateway || tr.entry.gateway || '' } : null
    return { chains: withoutOwnerHop(tr.kernel?.chains || []), status: x.status, error: x.error || '', ms: x.ms, forward, challenge: x.challenge || '' }
  }
  const e = actual.value?.exit
  return { chains: withoutOwnerHop(e?.chains || []), status: e?.status, error: e?.error || '', ms: e?.ms, forward: null, challenge: e?.challenge || '' }
})
const actualExit = computed<{ state: RouteStageState; badge?: string; tone: Tone }>(() => {
  if (!hasResult.value || actualError.value) return { state: 'ok', tone: 'muted' }
  const v = exitView.value
  const badge = v.ms !== undefined ? `${v.ms} ms` : undefined
  if (v.error) return { state: 'pending', badge, tone: 'error' }
  // 被人机验证拦下的 403:请求通了,线路没问题,不按失败显示
  if (v.challenge) return { state: 'ok', badge, tone: 'good' }
  if (v.status !== undefined && v.status >= 400) return { state: 'ok', badge, tone: 'pending' }
  return { state: 'ok', badge, tone: 'good' }
})
const exitDetails = computed<DetailLine[]>(() => {
  const out: DetailLine[] = []
  if (mode.value === 'terminal') {
    const tr = termResult.value
    const x = tr?.exit
    if (!tr || !x) return out
    if (x.error) out.push({ text: t('routeTestRequestFailed', { message: errorText(x.error) }), warn: true })
    if (x.connectTo) out.push({ text: t('routeExitTarget', { ip: x.connectTo }), mono: true })
    if (tr.source && x.localPort) out.push({ text: t('routeTermExitLocalPort', { ip: tr.source.ip, port: x.localPort }), mono: true })
    if (x.forward) out.push({ text: t('routeTermExitForwardAddress', { device: x.forward.device, address: x.forward.address || '—' }), mono: true })
    if (exitView.value.forward?.gateway) out.push({ text: t('routeTermExitGateway', { gateway: exitView.value.forward.gateway }), mono: true })
    if (x.challenge === 'cloudflare') out.push({ text: t('routeTestChallengeCloudflare'), warn: true })
    // 内核回了 FakeIP 占位地址时地址不是线路解析出来的,不说「节点拿到的是 IP」(上游同条件:内核 DNS 真解析过)
    const kd = tr.kernelDns
    if (tr.kernel?.seen && tr.kernel.viaProxy && x.connectTo && kd?.seen && !kd.fakeIpLocal) {
      out.push({ text: t(kd.viaProxy ? 'routeTestExitByIp' : 'routeTestExitByIpDirectDns', { ip: x.connectTo }), warn: !kd.viaProxy })
    }
    return out
  }
  const a = actual.value
  if (!a) return out
  if (a.exit.error) out.push({ text: t('routeTestRequestFailed', { message: errorText(a.exit.error) }), warn: true })
  if (a.exit.challenge === 'cloudflare') out.push({ text: t('routeTestChallengeCloudflare'), warn: true })
  if (actualExitIp.value) out.push({ text: t('routeExitTarget', { ip: actualExitIp.value }), mono: true })
  if (a.exit6) out.push({ text: `IPv6 ${a.exit6.connectTo}: ${a.exit6.ok ? `HTTP ${a.exit6.status} · ${a.exit6.ms}ms` : t('routeTestRequestFailed', { message: errorText(a.exit6.error || '') })}`, warn: !a.exit6.ok })
  if (exitNodeNote.value) out.push({ text: exitNodeNote.value.text, warn: exitNodeNote.value.warn })
  return out
})

// ---------- 出场动画:两列各站从下往上一站接一站亮起 ----------
// 查询 / 测试开始时该列先藏起来(只留站号圆圈和主线),结果回来后主线自下而上生长,圆圈、文字、箭头在主线经过时淡入;
// 右列等左列放完再放
const gridRef = ref<HTMLElement>()
const hidden = reactive({ left: true, right: true })
const REVEAL_MS = 700
const FADE_MS = 240
const EASE = 'cubic-bezier(0.23, 1, 0.32, 1)'
const revealAnims: Record<'left' | 'right', Animation[]> = { left: [], right: [] }
let rightQueued = false
let leftDoneAt = 0
const midY = (el: Element) => {
  const r = el.getBoundingClientRect()
  return (r.top + r.bottom) / 2
}
const resetReveal = (side: 'left' | 'right') => {
  for (const a of revealAnims[side]) a.cancel()
  revealAnims[side] = []
  hidden[side] = true
  if (side === 'right') rightQueued = false
}
const playReveal = (side: 'left' | 'right', grid: HTMLElement, list: Animation[]) => {
  const cells = Array.from(grid.querySelectorAll<HTMLElement>(`.route-cell-${side}[data-stage]`)).sort(
    (a, b) => Number(a.dataset.stage) - Number(b.dataset.stage),
  )
  const lines = cells.map((c) => c.querySelector<HTMLElement>(':scope > .route-line'))
  const rects = lines.map((l) => l?.getBoundingClientRect())
  const total = rects.reduce((n, r) => n + (r ? r.height : 0), 0)
  if (!total) return
  const perPx = REVEAL_MS / total
  const base = side === 'right' ? Math.max(0, leftDoneAt - performance.now()) : 0
  let done = 0
  cells.forEach((cell, i) => {
    const line = lines[i]
    const rect = rects[i]
    // 主线长到某个 y 的时刻
    const reachAt = (y: number) => {
      if (!rect) return base + done * perPx
      const grown = Math.min(Math.max(rect.bottom - y, 0), rect.height)
      return base + (done + grown) * perPx
    }
    if (line && rect) {
      list.push(
        line.animate([{ transform: 'scaleY(0)' }, { transform: 'scaleY(1)' }], {
          duration: rect.height * perPx,
          delay: base + done * perPx,
          easing: 'linear',
          fill: 'backwards',
        }),
      )
      line.style.transformOrigin = 'bottom'
    }
    const marker = cell.querySelector<HTMLElement>(':scope > .route-marker')
    const textDelay = reachAt(marker ? midY(marker) : rect ? rect.bottom : 0)
    for (const child of Array.from(cell.children) as HTMLElement[]) {
      if (child === line) continue
      if (child.classList.contains('route-marker')) {
        list.push(child.animate([{ opacity: 0, scale: 0.6 }, { opacity: 1, scale: 1 }], { duration: FADE_MS, delay: textDelay, easing: EASE, fill: 'backwards' }))
      } else if (child.classList.contains('route-rise')) {
        list.push(child.animate([{ opacity: 0 }, { opacity: 1 }], { duration: FADE_MS, delay: reachAt(midY(child)), easing: EASE, fill: 'backwards' }))
      } else {
        list.push(child.animate([{ opacity: 0, translate: '0 6px' }, { opacity: 1, translate: '0 0' }], { duration: FADE_MS, delay: textDelay, easing: EASE, fill: 'backwards' }))
      }
    }
    done += rect ? rect.height : 0
  })
  if (side === 'left') {
    leftDoneAt = performance.now() + REVEAL_MS + FADE_MS
    if (rightQueued) {
      rightQueued = false
      startReveal('right')
    }
  }
}
const startReveal = (side: 'left' | 'right') => {
  const grid = gridRef.value
  if (!grid) return
  if (side === 'right' && hidden.left) {
    rightQueued = true
    return
  }
  for (const a of revealAnims[side]) a.cancel()
  const list: Animation[] = []
  revealAnims[side] = list
  hidden[side] = false
  void nextTick(() => {
    if (revealAnims[side] === list) playReveal(side, grid, list)
  })
}
watch(
  () => [props.target, props.port],
  () => {
    resetReveal('left')
    resetReveal('right')
  },
)
onBeforeUnmount(() => {
  for (const a of [...revealAnims.left, ...revealAnims.right]) a.cancel()
})
</script>

<style scoped>
.route-cell {
  order: var(--m-order);
  border-color: color-mix(in srgb, var(--color-base-300) 60%, transparent);
}
/* 需要留意的长句:不用黄字(浅色主题上看不清),用淡黄底 + 左侧色条,正文仍是正常文字色 */
.route-note {
  display: block;
  border-left: 2px solid var(--color-warning);
  background-color: color-mix(in srgb, var(--color-warning) 12%, transparent);
  border-radius: 0 0.375rem 0.375rem 0;
  padding: 0.125rem 0.5rem;
  color: color-mix(in srgb, var(--color-base-content) 85%, transparent);
}
/* 列头图标:和各站的圆圈同一列(left 0.9rem)、同样 1.75rem 大;垂直居中于标题 + 副标题那两行(pt 0.75rem + (2.25rem − 1.75rem)/2) */
.route-head-icon {
  position: absolute;
  left: 0.9rem;
  top: 1.125rem;
  width: 1.75rem;
  height: 1.75rem;
}
.route-head {
  background-color: var(--color-base-100);
  border-top-left-radius: var(--app-radius-panel, 1.25rem);
  border-top-right-radius: var(--app-radius-panel, 1.25rem);
  border-bottom: 1px solid color-mix(in srgb, var(--color-base-300) 60%, transparent);
}
@media (min-width: 768px) {
  .route-cell {
    order: 0;
  }
}
/* 出场前:该列各站只留圆圈和主线(透明),文字等动画放 */
.route-hide-left :deep(.route-cell-left[data-stage] > *),
.route-hide-right :deep(.route-cell-right[data-stage] > *) {
  opacity: 0;
}
.route-hide-left :deep(.route-cell-left[data-stage] > :not(.route-line, .route-marker, .route-rise)),
.route-hide-right :deep(.route-cell-right[data-stage] > :not(.route-line, .route-marker, .route-rise)) {
  display: none;
}
</style>
