// 网关设置 API：复用统一 HTTP 基础层，保留端点与返回契约。
import { ApiError, apiRequest, apiReadResponse, apiEndpoint, apiJSON, apiJSONEndpoint } from '@/shared/services/http'
import { API_TABS, CONVERSATION_PROTOCOLS, CLIENT_IDENTITY_OPTIONS } from '@/types'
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

// 连接中断或成功响应缺失时，不能假定写入失败后重发。
export function requiresSettingsReload(error: unknown) {
  if (error instanceof TypeError || error instanceof DOMException) return true
  return (
    error instanceof ApiError &&
    (error.committed || (error.code === 'INVALID_RESPONSE' && error.status >= 200 && error.status < 300))
  )
}

type ProtocolFlags = Record<ApiTab, boolean>

function readProtocolFlags(flags: ProtocolFlags) {
  if (API_TABS.some(protocol => typeof flags?.[protocol] !== 'boolean')) {
    throw new ApiError('服务端未返回完整的协议开关状态', 200, undefined, 'INVALID_RESPONSE')
  }
  return flags
}

function readModelSuggestions(entries: ModelSuggestion[]): ModelSuggestion[] {
  if (
    !Array.isArray(entries) ||
    entries.some(
      entry =>
        !entry ||
        typeof entry.name !== 'string' ||
        !Array.isArray(entry.protocols) ||
        entry.protocols.some(protocol => !API_TABS.includes(protocol))
    )
  ) {
    throw new ApiError('服务端未返回有效的模型建议列表', 200, undefined, 'INVALID_RESPONSE')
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

  getSchedules: (signal?: AbortSignal) => apiRequest<ScheduleConfig>('/settings/schedules', { signal }),
  updateSchedules: apiJSONEndpoint<ScheduleConfig, ScheduleConfig>('/settings/schedules', 'PUT'),
  async getFingerprintScheduleStatus(signal?: AbortSignal) {
    const status = await apiRequest<FingerprintScheduleStatus>('/settings/schedules/fingerprint-status', { signal })
    if (typeof status?.running !== 'boolean') throw new Error('未收到指纹检测状态')
    return status
  },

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

  async getFuzzyMode(signal: AbortSignal) {
    const result = await apiRequest<{ fuzzyModeByProtocol: ProtocolFlags }>('/settings/fuzzy-mode', { signal })
    return readProtocolFlags(result?.fuzzyModeByProtocol)
  },

  async setFuzzyMode(protocol: ApiTab, enabled: boolean) {
    const saved = await apiJSON<{ success: boolean; protocol: ApiTab; fuzzyModeEnabled: boolean }>(
      '/settings/fuzzy-mode',
      'PUT',
      { protocol, enabled }
    )
    if (saved?.success !== true || saved.protocol !== protocol || saved.fuzzyModeEnabled !== enabled) {
      throw new ApiError('未能确认故障转移状态', 200, undefined, 'INVALID_RESPONSE')
    }
  },

  async getCircuitBreaker(signal: AbortSignal) {
    const result = await apiRequest<{ circuitBreakerByProtocol: ProtocolFlags }>('/settings/circuit-breaker', {
      signal
    })
    return readProtocolFlags(result?.circuitBreakerByProtocol)
  },

  async setCircuitBreaker(protocol: ApiTab, enabled: boolean) {
    const saved = await apiJSON<{ success: boolean; protocol: ApiTab; circuitBreakerEnabled: boolean }>(
      '/settings/circuit-breaker',
      'PUT',
      { protocol, enabled }
    )
    if (saved?.success !== true || saved.protocol !== protocol || saved.circuitBreakerEnabled !== enabled) {
      throw new ApiError('未能确认熔断状态', 200, undefined, 'INVALID_RESPONSE')
    }
  },

  async getClientDisguise(signal: AbortSignal) {
    const status = await apiRequest<ClientDisguiseStatus>('/settings/client-disguise', { signal })
    const identities = status?.identitiesByProtocol
    if (
      typeof status?.sync?.syncing !== 'boolean' ||
      typeof status.antigravityPrompt?.source !== 'string' ||
      identities?.gemini !== 'antigravity' ||
      CONVERSATION_PROTOCOLS.some(
        protocol => !CLIENT_IDENTITY_OPTIONS.some(item => item.value === identities[protocol])
      )
    ) {
      throw new ApiError('服务端未返回完整的客户端身份状态', 200, undefined, 'INVALID_RESPONSE')
    }
    return status
  },

  refreshClientDisguise: apiEndpoint<{ queued: boolean }>('/settings/client-disguise/sync', 'POST'),

  // 设置指定入口协议的客户端伪装身份
  async setClientDisguise(protocol: ClientDisguiseProtocol, identity: ClientDisguiseIdentity): Promise<void> {
    const saved = await apiJSON<{ protocol: ClientDisguiseProtocol; identity: ClientDisguiseIdentity }>(
      '/settings/client-disguise',
      'PUT',
      { protocol, identity }
    )
    if (saved?.protocol !== protocol || saved.identity !== identity) {
      throw new ApiError('未能确认生效的客户端身份，请重新读取。', 200, undefined, 'INVALID_RESPONSE')
    }
  }
}
