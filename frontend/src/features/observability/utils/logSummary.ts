// 日志摘要版本与列表合并：只依赖记录内容，供 store 缓存判定与组件刷新比较共用。
import type { LogConversationSummary, SystemLogSummary } from '@/types/logs'

export function isActiveStatus(status?: string) {
  return status === 'processing' || status === 'retrying'
}

export function summaryVersion(summary: SystemLogSummary): string {
  return JSON.stringify([
    summary.unixMilli,
    summary.startedAt,
    summary.endedAt,
    summary.durationMs,
    summary.status,
    summary.statusCode,
    summary.clientStatusCode,
    summary.phases,
    summary.missingPhases,
    summary.stream,
    summary.truncated,
    summary.channelName,
    summary.model,
    summary.client,
    summary.apiType,
    summary.conversationId,
    summary.requestHash,
    summary.errorType,
    summary.errorMessage,
    summary.promptPreview,
    summary.clientFamily,
    summary.identitySource,
    summary.context,
    summary.compactionKind,
    summary.compactionEvidence
  ])
}

export function conversationVersion(group: LogConversationSummary | null): string {
  return group ? JSON.stringify([group.latest.requestId, group.requestCount, summaryVersion(group.latest)]) : ''
}

export function mergeConversationList(
  existing: LogConversationSummary[],
  incoming: LogConversationSummary[],
  keepSelected: LogConversationSummary | null,
  more: boolean
) {
  const merged = new Map((more ? existing : []).map(group => [group.key, group]))
  incoming.forEach(group => merged.set(group.key, group))
  if (keepSelected && !merged.has(keepSelected.key)) merged.set(keepSelected.key, keepSelected)
  const list = Array.from(merged.values()).sort(
    (a, b) => b.latest.unixMilli - a.latest.unixMilli || a.key.localeCompare(b.key)
  )
  return { list, merged }
}

export function mergeRequestRounds(existing: SystemLogSummary[], incoming: SystemLogSummary[], replace: boolean) {
  const merged = new Map((replace ? [] : existing).map(summary => [summary.requestId, summary]))
  incoming.forEach(summary => merged.set(summary.requestId, summary))
  return Array.from(merged.values()).sort(
    (a, b) => (a.startedAt || a.unixMilli) - (b.startedAt || b.unixMilli) || a.requestId.localeCompare(b.requestId)
  )
}
