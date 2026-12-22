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
  search: { title: 'Search', color: 'info' },
  cmd_gate: { title: '命令 AI 复核', color: 'warning' },
  llmgate: { title: '内部 AI 调用', color: 'secondary' },
  skill_translation: { title: 'Skill 翻译', color: 'info' },
  insights_review: { title: '对话复盘', color: 'primary' },
  insights_profile: { title: '提问画像', color: 'primary' },
  insights_summary: { title: '工作日记', color: 'secondary' },
  insights_persona: { title: '群聊人设', color: 'secondary' },
  insights_avatar: { title: '群聊头像', color: 'secondary' },
  insights_chat: { title: '群聊发言', color: 'success' }
}

export function logProtocolOptions(all = '全部协议') {
  return [
    { title: all, value: '' as const },
    ...(Object.keys(protocols) as LogAPIType[]).map(value => ({ title: protocols[value].title, value }))
  ]
}

export const logProtocol = (value?: string) => protocols[(value || '').toLowerCase() as LogAPIType]

export const logStatusItems = [
  { title: '全部状态', value: '' },
  { title: '已完成', value: 'completed' },
  { title: '失败', value: 'failed' },
  { title: '已取消', value: 'cancelled' },
  { title: '未正常收尾', value: 'interrupted' },
  { title: '已拦截', value: 'blocked' },
  { title: '状态未知', value: 'unknown' }
]

export function logStatusLabel(status?: string): string {
  return logStatusItems.find(item => item.value && item.value === status)?.title || status || '状态未知'
}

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
    type: filters.type || '',
    channel: filters.channel || null,
    model: filters.model || null,
    status: filters.status || '',
    errorType: filters.errorType || null,
    upstream: filters.upstream || null,
    keyMask: filters.keyMask || null
  }
}

export function dimensionQuery(filters: RequestDimensions): RequestStatsDrill {
  return {
    type: filters.type || '',
    channel: filters.channel || '',
    model: filters.model || '',
    status: filters.status,
    errorType: filters.errorType || '',
    upstream: filters.upstream || '',
    keyMask: filters.keyMask || ''
  }
}
