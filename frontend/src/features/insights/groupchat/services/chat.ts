import { apiRequest, apiReadResponse } from '@/shared/services/http'
import type { ChatMember, ChatMessage, InsightJob, MemberRouting } from '@/types/insights'
import type { ChannelSelectionOption } from '@/types/channel-selection'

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
  ) =>
    apiRequest<void>(`/insights/chat/members/${encodeURIComponent(key)}`, {
      method: 'PUT',
      body: JSON.stringify(edit),
      signal
    }),
  avatar: (key: string, signal?: AbortSignal) =>
    apiRequest<void>(`/insights/chat/members/${encodeURIComponent(key)}/avatar`, { method: 'POST', signal }),
  round: () => apiRequest<{ id: string }>('/insights/chat/rounds', { method: 'POST' }),
  jobs: (signal?: AbortSignal) => apiRequest<{ jobs: InsightJob[] }>('/insights/chat/jobs', { signal }),
  retry: (id: string) => apiRequest<void>(`/insights/chat/jobs/${encodeURIComponent(id)}/retry`, { method: 'POST' }),
  media: (id: string, signal?: AbortSignal) =>
    apiReadResponse(`/insights/chat/media/${encodeURIComponent(id)}`, response => response.blob(), { signal })
}
