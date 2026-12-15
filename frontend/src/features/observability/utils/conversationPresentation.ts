// 对话列表与详情共用的展示格式化，避免视图与拆分子组件重复实现。
import type { ConversationEntry, ConversationKind } from '@/types'

export type ConversationStatusFilter = 'all' | 'active' | 'idle'
export type ConversationOrderMode = 'created' | 'status'

export const timestampOf = (value?: string): number => {
  if (!value) return 0
  const timestamp = new Date(value).getTime()
  return Number.isFinite(timestamp) ? timestamp : 0
}

export const normalizeConversationPrompts = (item?: ConversationEntry | null): string[] => {
  if (!item) return []
  const prompts = Array.isArray(item.prompts) ? item.prompts : []
  const values = prompts.length > 0 ? prompts : [item.firstPrompt || '']
  const seen = new Set<string>()
  return values
    .map(value => String(value || '').trim())
    .filter(value => {
      if (!value || seen.has(value)) return false
      seen.add(value)
      return true
    })
    .slice(0, 3)
}

export const conversationPrompts = (item?: ConversationEntry | null): string[] => normalizeConversationPrompts(item)

export const displayConversationName = (item: ConversationEntry): string =>
  item.name || item.firstPrompt || conversationPrompts(item)[0] || '未命名对话'

export const fallbackModelLabel = (kind: ConversationKind): string => {
  if (kind === 'messages') return 'claude'
  if (kind === 'responses' || kind === 'chat' || kind === 'images' || kind === 'embeddings' || kind === 'decisions')
    return 'GPT'
  if (kind === 'gemini') return 'gemini'
  return '--'
}

export const formatModelChain = (item: ConversationEntry): string => {
  const requested = (item.lastModel || fallbackModelLabel(item.apiKind)).trim()
  const resolved = (item.lastResolvedModel || '').trim()
  if (resolved && requested && resolved !== requested) {
    return `${requested} -> ${resolved}`
  }
  return resolved || requested || '--'
}

export const formatDurationSince = (value: string | undefined, now: number): string => {
  if (!value) return ''
  const timestamp = new Date(value).getTime()
  if (!Number.isFinite(timestamp)) return ''
  const seconds = Math.max(0, Math.floor((now - timestamp) / 1000))
  if (seconds < 60) return `${seconds}秒`
  const minutes = Math.floor(seconds / 60)
  if (minutes < 60) return `${minutes}分钟`
  const hours = Math.floor(minutes / 60)
  if (hours < 24) return `${hours}小时`
  return `${Math.floor(hours / 24)}天`
}

export const formatIdleText = (item: ConversationEntry, now: number): string => {
  const value = item.lastRequestAt || item.lastSeenAt
  const duration = formatDurationSince(value, now)
  return duration ? `${duration}未发送` : '--'
}

export const formatConversationID = (id: string): string => {
  if (id.length <= 15) return id
  return `${id.slice(0, 9)}…${id.slice(-6)}`
}

const dateTimeFormatter = new Intl.DateTimeFormat('zh-CN', {
  month: '2-digit',
  day: '2-digit',
  hour: '2-digit',
  minute: '2-digit',
  hour12: false
})

export const formatConversationDateTime = (value?: string): string => {
  const timestamp = timestampOf(value)
  return timestamp ? dateTimeFormatter.format(timestamp) : '--'
}
