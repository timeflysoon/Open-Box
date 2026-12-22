<template>
  <DialogWrapper
    v-model="connectionDetailModalShow"
    :title="$t('connectionDetails')"
    :box-class="proxyChainStart ? 'max-w-256' : 'max-w-128'"
  >
    <div class="flex flex-col md:flex-row">
      <div class="min-w-0 md:w-128">
        <div
          v-segmented="{ content: false }"
          class="tabs tabs-box tabs-xs mb-[var(--app-card-space)] w-max flex-nowrap"
          role="tablist"
        >
          <button
            type="button"
            role="tab"
            class="tab"
            :class="{ 'tab-active': !showJSON }"
            :aria-selected="!showJSON"
            @click="showJSON = false"
          >
            {{ $t('connectionFormatted') }}
          </button>
          <button
            type="button"
            role="tab"
            class="tab"
            :class="{ 'tab-active': showJSON }"
            :aria-selected="showJSON"
            @click="showJSON = true"
          >
            {{ $t('connectionJSON') }}
          </button>
        </div>
        <div
          v-if="showJSON"
          role="tabpanel"
          class="overflow-auto"
        >
          <VueJsonPretty :data="infoConn" />
        </div>
        <dl
          v-else
          role="tabpanel"
          class="grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-2 text-sm"
        >
          <template
            v-for="row in formattedRows"
            :key="row.key"
          >
            <dt class="text-base-content/60">{{ $t(row.key) }}</dt>
            <dd class="min-w-0 wrap-anywhere">
              <LogLabel
                v-if="row.address"
                :label="row.value"
                :address="row.address"
                wrap
              />
              <template v-else>{{ row.value }}</template>
            </dd>
          </template>
          <template v-if="infoConn">
            <dt class="text-base-content/60">{{ $t('outbound') }}</dt>
            <dd class="min-w-0">
              <ConnectionChain
                :names="getConnectionNodeChains(infoConn)"
                :routing-policy="getConnectionRoutingPolicy(infoConn)"
                wrap
              />
            </dd>
          </template>
        </dl>
        <div
          v-if="!showJSON && destinationIP && !isPrivateIP"
          class="min-h-12 shrink-0 pt-[var(--app-card-space)] text-sm"
        >
          <template v-if="details">
            <div class="flex flex-wrap items-center gap-1">
              <ArrowRightCircleIcon class="h-4 w-4 shrink-0" />
              <div>{{ details.ip }}</div>
              <div>( AS{{ details.asn }} )</div>
            </div>
            <div class="flex flex-wrap gap-x-3">
              <div
                v-if="details.country"
                class="flex min-w-0 max-w-full items-start gap-1 leading-5"
              >
                <span class="flex h-5 shrink-0 items-center">
                  <MapPinIcon class="h-4 w-4" />
                </span>
                <span class="wrap-anywhere">{{ locationText }}</span>
              </div>
              <div class="flex min-w-0 max-w-full items-start gap-1 leading-5">
                <span class="flex h-5 shrink-0 items-center">
                  <ServerIcon class="h-4 w-4" />
                </span>
                <span class="wrap-anywhere">{{ details.organization }}</span>
              </div>
            </div>
          </template>
        </div>
      </div>
      <template v-if="proxyChainStart">
        <div class="divider md:divider-horizontal m-0"></div>
        <div class="min-w-0 md:w-128">
          <ProxyGroup
            :name="proxyChainStart"
            wrap-header
            class="transparent-collapse"
          />
        </div>
      </template>
    </div>
  </DialogWrapper>
</template>

<script setup lang="ts">
import { getIPInfo, type IPInfo } from '@/api/geoip'
import ConnectionChain from '@/components/connections/ConnectionChain.vue'
import DialogWrapper from '@/components/common/DialogWrapper.vue'
import LogLabel from '@/components/logs/LogLabel.vue'
import { useConnections } from '@/composables/connections'
import {
  getConnectionNodeChains,
  getConnectionRoutingPolicy,
  getHostFromConnection,
  getNetworkTypeFromConnection,
  getProcessFromConnection,
} from '@/helper'
import { getDeviceLabel } from '@/helper/sourceip'
import { useTooltip } from '@/helper/tooltip'
import { prettyBytesHelper } from '@/helper/utils'
import {
  ArrowRightCircleIcon,
  MapPinIcon,
  ServerIcon,
} from '@heroicons/vue/24/outline'
import dayjs from 'dayjs'
import * as ipaddr from 'ipaddr.js'
import { last } from 'lodash'
import { computed, ref, watch } from 'vue'
import VueJsonPretty from 'vue-json-pretty'
import 'vue-json-pretty/lib/styles.css'
import ProxyGroup from '../proxies/ProxyGroup.vue'

const { infoConn, connectionDetailModalShow } = useConnections()
const { hideTip } = useTooltip()
const details = ref<IPInfo | null>(null)
// 默认看格式化视图,每次打开弹窗都回到它;JSON 视图给要看原始字段的人
const showJSON = ref(false)
watch(connectionDetailModalShow, (show) => {
  if (show) showJSON.value = false
  else hideTip()
})

const locationText = computed(() => {
  const { city, region, country } = details.value ?? {}
  return [[city, region].find((part) => part && part !== country), country]
    .filter(Boolean)
    .join(', ')
})

type FormattedRow = { key: string; value: string; address?: string }
const formattedRows = computed<FormattedRow[]>(() => {
  const conn = infoConn.value
  if (!conn) return []
  const { metadata } = conn
  const started = dayjs(conn.start)
  const rows: FormattedRow[] = [
    { key: 'host', value: getHostFromConnection(conn), address: metadata.fakeIP },
    { key: 'sourceIP', value: getDeviceLabel(metadata.sourceIP), address: metadata.sourceIP || undefined },
    { key: 'sourcePort', value: metadata.sourcePort },
    { key: 'type', value: getNetworkTypeFromConnection(conn) },
    { key: 'rule', value: [conn.rule, conn.rulePayload].filter(Boolean).join(' · ') },
    { key: 'process', value: getProcessFromConnection(conn) },
    {
      key: 'connectionStarted',
      value: conn.start && started.isValid() ? started.format('YYYY-MM-DD HH:mm:ss') : '',
    },
    { key: 'download', value: prettyBytesHelper(conn.download) },
    { key: 'upload', value: prettyBytesHelper(conn.upload) },
    { key: 'downloadSpeed', value: `${prettyBytesHelper(conn.downloadSpeed ?? 0)}/s` },
    { key: 'uploadSpeed', value: `${prettyBytesHelper(conn.uploadSpeed ?? 0)}/s` },
  ]
  return rows.filter((row) => row.value)
})

const destinationIP = computed(() => infoConn.value?.metadata.destinationIP)
const isPrivateIP = computed(() => {
  if (!destinationIP.value || !ipaddr.isValid(destinationIP.value)) {
    return false
  }

  const addr = ipaddr.parse(destinationIP.value)
  const range = addr.range()

  return ['private', 'uniqueLocal', 'loopback', 'linkLocal'].includes(range)
})

const proxyChainStart = computed(() => {
  if (!infoConn.value?.chains || !infoConn.value.chains.length) {
    return null
  }

  return last(infoConn.value.chains) ?? null
})

watch(
  () => destinationIP.value,
  (newIP) => {
    if (!newIP) {
      return
    }

    if (isPrivateIP.value) {
      details.value = null
      return
    }

    if (details.value?.ip === newIP) {
      return
    }

    details.value = null
    getIPInfo(newIP).then((res) => {
      details.value = res
    })
  },
)
</script>
