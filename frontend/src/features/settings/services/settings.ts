// 网关设置 API：复用统一 HTTP 基础层，保留端点与返回契约。
import { apiRequest, apiStreamRequest } from '@/shared/services/http'
import type {
  ApiTab,
  AppSettings,
  ClientDisguiseIdentity,
  ClientDisguiseProtocol,
  ClientDisguiseStatus,
  ExtensionsGitStatus,
  ExtensionsGitSyncResponse,
  ModelSuggestion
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
  async getSettings(): Promise<AppSettings> {
    return apiRequest('/settings')
  },

  async updateSettings(settings: Partial<AppSettings>): Promise<AppSettings> {
    return apiRequest('/settings', {
      method: 'PUT',
      body: JSON.stringify(settings)
    })
  },

  async getModelSuggestions(signal?: AbortSignal): Promise<ModelSuggestion[]> {
    return readModelSuggestions(await apiRequest<ModelSuggestion[]>('/settings/model-suggestions', { signal }))
  },

  async saveModelSuggestions(entries: ModelSuggestion[]): Promise<ModelSuggestion[]> {
    const saved = await apiRequest<ModelSuggestion[]>('/settings/model-suggestions', { method: 'PUT', body: JSON.stringify(entries) })
    return readModelSuggestions(saved)
  },

  // 获取 Fuzzy 模式状态
  async getFuzzyMode(): Promise<{ fuzzyModeEnabled: boolean; fuzzyModeByProtocol: Record<ApiTab, boolean> }> {
    return apiRequest('/settings/fuzzy-mode')
  },

  // 设置 Fuzzy 模式状态
  async setFuzzyMode(protocol: ApiTab, enabled: boolean): Promise<void> {
    await apiRequest('/settings/fuzzy-mode', {
      method: 'PUT',
      body: JSON.stringify({ protocol, enabled })
    })
  },

  // 获取各入口协议的熔断机制开关状态
  async getCircuitBreaker(): Promise<{ circuitBreakerEnabled: boolean; circuitBreakerByProtocol: Record<ApiTab, boolean> }> {
    return apiRequest('/settings/circuit-breaker')
  },

  // 设置指定入口协议的熔断机制开关
  async setCircuitBreaker(protocol: ApiTab, enabled: boolean): Promise<void> {
    await apiRequest('/settings/circuit-breaker', {
      method: 'PUT',
      body: JSON.stringify({ protocol, enabled })
    })
  },

  // 获取各入口协议的客户端伪装状态
  async getClientDisguise(): Promise<ClientDisguiseStatus> {
    return apiRequest('/settings/client-disguise')
  },

  async refreshClientDisguise(): Promise<{ queued: boolean }> {
    return apiRequest('/settings/client-disguise/sync', { method: 'POST' })
  },

  // 设置指定入口协议的客户端伪装身份
  async setClientDisguise(protocol: ClientDisguiseProtocol, identity: ClientDisguiseIdentity): Promise<void> {
    await apiRequest('/settings/client-disguise', {
      method: 'PUT',
      body: JSON.stringify({ protocol, identity })
    })
  },

  // 获取项目 Skills 目录 Git 状态
  async getExtensionsGitStatus(): Promise<ExtensionsGitStatus> {
    return apiRequest('/extensions/git/status')
  },

  async initExtensionsGit(repoUrl?: string): Promise<ExtensionsGitSyncResponse> {
    return apiRequest('/extensions/git/init', {
      method: 'POST',
      body: JSON.stringify({ repoUrl: repoUrl ?? '' })
    })
  },

  async cloneExtensionsGit(repoUrl?: string): Promise<ExtensionsGitSyncResponse> {
    return apiRequest('/extensions/git/clone', {
      method: 'POST',
      body: JSON.stringify({ repoUrl: repoUrl ?? '' })
    })
  },

  async pullExtensionsGit(): Promise<ExtensionsGitSyncResponse> {
    return apiRequest('/extensions/git/pull', { method: 'POST' })
  },

  async pushExtensionsGit(message: string, exportRevision: string): Promise<ExtensionsGitSyncResponse> {
    return apiRequest('/extensions/git/push', {
      method: 'POST',
      body: JSON.stringify({ message, exportRevision })
    })
  }
}
