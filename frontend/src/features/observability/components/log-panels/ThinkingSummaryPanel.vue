<template>
  <section class="mb-4 text-xs leading-6 tabular-nums" aria-label="思考与历史">
    <div class="flex flex-wrap items-center gap-x-3">
      <strong class="text-sm">思考与历史</strong>
      <span v-if="repair" class="text-primary">{{ repair }}重试</span>
      <template v-if="!hideModels">
        <span v-if="input?.model || sent?.model" class="[overflow-wrap:anywhere]"
          >{{ input?.model || '未知' }} → {{ sent?.model || '未知' }}</span
        >
        <span v-if="output?.model && output.model !== sent?.model">响应模型 {{ output.model }}</span>
      </template>
    </div>
    <dl class="grid grid-cols-[auto_1fr] gap-x-4">
      <template v-for="row in rows" :key="row.label">
        <dt class="text-muted-foreground">{{ row.label }}</dt>
        <dd class="min-w-0 [overflow-wrap:anywhere]">{{ row.value }}</dd>
      </template>
    </dl>
    <p v-if="input?.missingHistory" class="mt-1 text-muted-foreground">
      前序响应包含思考块。本次入口带回了对应工具调用和结果，关联的助手消息中未见思考块。
    </p>
  </section>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import type { ThinkingSummary } from '@/types/logs'
import { formatNumber } from '@/shared/utils/format'

const props = defineProps<{
  input?: ThinkingSummary
  sent?: ThinkingSummary
  output?: ThinkingSummary
  repair?: string
  hideModels?: boolean
}>()

function summarize(stats?: ThinkingSummary) {
  if (!stats) return '无完整的 Messages 记录'
  const parts = [`${stats.blocks} 块`]
  if (stats.blocks) {
    parts.push(`${formatNumber(stats.characters)} 字符`)
    const missing = stats.blocks - stats.signed - stats.emptySignature
    if (stats.signed) parts.push(`有签名 ${stats.signed}`)
    if (stats.emptySignature) parts.push(`空签名 ${stats.emptySignature}`)
    if (missing) parts.push(`无签名 ${missing}`)
  }
  if (stats.redacted) parts.push(`加密思考 ${stats.redacted} 块`)
  if (stats.toolCalls) parts.push(`工具调用 ${stats.toolCalls} 次`)
  return parts.join(' · ')
}

function parameters(stats: ThinkingSummary) {
  const parts = []
  if (stats.mode) parts.push(`thinking.type=${stats.mode}`)
  if (stats.budget) parts.push(`budget_tokens=${stats.budget}`)
  if (stats.effort) parts.push(`output_config.effort=${stats.effort}`)
  if (stats.reasoningEffort) parts.push(`reasoning_effort=${stats.reasoningEffort}`)
  if (stats.clearThinking !== undefined) parts.push(`clear_thinking=${stats.clearThinking}`)
  if (!parts.length) parts.push('未指定思考参数')
  if (stats.maxTokens) parts.push(`max_tokens=${stats.maxTokens}`)
  return parts.join(' · ')
}

const rows = computed(() => {
  const result = [
    { label: '入口历史', value: summarize(props.input) },
    { label: '出站历史', value: summarize(props.sent) },
    { label: '本轮响应', value: summarize(props.output) }
  ]
  if (props.sent) result.push({ label: '出站参数', value: parameters(props.sent) })
  if (props.input && (!props.sent || parameters(props.input) !== parameters(props.sent))) {
    result.push({ label: '入口参数', value: parameters(props.input) })
  }
  return result
})
</script>
