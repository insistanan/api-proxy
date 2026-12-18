// 网关设置 API：复用统一 HTTP 基础层，保留端点与返回契约。
import { apiRequest, apiReadResponse, apiEndpoint, apiJSON, apiJSONEndpoint } from '@/shared/services/http'
import type {
  AgentPromptApplyAllResult,
  ApiTab,
  AppSettings,
  ClientDisguiseIdentity,
  ClientDisguiseProtocol,
  ClientDisguiseStatus,
  ConfigImportResult,
  ModelSuggestion,
  AIChannelOption,
  ScheduleConfig,
  SettingsPatchPayload,
  FingerprintScheduleStatus
} from '@/types'

function readModelSuggestions(entries: ModelSuggestion[]): ModelSuggestion[] {
  if (
    !Array.isArray(entries) ||
    entries.some(
      entry =>
        !entry ||
        typeof entry.name !== 'string' ||
        !Array.isArray(entry.protocols) ||
        entry.protocols.some(protocol => typeof protocol !== 'string')
    )
  ) {
    throw new Error('服务端未返回有效的模型建议列表')
  }
  return entries
}

export const settingsApi = {
  exportConfig: () =>
    apiReadResponse(
      '/settings/export',
      response => {
        const type = response.headers.get('Content-Type')?.split(';')[0]
        if (type !== 'application/zip' && type !== 'application/json') {
          throw new Error('服务器未返回配置归档')
        }
        return response.blob()
      },
      { cache: 'no-store', signal: AbortSignal.timeout(30_000) }
    ),

  importConfig: (file: File): Promise<ConfigImportResult> => {
    const form = new FormData()
    form.append('file', file)
    return apiRequest<ConfigImportResult>('/settings/import', {
      method: 'POST',
      body: form,
      signal: AbortSignal.timeout(60_000)
    })
  },

  // 获取网关设置
  getSettings: apiEndpoint<AppSettings>('/settings'),

  getAIChannels: apiEndpoint<AIChannelOption[]>('/ai/channels'),

  updateSettings: apiJSONEndpoint<SettingsPatchPayload, AppSettings>('/settings', 'PUT'),

  getSchedules: apiEndpoint<ScheduleConfig>('/settings/schedules'),
  updateSchedules: apiJSONEndpoint<ScheduleConfig, ScheduleConfig>('/settings/schedules', 'PUT'),
  getFingerprintScheduleStatus: apiEndpoint<FingerprintScheduleStatus>('/settings/schedules/fingerprint-status'),

  /** 把一份提示词内容写入全部智能体的全局提示词文件，逐项返回结果 */
  applyPromptToAllAgents: apiJSONEndpoint<{ content: string }, AgentPromptApplyAllResult>(
    '/settings/agent-prompts/apply-all',
    'POST'
  ),

  async getModelSuggestions(signal?: AbortSignal): Promise<ModelSuggestion[]> {
    return readModelSuggestions(await apiRequest<ModelSuggestion[]>('/settings/model-suggestions', { signal }))
  },

  async saveModelSuggestions(entries: ModelSuggestion[]): Promise<ModelSuggestion[]> {
    const saved = await apiJSON<ModelSuggestion[]>('/settings/model-suggestions', 'PUT', entries)
    return readModelSuggestions(saved)
  },

  // 获取 Fuzzy 模式状态
  getFuzzyMode: apiEndpoint<{ fuzzyModeEnabled: boolean; fuzzyModeByProtocol: Record<ApiTab, boolean> }>(
    '/settings/fuzzy-mode'
  ),

  // 设置 Fuzzy 模式状态
  async setFuzzyMode(protocol: ApiTab, enabled: boolean): Promise<void> {
    await apiJSON('/settings/fuzzy-mode', 'PUT', { protocol, enabled })
  },

  // 获取各入口协议的熔断机制开关状态
  getCircuitBreaker: apiEndpoint<{ circuitBreakerEnabled: boolean; circuitBreakerByProtocol: Record<ApiTab, boolean> }>(
    '/settings/circuit-breaker'
  ),

  // 设置指定入口协议的熔断机制开关
  async setCircuitBreaker(protocol: ApiTab, enabled: boolean): Promise<void> {
    await apiJSON('/settings/circuit-breaker', 'PUT', { protocol, enabled })
  },

  // 获取各入口协议的客户端伪装状态
  getClientDisguise: apiEndpoint<ClientDisguiseStatus>('/settings/client-disguise'),

  refreshClientDisguise: apiEndpoint<{ queued: boolean }>('/settings/client-disguise/sync', 'POST'),

  // 设置指定入口协议的客户端伪装身份
  async setClientDisguise(protocol: ClientDisguiseProtocol, identity: ClientDisguiseIdentity): Promise<void> {
    await apiJSON('/settings/client-disguise', 'PUT', { protocol, identity })
  }
}
