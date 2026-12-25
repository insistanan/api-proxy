<template>
  <div class="channel-chart-wrapper">
    <div class="flex items-center justify-between px-3 py-1">
      <span class="truncate text-sm font-medium">{{ channel.name }} · 密钥趋势</span>
      <UiButton size="small" variant="text" @click="emit('close')">返回渠道</UiButton>
    </div>
    <details v-if="activity?.segments.length" class="mx-3 mb-2 text-xs">
      <summary>最近 15 分钟请求明细</summary>
      <div class="max-h-52 overflow-auto">
        <table class="w-full text-right tabular-nums">
          <thead>
            <tr>
              <th>时间段（从旧到新，每段 6 秒）</th>
              <th>请求</th>
              <th>成功</th>
              <th>失败</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="(point, i) in activity.segments" :key="i">
              <th>{{ i + 1 }}</th>
              <td>{{ point.requestCount }}</td>
              <td>{{ point.successCount }}</td>
              <td>{{ point.failureCount }}</td>
            </tr>
          </tbody>
        </table>
      </div>
    </details>
    <KeyTrendChart
      :key="`chart-${channelType}-${channel.id}-${channel.index}`"
      :channel-id="channel.index"
      :channel-type="channelType"
    />
  </div>
</template>

<script setup lang="ts">
import UiButton from '@/shared/ui/button/Button.vue'
import { defineLazyChart } from '@/shared/utils/lazyChart'
import type { ApiTab, Channel, ChannelRecentActivity } from '@/types'

const KeyTrendChart = defineLazyChart(() => import('@/features/channels/components/dashboard/KeyTrendChart.vue'))

defineProps<{ channel: Channel; channelType: ApiTab; activity?: ChannelRecentActivity }>()
const emit = defineEmits<{ close: [] }>()
</script>
