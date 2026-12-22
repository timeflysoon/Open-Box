<template>
  <section
    v-if="data?.enabled"
    class="card bg-base-100 border-base-300/60 border app-card-inset @container"
  >
    <div class="mb-[var(--app-card-space)] flex flex-wrap items-start justify-between gap-2">
      <div class="flex flex-col gap-1">
        <h2 class="text-base font-semibold">{{ $t('dfOverview') }}</h2>
        <p class="text-base-content/60 text-xs">
          {{ $t('dfScope') }}
          <span
            v-if="!data.connected"
            class="text-warning"
          >{{ $t('dfDisconnected') }}</span>
        </p>
      </div>
    </div>
    <div class="grid grid-cols-2 app-card-gap @[800px]:grid-cols-4">
      <div class="app-overview-chart-card bg-base-100 border-base-300/60 flex flex-col app-card-inset rounded-xl border">
        <div class="flex items-center justify-between gap-1.5">
          <div class="text-base-content/60 text-xs">{{ $t('dfAverage') }}</div>
          <div class="shrink-0 self-start text-right text-lg font-bold whitespace-nowrap tabular-nums lg:text-xl">
            {{ data.averageMs === null ? '—' : Math.round(data.averageMs) }}<span
              v-if="data.averageMs !== null"
              class="text-base-content/50 ml-1 text-xs font-normal"
              >ms</span
            >
          </div>
        </div>
        <div class="app-overview-chart-plot mt-[var(--app-card-space)]">
          <DnsSparkline
            :values="data.hourly.map((h) => (h.timed ? h.elapsed / h.timed : 0))"
            class="text-primary"
          />
        </div>
      </div>
      <div class="app-overview-chart-card bg-base-100 border-base-300/60 flex flex-col app-card-inset rounded-xl border">
        <div class="flex items-center justify-between gap-1.5">
          <div class="text-base-content/60 text-xs">{{ $t('dfQueries') }}</div>
          <div class="shrink-0 self-start text-right text-lg font-bold whitespace-nowrap tabular-nums lg:text-xl">
            {{ data.queries.toLocaleString() }}
          </div>
        </div>
        <div class="app-overview-chart-plot mt-[var(--app-card-space)]">
          <DnsSparkline
            :values="data.hourly.map((h) => h.queries)"
            class="text-sky-500"
          />
        </div>
      </div>
      <div class="app-overview-chart-card bg-base-100 border-base-300/60 flex flex-col app-card-inset rounded-xl border">
        <div class="flex items-center justify-between gap-1.5">
          <div class="text-base-content/60 text-xs">{{ $t('dfBlocked') }}</div>
          <div class="flex flex-wrap items-baseline justify-end gap-x-1.5 self-start text-right tabular-nums">
            <span class="text-lg font-bold whitespace-nowrap lg:text-xl">{{ data.blocked.toLocaleString() }}</span>
            <span class="whitespace-nowrap text-xs">{{
              data.queries ? ((data.blocked / data.queries) * 100).toFixed(1) : '0'
            }}% </span>
          </div>
        </div>
        <div class="app-overview-chart-plot mt-[var(--app-card-space)]">
          <DnsSparkline
            :values="data.hourly.map((h) => h.blocked)"
            class="text-orange-500"
          />
        </div>
      </div>
      <div class="app-overview-chart-card bg-base-100 border-base-300/60 app-card-inset rounded-xl border">
        <div class="text-base-content/60 mb-[var(--app-card-space)] text-xs">{{ $t('dfTop') }}</div>
        <div
          v-if="!data.topDomains.length"
          class="text-base-content/40 py-6 text-center text-xs"
        >
          {{ $t('dfNoBlocks') }}
        </div>
        <div
          v-for="domain in data.topDomains.slice(0, 3)"
          :key="domain.domain"
          class="mb-2 block text-xs"
        >
          <div class="flex justify-between gap-2">
            <span
              class="truncate"
              @mouseenter="checkTruncation"
              >{{ displayRewrittenDomain(domain.domain) }}</span
            ><span class="tabular-nums">{{ domain.count.toLocaleString() }}</span>
          </div>
          <div class="bg-base-200 mt-1 h-1 rounded-full">
            <div
              class="h-1 rounded-full bg-warning"
              :style="{ width: `${(domain.count / Math.max(1, data.topDomains[0].count)) * 100}%` }"
            />
          </div>
        </div>
      </div>
    </div>
  </section>
</template>

<script setup lang="ts">
import { fetchDnsFilterSummary, type DnsFilterSummary } from '@/api/openbox'
import DnsSparkline from '@/components/dns/DnsSparkline.vue'
import { displayRewrittenDomain } from '@/helper/domainRewrite'
import { showNotification } from '@/helper/notification'
import { checkTruncation } from '@/helper/tooltip'
import { onMounted, onUnmounted, ref } from 'vue'

const data = ref<DnsFilterSummary | null>(null)
let lastError = ''
let timer: ReturnType<typeof setInterval>
let loading = false
const load = async () => {
  if (loading) return
  loading = true
  try {
    data.value = await fetchDnsFilterSummary()
    lastError = ''
  } catch (e) {
    const message = e instanceof Error ? e.message : String(e)
    if (message !== lastError) {
      showNotification({
        content: 'routeTestRequestFailed',
        params: { message },
        key: 'dns-filter-overview',
        type: 'alert-error',
      })
    }
    lastError = message
  } finally {
    loading = false
  }
}
onMounted(() => {
  load()
  timer = setInterval(() => {
    if (!document.hidden) load()
  }, 10000)
})
onUnmounted(() => clearInterval(timer))
</script>
