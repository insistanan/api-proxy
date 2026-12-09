<template>
  <dl class="flex flex-wrap items-center gap-x-5 gap-y-2 text-xs tabular-nums text-muted-foreground" aria-label="性能指标">
    <div class="flex items-center gap-1.5" title="从发出请求到收到首段正文的时间，包含网络、排队和思考时间">
      <UiIcon icon="mdi-clock-outline" :size="15" /><dt>首字延迟</dt><dd class="font-medium text-foreground">{{ value.ttftMs === null ? '—' : seconds(value.ttftMs) }}</dd>
    </div>
    <div class="flex items-center gap-1.5" title="正文 token 数 ÷ 首段正文至流结束耗时；不足 50ms、缺少上游用量或无法分离思考用量时不计算">
      <UiIcon icon="mdi-speedometer" :size="15" /><dt>吐字速度</dt><dd class="font-medium text-foreground">{{ value.tokensPerSecond === null ? '不可用' : `${value.tokensPerSecond.toFixed(1)} tok/s` }}</dd>
    </div>
    <div class="flex items-center gap-1.5"><dt>总耗时</dt><dd>{{ seconds(value.totalMs) }}</dd></div>
    <div class="flex items-center gap-1.5"><dt>输出</dt><dd>{{ value.outputTokens === null ? '不可用' : `${value.outputTokens} tokens` }}</dd></div>
  </dl>
</template>
<script setup lang="ts">
import UiIcon from '@/shared/ui/icon/Icon.vue'
import type { TestTelemetry } from '@/features/channels/services/channel-probe'
defineProps<{ value: TestTelemetry }>()
const seconds = (ms: number) => `${(ms / 1000).toFixed(2)}s`
</script>
