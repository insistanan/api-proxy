import { apiRequest } from '@/shared/services/http'
import type { HistoryListing, HistoryPage, LocalAgent } from '@/types/agent-history'

export const localHistory = {
  list: (agent: LocalAgent, signal: AbortSignal) => apiRequest<HistoryListing>(`/local-sessions?agent=${agent}`, { signal }),
  messages: (key: string, offset: number, signal: AbortSignal) => apiRequest<HistoryPage>(`/local-sessions/${encodeURIComponent(key)}/messages?offset=${offset}&limit=60`, { signal }),
  content: (key: string, revision: string, message: number, block: number, offset: number, signal: AbortSignal) => {
    const query = new URLSearchParams({ revision, message: String(message), block: String(block), offset: String(offset) })
    return apiRequest<{ text: string; total: number }>(`/local-sessions/${encodeURIComponent(key)}/content?${query}`, { signal })
  },
  search: (key: string, query: string, signal: AbortSignal) => apiRequest<{ matches: Array<{ index: number; title: string }>; truncated: boolean; revision: string }>(`/local-sessions/${encodeURIComponent(key)}/search?q=${encodeURIComponent(query)}`, { signal })
}
