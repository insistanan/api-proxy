<template>
  <div v-if="!records.length" class="text-xs text-muted-foreground">尚未测试</div>
  <div v-else class="space-y-3 text-xs">
    <section v-for="group in groups" :key="group.effort" class="space-y-1.5">
      <p class="font-medium">{{ group.effort || '模型默认档位' }}</p>
      <div class="flex flex-wrap gap-x-3 gap-y-1">
        <span v-for="test in group.records" :key="test.kind" :title="`测试于 ${formatDateTimeOr(test.testedAt)}`" :class="tone(test.status)">
          {{ labels[test.kind] }}：{{ test.kind === 'fingerprint' && test.status === 'passed' ? '已完成' : statuses[test.status] }}
        </span>
      </div>
      <div v-for="test in group.records.filter(record => record.kind === 'fingerprint')" :key="`fingerprint-${test.taskId ?? test.testedAt}`" class="text-muted-foreground">
        <p v-if="test.analysis?.results.length">指纹候选：{{ test.analysis.results.slice(0, 3).map((candidate, index) => `${index + 1}. ${candidate.display_name}（${candidate.score.toFixed(3)}）`).join(' · ') }}</p>
        <p v-else-if="test.detail">{{ test.detail }}</p>
        <p v-else>指纹检测{{ statuses[test.status] }}</p>
      </div>
      <template v-if="detailed">
        <div v-for="test in group.records" :key="test.kind" class="space-y-1 border-l border-border pl-3">
          <p class="text-muted-foreground">{{ labels[test.kind] }} · {{ formatDateTimeOr(test.testedAt) }}</p>
          <TestTelemetry v-if="test.telemetry" :value="test.telemetry" />
          <p v-if="test.telemetry?.reasoningTokens != null" class="text-muted-foreground">思考 {{ test.telemetry.reasoningTokens }} tokens</p>
          <ol v-if="test.analysis?.results.length" class="space-y-1 text-muted-foreground">
            <li v-for="(candidate, index) in test.analysis.results" :key="candidate.model">{{ index + 1 }}. {{ candidate.display_name }} · {{ candidate.score.toFixed(3) }} · {{ candidate.probability == null ? '未校准' : `${(candidate.probability * 100).toFixed(1)}%` }}</li>
          </ol>
          <p v-if="test.detail" class="text-destructive">{{ test.detail }}</p>
        </div>
      </template>
      <div v-else-if="group.measured?.telemetry" class="space-y-1 text-muted-foreground">
        <p>首字 {{ seconds(group.measured.telemetry.ttftMs) }} · {{ speed(group.measured.telemetry.tokensPerSecond) }} · 总 {{ seconds(group.measured.telemetry.totalMs) }}</p>
        <p>{{ labels[group.measured.kind] }} · {{ formatDateTimeOr(group.measured.testedAt) }}</p>
      </div>
    </section>
  </div>
</template>
<script setup lang="ts">
import { computed } from 'vue'
import type { ModelTestRecord } from '@/types/model-test'
import { formatDateTimeOr } from '@/shared/utils/datetime'
import TestTelemetry from '@/features/channels/components/dashboard/TestTelemetry.vue'

const props = defineProps<{ records: ModelTestRecord[]; detailed?: boolean }>()
const labels = { vision: '视觉', tools: '工具', thinking: '思考', message: '消息', speed: '速度', reasoning: '糖果推理', images: '生图', embeddings: '向量', decisions: '决策', fingerprint: '模型指纹' }
const statuses = { passed: '通过', failed: '未通过', unverified: '未验证', error: '请求失败', cancelled: '已停止', running: '检测中' }
const tone = (status: ModelTestRecord['status']) => status === 'passed' ? 'text-success' : status === 'failed' || status === 'error' ? 'text-destructive' : 'text-muted-foreground'
const seconds = (value: number | null) => value === null ? '—' : `${(value / 1000).toFixed(2)}s`
const speed = (value: number | null) => value === null ? '速度不可用' : `${value.toFixed(1)} tok/s`
const groups = computed(() => {
  const grouped = new Map<string, ModelTestRecord[]>()
  for (const record of props.records) {
    const records = grouped.get(record.effort) ?? []
    records.push(record)
    grouped.set(record.effort, records)
  }
  return [...grouped].map(([effort, records]) => {
    records.sort((a, b) => b.testedAt - a.testedAt)
    return { effort, records, measured: records.find(record => record.telemetry) }
  })
})
</script>
