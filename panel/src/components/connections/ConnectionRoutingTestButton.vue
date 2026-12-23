<template>
  <LatencyPill
    :ms="state?.kind === 'ok' ? (state.ms ?? 0) : undefined"
    :error="errorText"
    :loading="running"
    :disabled="!endpoint || disabled"
    :test-label="tip"
    aria-live="polite"
    @click.stop="emit('test')"
    v-tip="tip"
  />
</template>

<script setup lang="ts">
import LatencyPill from '@/components/common/LatencyPill.vue'
import type { RoutingTestState } from '@/composables/useTargetRoutingProbe'
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'

const props = defineProps<{
  name?: string
  endpoint?: string
  state?: RoutingTestState
  disabled?: boolean
}>()
const emit = defineEmits<{ test: [] }>()
const { t } = useI18n()

const running = computed(() => props.state?.kind === 'running')
const errorText = computed(() => {
  switch (props.state?.kind) {
    case 'failed':
      return t('siteLatencyUnreachable')
    case 'certificate':
      return t('connectionRoutingBadCert')
    case 'response':
      return t('connectionRoutingResponded')
    case 'unknown':
      return t('connectionRoutingUnknown')
    default:
      return undefined
  }
})
const tip = computed(() => {
  const base = t('connectionRoutingTestVia', { name: props.name ?? '', endpoint: props.endpoint ?? '' })
  if (!props.endpoint) return t('connectionRoutingTestNeedsIp')
  if (!props.state) return base
  if (running.value) return [base, t('routeExitStatusTesting')].join(' · ')
  const value = props.state
  const result =
    value.kind === 'certificate'
      ? t('connectionRoutingCertError')
      : value.kind === 'response'
        ? t('connectionRoutingNonTls')
        : (errorText.value ?? (value.ms ? `${value.ms} ms` : t('connectionRoutingConnected')))
  return [base, result, value.detail, t('connectionRoutingRetest')].filter(Boolean).join(' · ')
})
</script>
