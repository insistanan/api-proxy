// 渠道与指标 API：复用统一 HTTP 基础层，保留端点与返回契约。
import { apiRequest, apiJSON, apiEndpoint, apiJSONEndpoint } from '@/shared/services/http'
import type {
  ChannelDeletionImpact,
  ChannelLogsResponse,
  ChannelPool,
  ModelsResponse,
  UpstreamModelsRequest,
  VisionChannelsResponse
} from '@/types'
import type { ApiTab, ChannelApi } from '@/features/channels/services/channel-api'

function channelIdentity(expectedChannelId: string): Record<string, string> {
  if (!expectedChannelId) throw new Error('操作目标缺少稳定渠道 ID，请刷新后重试')
  return { 'X-Channel-ID': expectedChannelId }
}

function normalizePromotionValue(value: unknown): number {
  const parsed = typeof value === 'number' ? value : Number(String(value ?? '').trim())

  if (!Number.isSafeInteger(parsed) || parsed < 0) {
    throw new Error('促销限制必须是有效的非负整数')
  }

  return parsed
}

export function fetchUpstreamModels(
  baseUrl: string,
  apiKey: string = '',
  serviceType?: string,
  options: Omit<UpstreamModelsRequest, 'baseUrl' | 'apiKey' | 'serviceType'> = {}
): Promise<ModelsResponse> {
  return channelsApi.discoverUpstreamModels({ baseUrl, apiKey, serviceType, ...options })
}

export function channelApiByType(type: ApiTab): ChannelApi {
  return channelsApi.channelApi(type)
}

export const channelsApi = {
  getChannelDeletionImpact(type: ApiTab, channelId: number): Promise<ChannelDeletionImpact> {
    return apiRequest(`/${type}/channels/${channelId}/deletion-impact`)
  },
  getChannelPoolDeletionImpact(type: ApiTab, poolId: string): Promise<ChannelDeletionImpact> {
    return apiRequest(`/${type}/pools/${encodeURIComponent(poolId)}/deletion-impact`)
  },
  /**
   * 根据入口协议构造管理 API 的路径前缀。
   * 五组渠道共用这套操作，避免分别维护重复的 CRUD 实现。
   */
  channelApi(type: ApiTab): ChannelApi {
    const p = `/${type}`
    return {
      getChannels: () => apiRequest(`${p}/channels`),
      addChannel: channel => apiJSON(`${p}/channels`, 'POST', channel),
      updateChannel: (id, channel, expectedChannelId) =>
        apiJSON(`${p}/channels/${id}`, 'PUT', { ...channel, expectedChannelId }),
      deleteChannel: (id, expectedId) =>
        apiRequest(`${p}/channels/${id}`, { method: 'DELETE', headers: channelIdentity(expectedId) }),
      addKey: (channelId, apiKey, expectedId) =>
        apiJSON(`${p}/channels/${channelId}/keys`, 'POST', { apiKey }, { headers: channelIdentity(expectedId) }),
      removeKey: (channelId, apiKey, expectedId) =>
        apiJSON(`${p}/channels/${channelId}/keys`, 'DELETE', { apiKey }, { headers: channelIdentity(expectedId) }),
      moveKeyToTop: (channelId, apiKey, expectedId) =>
        apiJSON(`${p}/channels/${channelId}/keys/top`, 'POST', { apiKey }, { headers: channelIdentity(expectedId) }),
      moveKeyToBottom: (channelId, apiKey, expectedId) =>
        apiJSON(`${p}/channels/${channelId}/keys/bottom`, 'POST', { apiKey }, { headers: channelIdentity(expectedId) }),
      reorder: order => apiJSON(`${p}/channels/reorder`, 'POST', { order }),
      setStatus: (channelId, status, expectedId) =>
        apiJSON(`${p}/channels/${channelId}/status`, 'PATCH', { status }, { headers: channelIdentity(expectedId) }),
      setPromotion: (channelId, durationSeconds, count, expectedId) => {
        const duration = normalizePromotionValue(durationSeconds)
        const normalizedCount = normalizePromotionValue(count)
        return apiJSON(
          `${p}/channels/${channelId}/promotion`,
          'POST',
          { duration, count: normalizedCount },
          { headers: channelIdentity(expectedId) }
        )
      },
      pingChannel: id => apiRequest(`${p}/ping/${id}`),
      pingAllChannels: () => apiRequest(`${p}/ping`),
      updateLoadBalance: strategy => apiJSON(`${p}/loadbalance`, 'PUT', { strategy }),
      resumeChannel: (channelId, expectedId) =>
        apiRequest(`${p}/channels/${channelId}/resume`, { method: 'POST', headers: channelIdentity(expectedId) }),
      getChannelMetrics: () => apiRequest(`${p}/channels/metrics`),
      getChannelMetricsHistory: (duration = '24h') => apiRequest(`${p}/channels/metrics/history?duration=${duration}`),
      getChannelKeyMetricsHistory: (channelId, duration = '6h') =>
        apiRequest(`${p}/channels/${channelId}/keys/metrics/history?duration=${duration}`),
      getGlobalStats: (duration = '24h') => apiRequest(`${p}/global/stats/history?duration=${duration}`),
      getChannelDashboard: signal => apiRequest(`${p}/channels/dashboard`, { signal }),
      listMappingTargets: excludeId => {
        const query = excludeId ? `?excludeId=${encodeURIComponent(excludeId)}` : ''
        return apiRequest(`${p}/mapping-targets${query}`)
      },
      listMappingTargetModels: channelId => apiRequest(`${p}/mapping-targets/${encodeURIComponent(channelId)}/models`)
    }
  },

  async getChannelPools(type: ApiTab): Promise<{ pools: ChannelPool[] }> {
    return apiRequest(`/${type}/pools`)
  },

  // 四个会话协议共享的公用纯图片理解池，渠道自带所属协议。
  getVisionChannels: apiEndpoint<VisionChannelsResponse>('/vision-channels'),

  async createChannelPool(
    type: ApiTab,
    pool: Pick<ChannelPool, 'name' | 'modelMatcher'>
  ): Promise<{ pool: ChannelPool }> {
    return apiJSON(`/${type}/pools`, 'POST', pool)
  },

  async updateChannelPool(
    type: ApiTab,
    id: string,
    pool: Partial<Pick<ChannelPool, 'name' | 'modelMatcher'>>
  ): Promise<void> {
    await apiJSON(`/${type}/pools/${encodeURIComponent(id)}`, 'PUT', pool)
  },

  async deleteChannelPool(type: ApiTab, id: string): Promise<void> {
    await apiRequest(`/${type}/pools/${encodeURIComponent(id)}`, { method: 'DELETE' })
  },

  async saveChannelPoolLayout(type: ApiTab, pools: Array<{ poolId: string; channelIds: string[] }>): Promise<void> {
    await apiJSON(`/${type}/pools/layout`, 'PUT', { pools })
  },

  // ============== 多渠道调度 API ==============

  // 复制渠道
  async duplicateChannel(type: ApiTab, channelId: number): Promise<void> {
    await apiRequest(`/${type}/channels/${channelId}/duplicate`, {
      method: 'POST'
    })
  },

  async tidyProblemChannels(type: ApiTab): Promise<void> {
    await apiRequest(`/${type}/channels/tidy`, {
      method: 'POST'
    })
  },

  // 获取渠道指标
  getChannelMetrics: (): ReturnType<ChannelApi['getChannelMetrics']> =>
    channelsApi.channelApi('messages').getChannelMetrics(),

  // 获取调度器统计信息
  async getSchedulerStats(type?: ApiTab): Promise<{
    multiChannelMode: boolean
    activeChannelCount: number
    traceAffinityCount: number
    traceAffinityTTL: string
    failureThreshold: number
    windowSize: number
  }> {
    const query = type && type !== 'messages' ? `?type=${type}` : ''
    return apiRequest(`/messages/channels/scheduler/stats${query}`)
  },

  // 获取渠道仪表盘数据（合并 channels + metrics + stats）
  getChannelDashboard: (
    type: ApiTab = 'messages',
    signal?: AbortSignal
  ): ReturnType<ChannelApi['getChannelDashboard']> => channelsApi.channelApi(type).getChannelDashboard(signal),

  async getChannelLogs(type: ApiTab, channelId: number, signal?: AbortSignal): Promise<ChannelLogsResponse> {
    return apiRequest(`/${type}/channels/${channelId}/logs`, { signal })
  },

  skipUpstreamCooldown: apiJSONEndpoint<{ cooldownId: string }, void>('/upstream/cooldown/skip', 'POST'),

  discoverUpstreamModels: apiJSONEndpoint<UpstreamModelsRequest, ModelsResponse>('/upstream/models', 'POST'),

  // ============== 历史指标 API ==============

  // 获取 Messages 渠道历史指标（用于时间序列图表）
  getChannelMetricsHistory: (
    duration: '1h' | '6h' | '24h' = '24h'
  ): ReturnType<ChannelApi['getChannelMetricsHistory']> =>
    channelsApi.channelApi('messages').getChannelMetricsHistory(duration),

  // ============== Key 级别历史指标 API ==============

  // 获取 Messages 渠道 Key 级别历史指标（用于 Key 趋势图表）
  getChannelKeyMetricsHistory: (
    channelId: number,
    duration: '1h' | '6h' | '24h' | 'today' = '6h'
  ): ReturnType<ChannelApi['getChannelKeyMetricsHistory']> =>
    channelsApi.channelApi('messages').getChannelKeyMetricsHistory(channelId, duration),

  // ============== 全局统计 API ==============

  // 获取 Messages 全局统计历史
  getMessagesGlobalStats: (duration: '1h' | '6h' | '24h' | 'today' = '24h'): ReturnType<ChannelApi['getGlobalStats']> =>
    channelsApi.channelApi('messages').getGlobalStats(duration),

  // 获取 Images 全局统计历史
  getImagesGlobalStats: (duration: '1h' | '6h' | '24h' | 'today' = '24h'): ReturnType<ChannelApi['getGlobalStats']> =>
    channelsApi.channelApi('images').getGlobalStats(duration)
}
