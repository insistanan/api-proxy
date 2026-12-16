import { apiRequest } from '@/shared/services/http'
import type { HistoryListing, HistoryPage, HistoryMatch, HistoryDeleteResult, LocalAgent } from '@/types/agent-history'

export const HISTORY_LIST_PAGE_SIZE = 50

export const localHistory = {
  previewDelete: (key: string, signal: AbortSignal) =>
    apiRequest<{ token: string; targets: string[]; message: string }>(
      `/local-sessions/${encodeURIComponent(key)}/delete-preview`,
      { method: 'POST', signal }
    ),
  remove: (key: string, token: string, signal: AbortSignal) =>
    apiRequest<HistoryDeleteResult>(`/local-sessions/${encodeURIComponent(key)}`, {
      method: 'DELETE',
      body: JSON.stringify({ token }),
      signal
    }),
  restore: (token: string, signal: AbortSignal) =>
    apiRequest<HistoryDeleteResult>('/local-sessions/restore', {
      method: 'POST',
      body: JSON.stringify({ token }),
      signal
    }),
  list: (
    agent: LocalAgent | '',
    signal: AbortSignal,
    options: { query?: string; project?: string; offset?: number; limit?: number; refresh?: boolean } = {}
  ) =>
    apiRequest<HistoryListing>(
      `/local-sessions?${new URLSearchParams({ agent, q: options.query ?? '', project: options.project ?? '', offset: String(options.offset ?? 0), limit: String(options.limit ?? HISTORY_LIST_PAGE_SIZE), refresh: String(options.refresh ?? false) })}`,
      { signal }
    ),
  messages: (key: string, offset: number, signal: AbortSignal) =>
    apiRequest<HistoryPage>(`/local-sessions/${encodeURIComponent(key)}/messages?offset=${offset}&limit=60`, {
      signal
    }),
  content: (key: string, revision: string, message: number, block: number, offset: number, signal: AbortSignal) => {
    const query = new URLSearchParams({
      revision,
      message: String(message),
      block: String(block),
      offset: String(offset)
    })
    return apiRequest<{ text: string; total: number }>(`/local-sessions/${encodeURIComponent(key)}/content?${query}`, {
      signal
    })
  },
  search: (key: string, query: string, signal: AbortSignal) =>
    apiRequest<{ matches: HistoryMatch[]; truncated: boolean; revision: string }>(
      `/local-sessions/${encodeURIComponent(key)}/search?q=${encodeURIComponent(query)}`,
      { signal }
    )
}
