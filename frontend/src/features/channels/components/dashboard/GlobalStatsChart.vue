<template>
  <RequestStatsPanel
    :api-type="apiType"
    :compact="compact"
    :show-title="false"
    default-duration="6h"
    @drill="openLogs"
  />
</template>

<script setup lang="ts">
import { useRouter } from 'vue-router'
import { RequestStatsPanel } from '@/features/observability'
import type { ApiTab } from '@/features/channels/services/channel-api'
import type { RequestStatsDrill } from '@/types/metrics'

withDefaults(defineProps<{ apiType: ApiTab; compact?: boolean }>(), { compact: false })
const router = useRouter()

function openLogs(filters: RequestStatsDrill) {
  const query: Record<string, string> = {}
  for (const [key, value] of Object.entries(filters)) {
    if (value) query[key] = String(value)
  }
  void router.push({ path: '/logs', query })
}
</script>
