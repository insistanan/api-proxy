<template>
  <dl
    class="flex flex-wrap items-center gap-x-5 gap-y-2 text-xs tabular-nums text-muted-foreground"
    aria-label="性能指标"
  >
    <div class="flex items-center gap-1.5" title="从发出请求到收到首段正文的时间，包含网络、排队和思考时间">
      <UiIcon icon="mdi-clock-outline" :size="15" />
      <dt>首字延迟</dt>
      <dd class="font-medium text-foreground">{{ seconds(value.ttftMs) }}</dd>
    </div>
    <div class="flex items-center gap-1.5" :title="speedHint(value)">
      <UiIcon icon="mdi-lightning-bolt" :size="15" />
      <dt>吐字速度</dt>
      <dd class="font-medium text-foreground">
        {{ value.tokensPerSecond === null ? '不可用' : `${value.tokensPerSecond.toFixed(1)} tok/s` }}
      </dd>
    </div>
    <div class="flex items-center gap-1.5">
      <dt>总耗时</dt>
      <dd>{{ seconds(value.totalMs) }}</dd>
    </div>
    <div class="flex items-center gap-1.5">
      <dt>输出</dt>
      <dd>{{ value.outputTokens === null ? '不可用' : `${value.outputTokens} tokens` }}</dd>
    </div>
  </dl>
</template>
<script setup lang="ts">
import UiIcon from '@/shared/ui/icon/Icon.vue'
import { seconds, speedHint } from '@/features/channels/utils/testTelemetry'
import type { TestTelemetry } from '@/features/channels/services/channel-probe'
defineProps<{ value: TestTelemetry }>()
</script>
