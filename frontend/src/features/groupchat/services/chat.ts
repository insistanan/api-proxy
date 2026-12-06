import { apiRequest, apiStreamRequest } from '@/shared/services/http'
import type { ChatMember, ChatMessage, InsightJob } from '@/types/insights'

export const groupchat = {
  messages: (query: { after?: string; before?: string }, signal?: AbortSignal) => apiRequest<{ messages: ChatMessage[]; updates: ChatMessage[] }>(`/insights/chat/messages?${new URLSearchParams(query)}`, { signal }),
  members: (signal?: AbortSignal) => apiRequest<{ members: ChatMember[] }>('/insights/chat/members', { signal }),
  edit: (key: string, edit: { nickname: string; persona: string; locked: boolean }) => apiRequest<void>(`/insights/chat/members/${encodeURIComponent(key)}`, { method: 'PUT', body: JSON.stringify(edit) }),
  avatar: (key: string) => apiRequest<void>(`/insights/chat/members/${encodeURIComponent(key)}/avatar`, { method: 'POST' }),
  round: () => apiRequest<{ id: string }>('/insights/chat/rounds', { method: 'POST' }),
  jobs: (signal?: AbortSignal) => apiRequest<{ jobs: InsightJob[] }>('/insights/chat/jobs', { signal }),
  retry: (id: string) => apiRequest<void>(`/insights/chat/jobs/${encodeURIComponent(id)}/retry`, { method: 'POST' }),
  media: (id: string, signal?: AbortSignal) => apiStreamRequest(`/insights/chat/media/${encodeURIComponent(id)}`, { signal })
}
