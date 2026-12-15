import { ApiError, apiJSON, apiRequest } from '@/shared/services/http'
import type { SearchActivityResponse, SearchConfig, SearchOperation, SearchTestResult } from '@/types/search'

function configResponse(config: SearchConfig, committed: boolean) {
  if (!config?.revision || !Array.isArray(config.channels)) {
    throw new ApiError('未收到有效的搜索渠道配置，请重新加载', 200, undefined, 'INVALID_RESPONSE', committed)
  }
  return config
}

export const searchApi = {
  async getConfig() {
    return configResponse(await apiRequest<SearchConfig>('/search/config', { cache: 'no-store' }), false)
  },
  async saveConfig(config: SearchConfig) {
    return configResponse(await apiJSON<SearchConfig>('/search/config', 'PUT', config), true)
  },
  getActivity(signal?: AbortSignal) {
    return apiRequest<SearchActivityResponse>('/search/activity', { cache: 'no-store', signal })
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
