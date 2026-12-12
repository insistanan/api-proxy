// 网关设置 API：复用统一 HTTP 基础层，保留端点与返回契约。
import { apiRequest, apiStreamRequest, apiEndpoint, apiJSON, apiJSONEndpoint } from '@/shared/services/http'
import type {
  AgentPromptApplyAllResult,
  ApiTab,
  AppSettings,
  ClientDisguiseIdentity,
  ClientDisguiseProtocol,
  ClientDisguiseStatus,
  ExtensionsGitStatus,
  ExtensionsGitSyncResponse,
  ModelSuggestion,
  AIChannelOption,
  ScheduleConfig,
  FingerprintScheduleStatus
} from '@/types'

function readModelSuggestions(entries: ModelSuggestion[]): ModelSuggestion[] {
  if (!Array.isArray(entries) || entries.some(entry =>
    !entry || typeof entry.name !== 'string' || !Array.isArray(entry.protocols) ||
    entry.protocols.some(protocol => typeof protocol !== 'string')
  )) {
    throw new Error('服务端未返回有效的模型建议列表')
  }
  return entries
}

export const settingsApi = {
  async exportConfig(): Promise<Blob> {
    const response = await apiStreamRequest('/settings/export', { cache: 'no-store', signal: AbortSignal.timeout(30_000) })
    if (response.headers.get('Content-Type')?.split(';')[0] !== 'application/json') {
      throw new Error('服务器未返回配置文件')
    }
    return response.blob()
  },

  // 获取网关设置
  getSettings: apiEndpoint<AppSettings>('/settings'),

  getAIChannels: apiEndpoint<AIChannelOption[]>('/ai/channels'),

  updateSettings: apiJSONEndpoint<Partial<AppSettings>, AppSettings>('/settings', 'PUT'),

  getSchedules: apiEndpoint<ScheduleConfig>('/settings/schedules'),
  updateSchedules: apiJSONEndpoint<ScheduleConfig, ScheduleConfig>('/settings/schedules', 'PUT'),
  getFingerprintScheduleStatus: apiEndpoint<FingerprintScheduleStatus>('/settings/schedules/fingerprint-status'),

  /** 把一份提示词内容写入全部智能体的全局提示词文件，逐项返回结果 */
  applyPromptToAllAgents: apiJSONEndpoint<{ content: string }, AgentPromptApplyAllResult>('/settings/agent-prompts/apply-all', 'POST'),

  async getModelSuggestions(signal?: AbortSignal): Promise<ModelSuggestion[]> {
    return readModelSuggestions(await apiRequest<ModelSuggestion[]>('/settings/model-suggestions', { signal }))
  },

  async saveModelSuggestions(entries: ModelSuggestion[]): Promise<ModelSuggestion[]> {
    const saved = await apiJSON<ModelSuggestion[]>('/settings/model-suggestions', 'PUT', entries)
    return readModelSuggestions(saved)
  },

  // 获取 Fuzzy 模式状态
  getFuzzyMode: apiEndpoint<{ fuzzyModeEnabled: boolean; fuzzyModeByProtocol: Record<ApiTab, boolean> }>('/settings/fuzzy-mode'),

  // 设置 Fuzzy 模式状态
  async setFuzzyMode(protocol: ApiTab, enabled: boolean): Promise<void> {
    await apiJSON('/settings/fuzzy-mode', 'PUT', { protocol, enabled })
  },

  // 获取各入口协议的熔断机制开关状态
  getCircuitBreaker: apiEndpoint<{ circuitBreakerEnabled: boolean; circuitBreakerByProtocol: Record<ApiTab, boolean> }>('/settings/circuit-breaker'),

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
  },

  // 获取项目 Skills 目录 Git 状态
  getExtensionsGitStatus: apiEndpoint<ExtensionsGitStatus>('/extensions/git/status'),

  async initExtensionsGit(repoUrl?: string): Promise<ExtensionsGitSyncResponse> {
    return apiJSON('/extensions/git/init', 'POST', { repoUrl: repoUrl ?? '' })
  },

  async cloneExtensionsGit(repoUrl?: string): Promise<ExtensionsGitSyncResponse> {
    return apiJSON('/extensions/git/clone', 'POST', { repoUrl: repoUrl ?? '' })
  },

  pullExtensionsGit: apiEndpoint<ExtensionsGitSyncResponse>('/extensions/git/pull', 'POST'),

  async pushExtensionsGit(message: string, exportRevision: string): Promise<ExtensionsGitSyncResponse> {
    return apiJSON('/extensions/git/push', 'POST', { message, exportRevision })
  }
}
