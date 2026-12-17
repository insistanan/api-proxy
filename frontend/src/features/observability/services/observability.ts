// 日志与对话 API：复用统一 HTTP 基础层，保留端点与返回契约。
import { apiRequest, apiEndpoint, apiJSON, apiJSONEndpoint } from '@/shared/services/http'
import type {
  AddBlockedLogAllowlistRequest,
  AddBlockedLogAllowlistResponse,
  BlockedLogEntry,
  BlockedLogSecrets,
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

function logSearch<T extends object>(
  params: T,
  fields: readonly (keyof T & string)[],
  initial?: Record<string, string>
): URLSearchParams {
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
  getLogStorageStatus: apiEndpoint<LogStorageStatus>('/logs/storage'),
  async getLogCalls(params: LogCallFilters & { cursor?: string; limit?: number } = {}): Promise<LogCallsResponse> {
    const search = logSearch(params, ['type', 'q', 'status', 'from', 'to', 'cursor', 'limit'])
    return apiRequest(`/log-calls?${search}`)
  },

  async getLogCallAttempts(requestId: string): Promise<LogCallAttempts> {
    return apiRequest(`/log-call-attempts?${new URLSearchParams({ requestId })}`)
  },

  async getRequestLogs(params: RequestLogQueryParams = {}, signal?: AbortSignal): Promise<RequestLogsResponse> {
    const search = logSearch(params, [
      'type',
      'from',
      'to',
      'q',
      'channel',
      'model',
      'status',
      'errorType',
      'upstream',
      'keyMask',
      'requestId',
      'sort',
      'order',
      'limit',
      'page',
      'pageSize'
    ])
    if (params.retried !== undefined) search.set('retried', String(params.retried))
    if (params.stream !== undefined) search.set('stream', String(params.stream))
    return apiRequest(`/request-logs${querySuffix(search)}`, { signal })
  },

  async getRequestStats(params: RequestStatsParams = {}, signal?: AbortSignal): Promise<RequestStatsResponse> {
    const search = logSearch(params, [
      'duration',
      'from',
      'to',
      'interval',
      'type',
      'channel',
      'model',
      'status',
      'errorType',
      'upstream',
      'keyMask',
      'dimensionSort',
      'q'
    ])
    if (params.compare !== undefined) search.set('compare', String(params.compare))
    return apiRequest(`/request-stats${querySuffix(search)}`, { signal })
  },

  async getSystemLogs(params: { type?: LogAPIType | ''; limit?: number } = {}): Promise<SystemLogsResponse> {
    const search = logSearch(params, ['type', 'limit'])
    return apiRequest(`/system-logs${querySuffix(search)}`)
  },

  async getSystemLog(requestId: string, signal?: AbortSignal): Promise<SystemLogDetail> {
    return apiRequest(`/system-logs/${encodeURIComponent(requestId)}`, { signal })
  },

  async getLogConversations(
    params: {
      type?: LogAPIType | ''
      cursor?: string
      limit?: number
      q?: string
      status?: string
      from?: string
      to?: string
    } = {},
    signal?: AbortSignal
  ): Promise<LogConversationsResponse> {
    const search = logSearch(params, ['type', 'cursor', 'q', 'status', 'from', 'to', 'limit'])
    return apiRequest(`/log-conversations?${search}`, { signal })
  },

  async getLogConversationRequests(
    params: { key: string; before?: string; anchor?: string; limit?: number },
    signal?: AbortSignal
  ): Promise<LogConversationRequestsResponse> {
    const search = logSearch(params, ['before', 'anchor', 'limit'], { key: params.key })
    return apiRequest(`/log-conversation-requests?${search}`, { signal })
  },

  async getLogContextOverview(key: string, signal?: AbortSignal): Promise<ContextOverview> {
    return apiRequest(`/log-context-overview?${new URLSearchParams({ key })}`, { signal })
  },

  async getRuntimeLogs(
    params: { q?: string; before?: string } = {},
    signal?: AbortSignal
  ): Promise<RuntimeLogsResponse> {
    const search = logSearch(params, ['q', 'before'])
    return apiRequest(`/runtime-logs?${search}`, { signal })
  },

  async getBlockedLogs(params: BlockedLogFilters = {}, signal?: AbortSignal): Promise<BlockedLogsResponse> {
    const search = logSearch(params, [...blockedLogFields, 'pageSize', 'groupBy', 'groupKey'])
    return apiRequest(`/blocked-logs${querySuffix(search)}`, { signal })
  },

  async getBlockedLogGroupEntries(
    params: BlockedLogFilters,
    signal?: AbortSignal
  ): Promise<BlockedLogGroupEntriesResponse> {
    const search = logSearch(params, blockedLogFields)
    search.set('pageSize', String(params.pageSize ?? 50))
    search.set('groupKey', params.groupKey ?? '')
    return apiRequest(`/blocked-logs?${search}`, { signal })
  },

  async getBlockedLog(id: number, signal?: AbortSignal): Promise<BlockedLogEntry> {
    return apiRequest(`/blocked-logs/${id}`, { signal })
  },

  async revealBlockedLogSecrets(id: number, signal?: AbortSignal): Promise<BlockedLogSecrets> {
    return apiRequest(`/blocked-logs/${id}/secrets`, { signal })
  },

  async addBlockedLogAllowlist(request: AddBlockedLogAllowlistRequest): Promise<AddBlockedLogAllowlistResponse> {
    return apiJSON('/blocked-logs/allowlist', 'POST', request)
  },

  async deleteBlockedLog(id: number): Promise<void> {
    await apiRequest(`/blocked-logs/${id}`, { method: 'DELETE' })
  },

  clearBlockedLogs: apiEndpoint<{ deleted: number }>('/blocked-logs', 'DELETE'),

  getLogDates: apiEndpoint<LogDatesResponse>('/logs/dates'),

  purgeLogs: apiJSONEndpoint<
    { scope: 'all' | 'day' | 'compact'; date?: string },
    { success: boolean; purged: PurgeLogsResult }
  >('/logs/purge', 'POST'),

  async getConversations(
    params?: {
      q?: string
      kind?: ConversationKind
      page?: number
      pageSize?: number
      status?: 'all' | 'active' | 'idle'
      order?: 'created' | 'status'
    },
    signal?: AbortSignal
  ): Promise<ConversationsResponse> {
    if (!params) return apiRequest('/conversations', { signal })
    const search = logSearch(params, ['q', 'kind', 'page', 'pageSize', 'status', 'order'])
    return apiRequest(`/conversations${querySuffix(search)}`, { signal })
  },

  async getConversation(id: string): Promise<ConversationEntry> {
    return apiRequest(`/conversations/${encodeURIComponent(id)}`)
  },

  async setConversationName(id: string, name: string): Promise<ConversationEntry> {
    return apiJSON(`/conversations/${encodeURIComponent(id)}/name`, 'PUT', { name })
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

  getConversationRouteOptions: apiEndpoint<ConversationRouteOptionsResponse>('/conversations/route-options'),

  async setConversationRoute(
    id: string,
    kind: ConversationKind,
    channelIndex: number,
    channelId: string
  ): Promise<ConversationEntry> {
    return apiJSON(`/conversations/${encodeURIComponent(id)}/route`, 'PUT', { kind, channelIndex, channelId })
  },

  async clearConversationRoute(id: string): Promise<ConversationEntry> {
    return apiRequest(`/conversations/${encodeURIComponent(id)}/route`, {
      method: 'DELETE'
    })
  }
}
