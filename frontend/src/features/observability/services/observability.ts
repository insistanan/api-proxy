// 日志与对话 API：复用统一 HTTP 基础层，保留端点与返回契约。
import { apiRequest } from '@/shared/services/http'
import type {
  BlockedLogEntry,
  BlockedLogFilters,
  BlockedLogGroupEntriesResponse,
  BlockedLogsResponse,
  ConversationEntry,
  ConversationKind,
  ConversationRouteOptionsResponse,
  ContextOverview,
  ConversationsResponse,
  LogAPIType,
  LogCallAttempts,
  LogCallFilters,
  LogCallsResponse,
  LogDatesResponse,
  LogStorageStatus,
  LogConversationsResponse,
  LogConversationRequestsResponse,
  PurgeLogsResult,
  RequestLogQueryParams,
  RequestLogsResponse,
  RequestStatsParams,
  RequestStatsResponse,
  RuntimeLogsResponse,
  SystemLogDetail,
  SystemLogsResponse
} from '@/types'

function logSearch<T extends object>(params: T, fields: readonly (keyof T & string)[], initial?: Record<string, string>): URLSearchParams {
  const search = new URLSearchParams(initial)
  for (const field of fields) {
    const value = params[field]
    if (value) search.set(field, String(value))
  }
  return search
}

function querySuffix(search: URLSearchParams): string {
  const query = search.toString()
  return query ? `?${query}` : ''
}

const blockedLogFields = ['apiType', 'blockType', 'category', 'activeOnly', 'from', 'to', 'page'] as const

export const observabilityApi = {
  async getLogStorageStatus(): Promise<LogStorageStatus> {
    return apiRequest('/logs/storage')
  },
  async getLogCalls(params: LogCallFilters & { cursor?: string; limit?: number } = {}): Promise<LogCallsResponse> {
    const search = logSearch(params, ['type', 'q', 'status', 'from', 'to', 'cursor', 'limit'])
    return apiRequest(`/log-calls?${search}`)
  },

  async getLogCallAttempts(requestId: string): Promise<LogCallAttempts> {
    return apiRequest(`/log-call-attempts?${new URLSearchParams({ requestId })}`)
  },

  async getRequestLogs(params: RequestLogQueryParams = {}): Promise<RequestLogsResponse> {
    const search = logSearch(params, [
      'type', 'from', 'to', 'q', 'channel', 'model', 'status', 'errorType', 'upstream', 'keyMask', 'requestId',
      'sort', 'order', 'limit', 'page', 'pageSize'
    ])
    if (params.retried !== undefined) search.set('retried', String(params.retried))
    if (params.stream !== undefined) search.set('stream', String(params.stream))
    return apiRequest(`/request-logs${querySuffix(search)}`)
  },

  async getRequestStats(params: RequestStatsParams = {}, signal?: AbortSignal): Promise<RequestStatsResponse> {
    const search = logSearch(params, [
      'duration', 'from', 'to', 'interval', 'type', 'channel', 'model', 'status', 'errorType', 'upstream', 'keyMask', 'dimensionSort', 'q'
    ])
    if (params.compare !== undefined) search.set('compare', String(params.compare))
    return apiRequest(`/request-stats${querySuffix(search)}`, { signal })
  },

  async getSystemLogs(params: { type?: LogAPIType | ''; limit?: number } = {}): Promise<SystemLogsResponse> {
    const search = logSearch(params, ['type', 'limit'])
    return apiRequest(`/system-logs${querySuffix(search)}`)
  },

  async getSystemLog(requestId: string): Promise<SystemLogDetail> {
    return apiRequest(`/system-logs/${encodeURIComponent(requestId)}`)
  },

  async getLogConversations(params: { type?: LogAPIType | ''; cursor?: string; limit?: number; q?: string; status?: string; from?: string; to?: string } = {}): Promise<LogConversationsResponse> {
    const search = logSearch(params, ['type', 'cursor', 'q', 'status', 'from', 'to', 'limit'])
    return apiRequest(`/log-conversations?${search}`)
  },

  async getLogConversationRequests(params: { key: string; before?: string; anchor?: string; limit?: number }): Promise<LogConversationRequestsResponse> {
    const search = logSearch(params, ['before', 'anchor', 'limit'], { key: params.key })
    return apiRequest(`/log-conversation-requests?${search}`)
  },

  async getLogContextOverview(key: string): Promise<ContextOverview> {
    return apiRequest(`/log-context-overview?${new URLSearchParams({ key })}`)
  },

  async getRuntimeLogs(params: { q?: string; before?: string } = {}): Promise<RuntimeLogsResponse> {
    const search = logSearch(params, ['q', 'before'])
    return apiRequest(`/runtime-logs?${search}`)
  },

  async getBlockedLogs(params: BlockedLogFilters = {}): Promise<BlockedLogsResponse> {
    const search = logSearch(params, [...blockedLogFields, 'pageSize', 'groupBy', 'groupKey'])
    return apiRequest(`/blocked-logs${querySuffix(search)}`)
  },

  async getBlockedLogGroupEntries(params: BlockedLogFilters): Promise<BlockedLogGroupEntriesResponse> {
    const search = logSearch(params, blockedLogFields)
    search.set('pageSize', String(params.pageSize ?? 50))
    search.set('groupKey', params.groupKey ?? '')
    return apiRequest(`/blocked-logs?${search}`)
  },

  async getBlockedLog(id: number): Promise<BlockedLogEntry> {
    return apiRequest(`/blocked-logs/${id}`)
  },

  async deleteBlockedLog(id: number): Promise<void> {
    await apiRequest(`/blocked-logs/${id}`, { method: 'DELETE' })
  },

  async clearBlockedLogs(): Promise<{ deleted: number }> {
    return apiRequest('/blocked-logs', { method: 'DELETE' })
  },

  async getLogDates(): Promise<LogDatesResponse> {
    return apiRequest('/logs/dates')
  },

  async purgeLogs(body: { scope: 'all' | 'day' | 'compact'; date?: string }): Promise<{ success: boolean; purged: PurgeLogsResult }> {
    return apiRequest('/logs/purge', { method: 'POST', body: JSON.stringify(body) })
  },

  async getConversations(params?: { q?: string; kind?: ConversationKind; page?: number; pageSize?: number; status?: 'all' | 'active' | 'idle'; order?: 'created' | 'status' }): Promise<ConversationsResponse> {
    if (!params) return apiRequest('/conversations')
    const search = logSearch(params, ['q', 'kind', 'page', 'pageSize', 'status', 'order'])
    return apiRequest(`/conversations${querySuffix(search)}`)
  },

  async getConversation(id: string): Promise<ConversationEntry> {
    return apiRequest(`/conversations/${encodeURIComponent(id)}`)
  },

  async setConversationName(id: string, name: string): Promise<ConversationEntry> {
    return apiRequest(`/conversations/${encodeURIComponent(id)}/name`, {
      method: 'PUT',
      body: JSON.stringify({ name })
    })
  },

  async deleteConversation(id: string): Promise<void> {
    await apiRequest(`/conversations/${encodeURIComponent(id)}`, {
      method: 'DELETE'
    })
  },

  async deleteAllConversations(): Promise<void> {
    await apiRequest('/conversations', {
      method: 'DELETE'
    })
  },

  async getConversationRouteOptions(): Promise<ConversationRouteOptionsResponse> {
    return apiRequest('/conversations/route-options')
  },

  async setConversationRoute(id: string, kind: ConversationKind, channelIndex: number, channelId: string): Promise<ConversationEntry> {
    return apiRequest(`/conversations/${encodeURIComponent(id)}/route`, {
      method: 'PUT',
      body: JSON.stringify({ kind, channelIndex, channelId })
    })
  },

  async clearConversationRoute(id: string): Promise<ConversationEntry> {
    return apiRequest(`/conversations/${encodeURIComponent(id)}/route`, {
      method: 'DELETE'
    })
  },
}
