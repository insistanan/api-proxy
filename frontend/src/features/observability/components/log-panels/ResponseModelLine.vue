<template>
  <span
    v-if="compact ? notice : log.sentUpstreamModel || log.upstreamResponseModel"
    class="flex items-center gap-1 text-xs"
    :class="compact ? 'min-w-0' : 'flex-wrap gap-x-3 [overflow-wrap:anywhere]'"
  >
    <template v-if="!compact">
      <span>请求模型 {{ log.model || '未记录' }}</span>
      <span>发往上游 {{ log.sentUpstreamModel || '未记录' }}</span>
    </template>
    <span :class="[compact && 'truncate', isWarning && 'text-warning']">
      上游响应 {{ log.upstreamResponseModel || '未记录' }}
    </span>
    <UiBadge
      v-if="notice"
      class="shrink-0 whitespace-nowrap"
      size="x-small"
      :color="isWarning ? 'warning' : 'secondary'"
    >
      {{ notice }}
    </UiBadge>
  </span>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import type { RequestLogEntry } from '@/types'
import UiBadge from '@/shared/ui/feedback/Badge.vue'
import { responseModelNotice } from '@/features/observability/utils/responseModel'

const props = defineProps<{ log: RequestLogEntry; compact?: boolean }>()
const notice = computed(() => responseModelNotice(props.log))
const isWarning = computed(() => notice.value === '模型不一致' || notice.value === '声明冲突')
</script>
