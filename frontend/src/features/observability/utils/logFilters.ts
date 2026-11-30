import type { LogAPIType } from '@/types/logs'
import type { RequestStatsDrill } from '@/types/metrics'

const protocols: Record<LogAPIType, { title: string; color: string }> = {
  messages: { title: 'Messages', color: 'primary' },
  responses: { title: 'Responses', color: 'secondary' },
  gemini: { title: 'Gemini', color: 'success' },
  chat: { title: 'Chat', color: 'info' },
  images: { title: 'Images', color: 'warning' },
  embeddings: { title: 'Embeddings', color: 'info' },
  decisions: { title: 'Decisions', color: 'success' },
  cmd_gate: { title: '命令 AI 复核', color: 'warning' },
  llmgate: { title: '内部 AI 调用', color: 'secondary' }
}

export function logProtocolOptions(all = '全部协议') {
  return [
    { title: all, value: '' as const },
    ...(Object.keys(protocols) as LogAPIType[]).map(value => ({ title: protocols[value].title, value }))
  ]
}

export const logProtocol = (value?: string) => protocols[(value || '').toLowerCase() as LogAPIType]

export const logStatusItems = [
  { title: '全部状态', value: '' }, { title: '已完成', value: 'completed' }, { title: '失败', value: 'failed' },
  { title: '已取消', value: 'cancelled' }, { title: '未正常收尾', value: 'interrupted' }, { title: '已拦截', value: 'blocked' }, { title: '状态未知', value: 'unknown' }
]

type RequestDimensions = {
  type: LogAPIType | ''
  status: string
  channel: string | null
  model: string | null
  errorType: string | null
  upstream: string | null
  keyMask: string | null
}

export function requestDimensions(filters: RequestStatsDrill = {}): RequestDimensions {
  return {
    type: filters.type || '', channel: filters.channel || null, model: filters.model || null,
    status: filters.status || '', errorType: filters.errorType || null,
    upstream: filters.upstream || null, keyMask: filters.keyMask || null
  }
}

export function dimensionQuery(filters: RequestDimensions): RequestStatsDrill {
  return {
    type: filters.type || '', channel: filters.channel || '', model: filters.model || '',
    status: filters.status, errorType: filters.errorType || '',
    upstream: filters.upstream || '', keyMask: filters.keyMask || ''
  }
}
