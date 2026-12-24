// 渠道、模型可用性、指纹验证、快速测试与保活 API：统一走共享 HTTP 基础层。
import { apiEndpoint, apiJSON, apiJSONEndpoint, apiRequest } from '@/shared/services/http'
import type {
  ApiTab,
  CacheKeepaliveStatus,
  Channel,
  ChannelDashboardResponse,
  ChannelDeletionImpact,
  ChannelKeyMetricsHistoryResponse,
  ChannelLogsResponse,
  ChannelPayload,
  ChannelPool,
  ChannelStatus,
  ChannelsResponse,
  CreatedChannelResponse,
  MappingTargetChannelsResponse,
  ModelsResponse,
  PingResult,
  UpstreamModelsRequest,
  VisionChannelsResponse
} from '@/types'
import type { ModelAvailabilityResponse } from '@/types/model-availability'
import type { FingerprintTask } from '@/types/model-fingerprint'
import type { QuickTestPlan, QuickTestTask } from '@/types/quick-test'

export interface ChannelApi {
  getChannels(): Promise<ChannelsResponse>
  addChannel(channel: Omit<ChannelPayload, 'status'>): Promise<CreatedChannelResponse>
  updateChannel(id: number, channel: Partial<Channel>, expectedChannelId?: string): Promise<void>
  deleteChannel(id: number, expectedChannelId: string): Promise<void>
  setStatus(channelId: number, status: ChannelStatus, expectedChannelId: string): Promise<void>
  setPromotion(channelId: number, durationSeconds: number, count: number, expectedChannelId: string): Promise<void>
  pingChannel(id: number): Promise<PingResult>
  pingAllChannels(): Promise<Array<{ id: number; name: string; latency: number; status: string }>>
  getChannelKeyMetricsHistory(
    channelId: number,
    duration?: '1h' | '6h' | '24h' | 'today'
  ): Promise<ChannelKeyMetricsHistoryResponse>
  getChannelDashboard(signal?: AbortSignal): Promise<ChannelDashboardResponse>
  listMappingTargets(excludeId?: string): Promise<MappingTargetChannelsResponse>
  listMappingTargetModels(channelId: string): Promise<ModelsResponse>
}

export const FREE_POOL_ID = 'builtin-free'

export interface FreeChannelsConfig {
  kilo: {
    enabled: boolean
    maxBranchConcurrency?: number
    models: string[]
    manualOrder?: boolean
    syncedAt?: string
  }
}

export interface URLProbeInput {
  proxyMode?: string
  proxyUrl?: string
  insecureSkipVerify?: boolean
}

export interface URLProbeResult {
  latencyMs: number
  statusCode: number
  reachable: boolean
  error?: string
}

export interface CacheKeepaliveSnapshot {
  paused: boolean
  sessions: CacheKeepaliveStatus[]
  capacityRejections: number
}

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
  /** 各入口协议共用渠道操作，只改变管理 API 前缀。 */
  channelApi(type: ApiTab): ChannelApi {
    const p = `/${type}`
    return {
      getChannels: () => apiRequest(`${p}/channels`),
      addChannel: channel => apiJSON(`${p}/channels`, 'POST', channel),
      updateChannel: (id, channel, expectedChannelId) =>
        apiJSON(`${p}/channels/${id}`, 'PUT', { ...channel, expectedChannelId }),
      deleteChannel: (id, expectedId) =>
        apiRequest(`${p}/channels/${id}`, { method: 'DELETE', headers: channelIdentity(expectedId) }),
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
      getChannelKeyMetricsHistory: (channelId, duration = '6h') =>
        apiRequest(`${p}/channels/${channelId}/keys/metrics/history?duration=${duration}`),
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

  getChannelDashboard: (
    type: ApiTab = 'messages',
    signal?: AbortSignal
  ): ReturnType<ChannelApi['getChannelDashboard']> => channelsApi.channelApi(type).getChannelDashboard(signal),

  async getChannelLogs(type: ApiTab, channelId: number, signal?: AbortSignal): Promise<ChannelLogsResponse> {
    return apiRequest(`/${type}/channels/${channelId}/logs`, { signal })
  },

  getCacheKeepalive(channelId: string, signal?: AbortSignal): Promise<CacheKeepaliveSnapshot> {
    return apiRequest<CacheKeepaliveSnapshot>(`/channels/${encodeURIComponent(channelId)}/cache-keepalive`, { signal })
  },

  stopCacheKeepalive(channelId: string, sessionId = '', signal?: AbortSignal): Promise<void> {
    return apiJSON(`/channels/${encodeURIComponent(channelId)}/cache-keepalive/stop`, 'POST', { sessionId }, { signal })
  },

  skipUpstreamCooldown: apiJSONEndpoint<{ cooldownId: string }, void>('/upstream/cooldown/skip', 'POST'),

  discoverUpstreamModels: apiJSONEndpoint<UpstreamModelsRequest, ModelsResponse>('/upstream/models', 'POST')
}

export const freeChannelsApi = {
  get: () => apiRequest<FreeChannelsConfig>('/free-channels'),
  setBranchConcurrency: (maxBranchConcurrency: number) =>
    apiJSON<FreeChannelsConfig>('/free-channels/kilo', 'PUT', { maxBranchConcurrency }),
  setEnabled: (enabled: boolean) => apiJSON<FreeChannelsConfig>('/free-channels/kilo', 'PUT', { enabled }),
  setModelOrder: (current: FreeChannelsConfig['kilo'], models: string[], automatic: boolean) =>
    apiJSON<FreeChannelsConfig>('/free-channels/kilo', 'PUT', {
      modelOrder: { expectedModels: current.models, expectedManualOrder: !!current.manualOrder, models, automatic }
    }),
  syncModels: () => apiRequest<FreeChannelsConfig>('/free-channels/kilo/models/sync', { method: 'POST' })
}

export function getModelAvailability(type: ApiTab, signal: AbortSignal) {
  return apiRequest<ModelAvailabilityResponse>(`/model-availability?type=${type}`, { signal })
}

export function startModelFingerprint(
  channelId: string,
  input: { model: string; urlIndex: number; keyIndex: number; effort: string },
  signal: AbortSignal
): Promise<FingerprintTask> {
  return apiJSON<FingerprintTask>(`/channels/${encodeURIComponent(channelId)}/fingerprint`, 'POST', input, { signal })
}

export function getModelFingerprint(channelId: string, signal: AbortSignal): Promise<FingerprintTask | null> {
  return apiRequest<FingerprintTask | null>(`/channels/${encodeURIComponent(channelId)}/fingerprint`, { signal })
}

export function stopModelFingerprint(channelId: string, taskId: string, signal: AbortSignal): Promise<FingerprintTask> {
  return apiRequest<FingerprintTask>(
    `/channels/${encodeURIComponent(channelId)}/fingerprint/${encodeURIComponent(taskId)}`,
    { method: 'DELETE', signal }
  )
}

export function retryModelFingerprintSample(
  channelId: string,
  taskId: string,
  index: number,
  signal: AbortSignal
): Promise<FingerprintTask> {
  return apiRequest<FingerprintTask>(
    `/channels/${encodeURIComponent(channelId)}/fingerprint/${encodeURIComponent(taskId)}/samples/${index}/retry`,
    { method: 'POST', signal }
  )
}

export function retryFailedModelFingerprint(
  channelId: string,
  taskId: string,
  signal: AbortSignal
): Promise<FingerprintTask> {
  return apiRequest<FingerprintTask>(
    `/channels/${encodeURIComponent(channelId)}/fingerprint/${encodeURIComponent(taskId)}/retry`,
    { method: 'POST', signal }
  )
}

function quickTestQuery(protocol: ApiTab, channelId: string, mode: QuickTestPlan['mode']) {
  return new URLSearchParams({ protocol, channelId, mode }).toString()
}

export function startQuickTest(plan: QuickTestPlan, signal: AbortSignal) {
  return apiJSON<QuickTestTask>('/quick-tests', 'POST', plan, { signal })
}

export function latestQuickTest(protocol: ApiTab, channelId: string, mode: QuickTestPlan['mode'], signal: AbortSignal) {
  return apiRequest<{ task: QuickTestTask | null }>(`/quick-tests?${quickTestQuery(protocol, channelId, mode)}`, {
    signal
  })
}

export function stopQuickTest(task: QuickTestTask, signal: AbortSignal) {
  const { protocol, channelId, mode } = task.plan
  return apiRequest<QuickTestTask>(`/quick-tests/${task.id}/stop?${quickTestQuery(protocol, channelId, mode)}`, {
    method: 'POST',
    signal
  })
}

export function probeURL(baseUrl: string, options: URLProbeInput, signal: AbortSignal): Promise<URLProbeResult> {
  return apiJSON<URLProbeResult>(
    '/upstream/latency',
    'POST',
    {
      baseUrl,
      proxyMode: options.proxyMode,
      proxyUrl: options.proxyUrl,
      insecureSkipVerify: options.insecureSkipVerify
    },
    { signal }
  )
}
