import { ApiError, apiJSON, apiRequest } from '@/shared/services/http'
import {
  SEARCH_OPERATIONS,
  SEARCH_PROVIDERS,
  type SearchActivityResponse,
  type SearchChannel,
  type SearchConfig,
  type SearchOperation,
  type SearchTestResult
} from '@/types/search'

function validChannel(channel: SearchChannel) {
  return (
    typeof channel?.id === 'string' &&
    !!channel.id &&
    SEARCH_PROVIDERS.includes(channel.provider) &&
    typeof channel.enabled === 'boolean' &&
    Number.isInteger(channel.priority) &&
    Number.isInteger(channel.maxConcurrent) &&
    ['bearer', 'header', 'query', 'none'].includes(channel.auth) &&
    [
      channel.name,
      channel.url,
      channel.authName,
      channel.key,
      channel.instructions,
      channel.note,
      channel.template
    ].every(value => typeof value === 'string') &&
    Array.isArray(channel.tags) &&
    channel.tags.every(tag => typeof tag === 'string') &&
    Array.isArray(channel.capabilities) &&
    channel.capabilities.length > 0 &&
    channel.capabilities.every(op => SEARCH_OPERATIONS.includes(op))
  )
}

function configResponse(config: SearchConfig) {
  if (
    typeof config?.revision !== 'string' ||
    !config.revision ||
    !Array.isArray(config.channels) ||
    !config.channels.every(validChannel) ||
    typeof config.defaultSearchId !== 'string' ||
    typeof config.defaultReadId !== 'string' ||
    !Number.isInteger(config.maxResults) ||
    !Number.isInteger(config.maxChars) ||
    !Number.isInteger(config.timeoutSeconds)
  ) {
    throw new ApiError('未收到有效的搜索渠道配置，请重新加载', 200, undefined, 'INVALID_RESPONSE')
  }
  return config
}

function validActivity(id: string, item: SearchActivityResponse['channels'][string]) {
  if (
    item?.channelId !== id ||
    !Number.isInteger(item.running) ||
    !Number.isInteger(item.limit) ||
    !Number.isInteger(item.queued)
  )
    return false
  // 没有日志的渠道只有准入状态；有日志时分段和各时间窗一起返回。
  const { segments, timeWindows } = item
  if (segments === undefined && timeWindows === undefined) return true
  if (!Array.isArray(segments) || !timeWindows) return false
  const windows = [timeWindows['15m'], timeWindows['1h'], timeWindows['6h'], timeWindows['24h']]
  return (
    windows.every(
      stats =>
        Number.isFinite(stats?.successRate) &&
        Number.isInteger(stats.requestCount) &&
        Number.isInteger(stats.successCount) &&
        Number.isInteger(stats.failureCount)
    ) &&
    segments.every(
      segment =>
        Number.isInteger(segment?.requestCount) &&
        Number.isInteger(segment.successCount) &&
        Number.isInteger(segment.failureCount)
    )
  )
}

export const searchApi = {
  async getConfig(signal?: AbortSignal) {
    return configResponse(await apiRequest<SearchConfig>('/search/config', { cache: 'no-store', signal }))
  },
  async saveConfig(config: SearchConfig) {
    return configResponse(await apiJSON<SearchConfig>('/search/config', 'PUT', config))
  },
  async getActivity(signal?: AbortSignal) {
    const response = await apiRequest<SearchActivityResponse>('/search/activity', { cache: 'no-store', signal })
    const channels = response?.channels
    if (
      !channels ||
      typeof channels !== 'object' ||
      Array.isArray(channels) ||
      !Object.entries(channels).every(([id, item]) => validActivity(id, item))
    ) {
      throw new ApiError('未收到有效的搜索渠道活跃度', 200, undefined, 'INVALID_RESPONSE')
    }
    return response
  },
  preview(template: string, operation: SearchOperation, sample: unknown) {
    return apiJSON('/search/preview', 'POST', { template, operation, sample })
  },
  async test(channelId: string, operation: SearchOperation, input: string, signal: AbortSignal) {
    const body = operation === 'search' ? { channelId, operation, query: input } : { channelId, operation, url: input }
    const result = await apiJSON<SearchTestResult>('/search/test', 'POST', body, { signal })
    const valid =
      result?.mode === 'raw'
        ? result.raw != null
        : operation === 'search'
          ? Array.isArray(result?.results)
          : typeof result?.document?.content === 'string'
    if (!valid || !result.requestId || !Number.isFinite(result.durationMs)) {
      throw new ApiError('未收到有效的搜索测试结果', 200, undefined, 'INVALID_RESPONSE')
    }
    return result
  }
}
