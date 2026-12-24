// 洞察、复盘与智能体群聊 API：复用统一 HTTP 基础层。
import { apiJSON, apiReadResponse, apiRequest } from '@/shared/services/http'
import type { ChannelSelectionOption } from '@/types/channel-selection'
import type {
  ChatMember,
  ChatMessage,
  InsightJob,
  InsightProfile,
  InsightsSettings,
  InsightsStatus,
  MemberRouting,
  ReviewReport,
  ReviewTask,
  SessionDetail,
  SessionPage
} from '@/types/insights'

export function encodeSessionKey(key: string): string {
  const bytes = new TextEncoder().encode(key)
  return globalThis
    .btoa(Array.from(bytes, byte => String.fromCharCode(byte)).join(''))
    .replace(/\+/g, '-')
    .replace(/\//g, '_')
    .replace(/=+$/, '')
}

export const insightsSettings = {
  get: (signal?: AbortSignal) => apiRequest<InsightsSettings>('/insights/settings', { signal }),
  save: (settings: InsightsSettings) => apiJSON<InsightsSettings>('/insights/settings', 'PUT', settings),
  status: (signal?: AbortSignal) => apiRequest<InsightsStatus>('/insights/status', { signal }),
  clear: (scope: 'materials' | 'chat', confirmation: string) =>
    apiJSON<void>(`/insights/${scope === 'chat' ? 'chat' : 'materials'}/clear`, 'POST', { confirm: confirmation })
}

export const insightsReview = {
  sessions: (query: { cursor?: string; search?: string; filter?: string }, signal?: AbortSignal) =>
    apiRequest<SessionPage>(`/insights/sessions?${new URLSearchParams(query)}`, { signal }),
  hasSession: (key: string, signal?: AbortSignal) =>
    apiRequest<void>(`/insights/sessions/${encodeSessionKey(key)}`, { method: 'HEAD', signal }),
  session: (key: string, filtered = false, signal?: AbortSignal) =>
    apiRequest<SessionDetail>(`/insights/sessions/${encodeSessionKey(key)}?filtered=${filtered ? '1' : '0'}`, {
      signal
    }),
  report: (key: string, signal?: AbortSignal) =>
    apiRequest<ReviewReport>(`/insights/sessions/${encodeSessionKey(key)}/report`, { signal }),
  tasks: (signal?: AbortSignal) => apiRequest<{ tasks: ReviewTask[] }>('/insights/reviews', { signal }),
  queue: (sessionKey: string, model = '') => apiJSON<ReviewTask>('/insights/reviews', 'POST', { sessionKey, model }),
  cancel: (id: string) => apiRequest<void>(`/insights/reviews/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  profile: (signal?: AbortSignal) => apiRequest<InsightProfile>('/insights/profile', { signal }),
  queueProfile: () => apiRequest<void>('/insights/profile', { method: 'POST' })
}

export const groupchat = {
  messages: (query: { after?: string; before?: string }, signal?: AbortSignal) =>
    apiRequest<{ messages: ChatMessage[]; updates: ChatMessage[] }>(
      `/insights/chat/messages?${new URLSearchParams(query)}`,
      { signal }
    ),
  members: (signal?: AbortSignal) => apiRequest<{ members: ChatMember[] }>('/insights/chat/members', { signal }),
  routeOptions: (signal?: AbortSignal) =>
    apiRequest<{ options: ChannelSelectionOption[] }>('/insights/chat/route-options', { signal }),
  edit: (
    key: string,
    edit: { nickname: string; persona: string; locked: boolean; routing: MemberRouting },
    signal?: AbortSignal
  ) => apiJSON<void>(`/insights/chat/members/${encodeURIComponent(key)}`, 'PUT', edit, { signal }),
  avatar: (key: string, signal?: AbortSignal) =>
    apiRequest<void>(`/insights/chat/members/${encodeURIComponent(key)}/avatar`, { method: 'POST', signal }),
  round: () => apiRequest<{ id: string }>('/insights/chat/rounds', { method: 'POST' }),
  jobs: (signal?: AbortSignal) => apiRequest<{ jobs: InsightJob[] }>('/insights/chat/jobs', { signal }),
  retry: (id: string) => apiRequest<void>(`/insights/chat/jobs/${encodeURIComponent(id)}/retry`, { method: 'POST' }),
  media: (id: string, signal?: AbortSignal) =>
    apiReadResponse(`/insights/chat/media/${encodeURIComponent(id)}`, response => response.blob(), { signal })
}
