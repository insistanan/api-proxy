import type { RequestLogEntry } from '@/types'

type ModelObservation = Pick<
  RequestLogEntry,
  'sentUpstreamModel' | 'upstreamResponseModel' | 'upstreamResponseModelConflict'
>

const VERSION_SUFFIX = /-(?:latest|\d{4}-\d{2}-\d{2}|\d{8})$/

export function responseModelNotice(log: ModelObservation) {
  const reported = log.upstreamResponseModel?.trim().toLowerCase()
  if (!reported) return ''
  if (log.upstreamResponseModelConflict) return '声明冲突'
  const sent = log.sentUpstreamModel?.trim().toLowerCase()
  if (!sent || sent === reported) return ''
  const base = sent.replace(VERSION_SUFFIX, '')
  return base && base === reported.replace(VERSION_SUFFIX, '') ? '疑似版本差异' : '模型不一致'
}

export function modelSummary(log: RequestLogEntry) {
  const mapping = log.transform || log.resolvedModel || log.model || '--'
  if (!log.upstreamResponseModel && !log.sentUpstreamModel) return mapping
  return [
    `请求模型 ${log.model || '未记录'}`,
    `映射目标 ${log.resolvedModel || '未记录'}`,
    `发往上游 ${log.sentUpstreamModel || '未记录'}`,
    `上游响应 ${log.upstreamResponseModel || '未记录'}`,
    log.upstreamResponseModelConflict ? '同一次响应声明了多个模型名' : ''
  ]
    .filter(Boolean)
    .join('\n')
}
