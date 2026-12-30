// 智能体配置 API：复用统一 HTTP 基础层，保留端点与返回契约。
import { apiRequest, apiEndpoint, apiJSON, apiJSONEndpoint } from '@/shared/services/http'
import type {
  AgentPromptAgent,
  AntigravitySettings,
  AgentPromptFile,
  ApiTab,
  ClaudeCodeSettings,
  CodexSettings,
  DSHSettings,
  ModelsResponse,
  OpenCodeConfig,
  PiAgentDiscoverResult,
  PiAgentModelSettings,
  PiAgentModelSettingsResponse,
  PiAgentProbeResult,
  PiAgentProvidersResponse,
  PiAgentStatus,
  PiRoamProvidersResponse,
  PiRoamStatus,
  PiRoamValidateResult,
  SaveClaudeCodeSettings,
  SaveCodexModelCatalog,
  SaveCodexSettings,
  SaveDSHSettings,
  SaveOpenCodeProvider,
  ToolVersionInfo
} from '@/types'

export const clientConfigApi = {
  getAntigravitySettings: apiEndpoint<AntigravitySettings>('/settings/antigravity'),

  saveAntigravitySettings: apiJSONEndpoint<
    Pick<AntigravitySettings, 'revision' | 'settings'>,
    { success: boolean; path: string }
  >('/settings/antigravity', 'PUT'),
  // ============== OpenCode 配置 API ==============
  getOpenCodeConfig: apiEndpoint<OpenCodeConfig>('/settings/opencode'),

  saveOpenCodeConfig: apiJSONEndpoint<
    { providers: SaveOpenCodeProvider[]; revision: string },
    { success: boolean; path: string; revision: string }
  >('/settings/opencode', 'PUT'),

  // ============== Claude Code 配置 API ==============
  getClaudeCodeSettings: apiEndpoint<ClaudeCodeSettings>('/settings/claude-code'),

  saveClaudeCodeSettings: apiJSONEndpoint<SaveClaudeCodeSettings, { success: boolean; path: string }>(
    '/settings/claude-code',
    'PUT'
  ),

  // ============== GPT / Codex 配置 API ==============
  getCodexSettings: apiEndpoint<CodexSettings>('/settings/codex'),

  saveCodexSettings: apiJSONEndpoint<SaveCodexSettings, { success: boolean; configPath: string; authPath: string }>(
    '/settings/codex',
    'PUT'
  ),

  saveCodexModelCatalog: apiJSONEndpoint<
    SaveCodexModelCatalog,
    { success: boolean; modelsPath: string; configPath: string }
  >('/settings/codex/model-catalog', 'PUT'),

  // ============== 本代理模型列表（客户端配置页用） ==============

  /**
   * 获取本代理自身暴露的模型列表，由服务端按入口协议筛选，走管理 API 鉴权。
   * 返回条目的 owned_by 形如 "pool:messages" / "pool:messages,responses"，
   * 标识分组入口（包括 free）所属的协议，不额外提供固定家族别名。
   */
  async getProxyModels(type?: ApiTab): Promise<ModelsResponse> {
    return apiRequest(`/proxy-models${type ? `?type=${encodeURIComponent(type)}` : ''}`)
  },

  // ============== CLI 工具版本检测（客户端配置页用） ==============

  /**
   * 查询指定 CLI 工具的当前版本、官方最新版本与安装命令。
   * force=true 绕过后端 1 小时缓存。
   */
  async getToolVersion(tool: string, force = false): Promise<ToolVersionInfo> {
    const query = force ? '?force=true' : ''
    return apiRequest(`/tools/${encodeURIComponent(tool)}/version${query}`)
  },

  // ============== DSH 配置 API ==============
  getDSHSettings: apiEndpoint<DSHSettings>('/settings/dsh'),

  saveDSHSettings: apiJSONEndpoint<SaveDSHSettings, { success: boolean; path: string; credentialsPath: string }>(
    '/settings/dsh',
    'PUT'
  ),

  // ============== 智能体全局提示词 API（客户端配置页"全局提示词"卡片） ==============

  /** 读取指定智能体的全局提示词文件（文件不存在返回 exists=false，不算错误） */
  async getAgentPrompt(agent: AgentPromptAgent, signal?: AbortSignal): Promise<AgentPromptFile> {
    return apiRequest(`/settings/agent-prompt/${encodeURIComponent(agent)}`, { signal })
  },

  /** 整体替换指定智能体的全局提示词文件；后端会先备份原文件再原子写入 */
  async saveAgentPrompt(
    agent: AgentPromptAgent,
    content: string,
    revision: string
  ): Promise<{ success: boolean; path: string; sizeBytes: number }> {
    return apiJSON(`/settings/agent-prompt/${encodeURIComponent(agent)}`, 'PUT', { content, revision })
  },

  // ============== pi-agent 配置管理 API ==============
  getPiAgentStatus: apiEndpoint<PiAgentStatus>('/settings/pi-agent'),

  getPiAgentProviders: apiEndpoint<PiAgentProvidersResponse>('/settings/pi-agent/providers'),

  createPiAgentProvider: apiJSONEndpoint<Record<string, unknown>, { success: boolean; revision: string }>(
    '/settings/pi-agent/providers',
    'POST'
  ),

  async updatePiAgentProvider(
    id: string,
    payload: Record<string, unknown>
  ): Promise<{ success: boolean; revision: string }> {
    return apiJSON(`/settings/pi-agent/providers/${encodeURIComponent(id)}`, 'PUT', payload)
  },

  async deletePiAgentProvider(id: string, revision: string): Promise<{ success: boolean; revision: string }> {
    return apiJSON(`/settings/pi-agent/providers/${encodeURIComponent(id)}`, 'DELETE', { revision })
  },

  async testPiAgentProvider(
    id: string,
    payload: { baseUrl?: string; apiKey?: string; api?: string }
  ): Promise<PiAgentProbeResult> {
    return apiJSON(`/settings/pi-agent/providers/${encodeURIComponent(id)}/test`, 'POST', payload)
  },

  async discoverPiAgentModels(
    id: string,
    payload: { baseUrl?: string; apiKey?: string; api?: string }
  ): Promise<PiAgentDiscoverResult> {
    return apiJSON(`/settings/pi-agent/providers/${encodeURIComponent(id)}/discover-models`, 'POST', payload)
  },

  getPiAgentModelSettings: apiEndpoint<PiAgentModelSettingsResponse>('/settings/pi-agent/model-settings'),

  updatePiAgentModelSettings: apiJSONEndpoint<
    { revision: string; settings: Partial<PiAgentModelSettings> },
    { success: boolean; revision: string }
  >('/settings/pi-agent/model-settings', 'PATCH'),

  // ============== Pi Roam 配置管理 API ==============
  getPiRoamStatus: apiEndpoint<PiRoamStatus>('/settings/pi-roam'),

  async getPiRoamProviders(instance: string): Promise<PiRoamProvidersResponse> {
    return apiRequest(`/settings/pi-roam/instances/${encodeURIComponent(instance)}/providers`)
  },

  async createPiRoamProvider(
    instance: string,
    payload: Record<string, unknown>
  ): Promise<{ success: boolean; revision: string }> {
    return apiJSON(`/settings/pi-roam/instances/${encodeURIComponent(instance)}/providers`, 'POST', payload)
  },

  async updatePiRoamProvider(
    instance: string,
    id: string,
    payload: Record<string, unknown>
  ): Promise<{ success: boolean; revision: string }> {
    return apiJSON(
      `/settings/pi-roam/instances/${encodeURIComponent(instance)}/providers/${encodeURIComponent(id)}`,
      'PUT',
      payload
    )
  },

  async deletePiRoamProvider(
    instance: string,
    id: string,
    revision: string
  ): Promise<{ success: boolean; revision: string }> {
    return apiJSON(
      `/settings/pi-roam/instances/${encodeURIComponent(instance)}/providers/${encodeURIComponent(id)}`,
      'DELETE',
      { revision }
    )
  },

  async validatePiRoamProvider(
    instance: string,
    payload: { id: string; provider: Record<string, unknown> }
  ): Promise<PiRoamValidateResult> {
    return apiJSON(`/settings/pi-roam/instances/${encodeURIComponent(instance)}/validate`, 'POST', payload)
  },

  async testPiRoamProvider(
    instance: string,
    id: string,
    payload: { baseUrl?: string; apiKey?: string; api?: string }
  ): Promise<PiAgentProbeResult> {
    return apiJSON(
      `/settings/pi-roam/instances/${encodeURIComponent(instance)}/providers/${encodeURIComponent(id)}/test`,
      'POST',
      payload
    )
  },

  async discoverPiRoamModels(
    instance: string,
    id: string,
    payload: { baseUrl?: string; apiKey?: string; api?: string }
  ): Promise<PiAgentDiscoverResult> {
    return apiJSON(
      `/settings/pi-roam/instances/${encodeURIComponent(instance)}/providers/${encodeURIComponent(id)}/discover-models`,
      'POST',
      payload
    )
  }
}
