import { apiRequest, apiJSON } from '@/shared/services/http'
import type { SessionPage, SessionDetail, ReviewReport, ReviewTask, InsightProfile } from '@/types/insights'

export function encodeSessionKey(key: string): string {
  const bytes = new TextEncoder().encode(key)
  return globalThis
    .btoa(Array.from(bytes, byte => String.fromCharCode(byte)).join(''))
    .replace(/\+/g, '-')
    .replace(/\//g, '_')
    .replace(/=+$/, '')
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
