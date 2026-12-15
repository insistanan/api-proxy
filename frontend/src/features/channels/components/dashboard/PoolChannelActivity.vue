<template>
  <div class="flex min-w-0 flex-1 flex-wrap items-center justify-end gap-2" :class="{ 'basis-48': bars.length }">
    <template v-if="activity && bars.length">
      <span class="whitespace-nowrap text-xs text-muted-foreground">15 分钟 · {{ count }} 次请求</span>
      <div
        class="relative h-7 w-36 max-w-full border-b border-border"
        role="img"
        :aria-label="`最近 15 分钟 ${count} 次请求，绿色表示成功，暖色表示存在失败`"
      >
        <ChannelActivityChart class="opacity-80!" :bars="bars" />
      </div>
    </template>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import ChannelActivityChart from '@/features/channels/components/dashboard/ChannelActivityChart.vue'
import { useChannelActivity } from '@/features/channels/composables/useChannelActivity'
import type { ChannelRecentActivity } from '@/types/metrics'

const props = defineProps<{ activity?: ChannelRecentActivity }>()
const { getActivityBars } = useChannelActivity(computed(() => (props.activity ? [props.activity] : [])))
const bars = computed(() => (props.activity ? getActivityBars(props.activity.channelIndex) : []))
const count = computed(() => props.activity?.segments.reduce((sum, segment) => sum + segment.requestCount, 0))
</script>
