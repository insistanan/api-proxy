<template>
  <UiCard class="logs-table-card" :aria-busy="loading">
    <UiProgress :active="loading" :indeterminate="loading" color="primary" height="2" />
    <UiTable class="request-logs-table">
      <thead>
        <tr>
          <th>时间</th>
          <th>入口</th>
          <th>渠道</th>
          <th>状态</th>
          <th>模型转换</th>
          <th>首字/耗时</th>
          <th>Token I/O</th>
          <th>缓存</th>
          <th>输出速度</th>
          <th>终止/失败原因</th>
          <th class="action-column">操作</th>
        </tr>
      </thead>
      <tbody>
        <tr v-if="loading && requestLogs.length === 0">
          <td colspan="11" class="text-center text-muted-foreground py-8">
            <UiSpinner size="24" width="2" color="primary" />
          </td>
        </tr>
        <tr v-else-if="!loading && requestLogs.length === 0">
          <td colspan="11">
            <EmptyState
              variant="inline"
              icon="mdi-text-box-search-outline"
              title="暂无请求日志"
              description="当前筛选条件下没有请求记录，可放宽时间范围或更换模型。"
            />
          </td>
        </tr>
        <tr v-for="log in requestLogs" :key="log.attemptId">
          <td class="whitespace-nowrap">{{ formatTime(log.timestamp) }}</td>
          <td>
            <UiBadge size="x-small" :color="entryColor(log.apiType)" variant="tonal">
              {{ entryLabel(log.apiType) }}
            </UiBadge>
          </td>
          <td class="channel-cell">
            <div class="font-medium truncate" :title="log.channelName || `#${log.channelIndex}`">
              {{ log.channelName || `#${log.channelIndex}` }}
            </div>
            <div class="text-xs text-muted-foreground truncate" :title="log.baseUrl || '--'">
              {{ log.baseUrl || '--' }}
            </div>
          </td>
          <td class="whitespace-nowrap">
            <UiBadge size="x-small" :color="statusColor(log.status)" variant="tonal" class="whitespace-nowrap">
              {{ formatStatus(log) }}
            </UiBadge>
            <div class="text-xs text-muted-foreground">{{ formatStatusMeta(log) }}</div>
          </td>
          <td class="model-cell" :title="modelSummary(log)">
            <div class="truncate">{{ log.transform || log.resolvedModel || log.model || '--' }}</div>
            <ResponseModelLine :log="log" compact />
            <div v-if="log.keyMask" class="text-xs text-muted-foreground truncate" :title="log.keyMask">
              {{ log.keyMask }}
            </div>
          </td>
          <td class="whitespace-nowrap">
            <div>首 {{ formatDuration(log.firstTokenMs) }}</div>
            <div class="text-xs text-muted-foreground">总 {{ formatDuration(log.durationMs) }}</div>
          </td>
          <td
            class="whitespace-nowrap"
            :title="`输入总量（含缓存） ${logInputTotalTokens(log) ?? '--'} · 输出 ${log.outputTokens ?? '--'}`"
          >
            {{ formatPair(logInputTotalTokens(log), log.outputTokens) }}
            <div class="text-xs text-muted-foreground">
              {{ formatPairPercent(logInputTotalTokens(log), log.outputTokens, 'I', 'O') }}
            </div>
          </td>
          <td
            class="whitespace-nowrap"
            :title="`缓存读取 ${log.cacheReadTokens ?? '--'} · 缓存创建 ${log.cacheCreationTokens ?? '--'}；命中率 = 缓存读取 / 输入总量（含缓存）`"
          >
            <div>{{ formatTokenCount(log.cacheReadTokens) }}</div>
            <div class="text-xs text-muted-foreground">命中 {{ formatCacheHitRate(log) }}</div>
          </td>
          <td class="whitespace-nowrap performance-cell">
            <div :title="tpsHint(log)">{{ formatTPS(log) }}</div>
            <div class="text-xs text-muted-foreground">TPM {{ formatTPM(log.tpm) }}</div>
          </td>
          <td class="error-cell">
            <button
              v-if="log.errorType || log.errorMessage"
              type="button"
              class="error-summary"
              aria-label="查看完整终止或失败原因"
              @click="emit('failure', log)"
            >
              <span class="error-summary__heading">
                <span>{{ formatErrorType(log.errorType) }}</span>
                <UiIcon size="16" aria-hidden="true">mdi-chevron-right</UiIcon>
              </span>
              <span v-if="log.errorMessage" class="error-summary__message">{{ log.errorMessage }}</span>
            </button>
            <span v-else class="text-muted-foreground">--</span>
          </td>
          <td class="action-cell">
            <TooltipButton
              text="查看流量详情"
              icon="mdi-text-box-search-outline"
              aria-label="查看流量详情"
              :disabled="!log.requestId"
              @click="emit('inspect', log.requestId)"
            />
            <TooltipButton
              text="查看详情日志"
              icon="mdi-file-find-outline"
              aria-label="查看详情日志"
              :disabled="!log.requestId"
              @click="emit('locate', log.requestId)"
            />
          </td>
        </tr>
      </tbody>
    </UiTable>
    <div class="logs-table-footer">
      <span class="text-xs tabular-nums text-muted-foreground"
        >共 {{ totalLogs.toLocaleString() }} 条 · 第 {{ page }} / {{ totalPages }} 页</span
      >
      <div class="flex flex-wrap items-center gap-3">
        <UiSelect v-model="pageSize" :items="[25, 50, 100]" label="每页" class="page-size-select" />
        <UiPagination v-model="page" :length="totalPages" />
      </div>
    </div>
  </UiCard>
</template>

<script setup lang="ts">
import UiCard from '@/shared/ui/card/Card.vue'
import UiPagination from '@/shared/ui/data/Pagination.vue'
import UiTable from '@/shared/ui/data/Table.vue'
import UiBadge from '@/shared/ui/feedback/Badge.vue'
import UiProgress from '@/shared/ui/feedback/Progress.vue'
import UiSpinner from '@/shared/ui/feedback/Spinner.vue'
import UiIcon from '@/shared/ui/icon/Icon.vue'
import TooltipButton from '@/shared/ui/button/TooltipButton.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import EmptyState from '@/shared/components/feedback/EmptyState.vue'
import ResponseModelLine from '@/features/observability/components/log-panels/ResponseModelLine.vue'
import { modelSummary } from '@/features/observability/utils/responseModel'
import { logProtocol } from '@/features/observability/utils/logFilters'
import { formatDateTimeOr } from '@/shared/utils/datetime'
import { formatDuration, formatTokenCount } from '@/shared/utils/format'
import { cacheHitRate, totalInputTokens } from '@/shared/utils/tokens'
import type { RequestLogEntry } from '@/types/logs'

defineProps<{ requestLogs: RequestLogEntry[]; loading: boolean; totalLogs: number; totalPages: number }>()
const page = defineModel<number>('page', { required: true })
const pageSize = defineModel<number>('pageSize', { required: true })
const emit = defineEmits<{ failure: [log: RequestLogEntry]; inspect: [id: string]; locate: [id: string] }>()

function isBufferedSpeedSample(log: RequestLogEntry): boolean {
  if (!log.tps || log.tps <= 0) return false
  if (log.tps > 2000) return true
  if (log.stream && log.firstTokenMs && log.firstTokenMs > 0 && log.durationMs - log.firstTokenMs < 200) return true
  return false
}

function formatTPS(log: RequestLogEntry): string {
  if (!log.tps || log.tps <= 0 || isBufferedSpeedSample(log)) return '--'
  return `${log.tps.toFixed(log.tps >= 100 ? 0 : 1)} /s`
}

function tpsHint(log: RequestLogEntry): string | undefined {
  return isBufferedSpeedSample(log) ? '上游缓冲后一次性返回，生成阶段耗时过短不计输出速度' : undefined
}

const entryLabel = (value?: string) => logProtocol(value)?.title || value || '未知'
const entryColor = (value?: string) => logProtocol(value)?.color || 'secondary'

const statusColor = (status: string) => {
  if (status === 'completed') return 'success'
  if (status === 'cancelled') return 'warning'
  return 'error'
}

const formatStatus = (log: RequestLogEntry) => {
  if (log.status === 'cancelled') return '客户端中止'
  const label = log.status === 'completed' ? '成功' : '失败'
  return log.statusCode ? `${label} ${log.statusCode}` : label
}

const formatStatusMeta = (log: RequestLogEntry) => {
  const parts = [
    log.statusCode && log.status === 'cancelled' ? `上游 ${log.statusCode}` : '',
    log.stream ? 'stream' : 'normal'
  ]
  return parts.filter(Boolean).join(' · ')
}

const formatErrorType = (value?: string) => (value === 'client_cancelled' ? '客户端已中止' : value || 'error')

const formatTime = (value?: string) => formatDateTimeOr(value)

const formatPair = (left?: number, right?: number) => {
  if (typeof left !== 'number' && typeof right !== 'number') return '--'
  return `${formatTokenCount(left)} / ${formatTokenCount(right)}`
}
const formatPairPercent = (left?: number, right?: number, leftLabel = 'L', rightLabel = 'R') => {
  const leftValue = left || 0
  const rightValue = right || 0
  const total = leftValue + rightValue
  if (total <= 0) return '--'
  const leftPercent = ((leftValue / total) * 100).toFixed(1)
  const rightPercent = ((rightValue / total) * 100).toFixed(1)
  return `${leftLabel} ${leftPercent}% / ${rightLabel} ${rightPercent}%`
}
const formatTPM = (value?: number) => (value && value > 0 ? value.toFixed(1) : '--')
const logInputTotalTokens = (log: RequestLogEntry): number | undefined => {
  if (log.inputTotalTokens !== undefined) return log.inputTotalTokens
  if (log.inputTokens === undefined && log.cacheReadTokens === undefined && log.cacheCreationTokens === undefined)
    return undefined
  // 旧记录只能逐条按缓存明细估算，显示值与命中率必须共用同一个分母。
  return totalInputTokens(log.inputTokens, log.cacheReadTokens, log.cacheCreationTokens)
}
const formatCacheHitRate = (log: RequestLogEntry) => {
  const rate = cacheHitRate(log.inputTokens, log.cacheReadTokens, log.cacheCreationTokens, logInputTotalTokens(log))
  return rate === undefined ? '--' : `${rate.toFixed(1)}%`
}
</script>

<style scoped>
@reference "@/styles/index.css";

.logs-table-footer {
  @apply flex items-center justify-between gap-3 flex-wrap border-t border-border bg-muted/15 px-3.5 py-2;
}
.page-size-select {
  @apply w-22.5 [flex:0_0_90px];
}
.performance-cell {
  @apply min-w-23;
}

.action-cell {
  @apply whitespace-nowrap;
}

.logs-table-card {
  @apply flex flex-col [flex:1] min-h-0 overflow-hidden;
}

.request-logs-table {
  @apply [flex:1] min-h-0;
}
.request-logs-table :deep(table) {
  @apply min-w-280;
}
.request-logs-table :deep(th) {
  @apply text-xs font-medium text-muted-foreground bg-muted/45 whitespace-nowrap py-2;
}

.request-logs-table :deep(td) {
  @apply [vertical-align:middle] [font-size:12.5px] leading-tight py-1.5 tabular-nums;
}

.error-summary {
  @apply flex flex-col gap-0.5 w-full min-h-8 p-0 text-left rounded-badge;
}
.error-summary__heading {
  @apply flex items-center justify-between gap-2 font-semibold text-foreground;
}
.error-summary__heading > span {
  @apply min-w-0 truncate;
}
.error-summary__heading .ui-icon {
  @apply shrink-0 text-muted-foreground;
}
.error-summary:hover .error-summary__heading {
  @apply text-primary;
}
.error-summary__message {
  @apply truncate text-muted-foreground [font-size:0.75rem] [line-height:1.35];
}

.channel-cell,
.error-cell {
  @apply min-w-36 max-w-56;
}
.model-cell {
  @apply min-w-52 max-w-80;
}
</style>
