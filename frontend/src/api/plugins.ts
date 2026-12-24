// 智能体插件管理 API：复用统一 HTTP 基础层。
import { apiJSON, apiRequest } from '@/shared/services/http'
import type { PluginAgent, PluginListing, PluginRuntime, PluginTask, PluginVersions } from '@/types/agent-plugins'

export const pluginsApi = {
  list: (
    agent: PluginAgent,
    profile: string,
    discover: boolean,
    signal: AbortSignal,
    runtime = false,
    query = '',
    offset = 0
  ) =>
    apiRequest<PluginListing>(
      `/plugins?${new URLSearchParams({ agent, profile, discover: String(discover), runtime: String(runtime), q: query, offset: String(offset) })}`,
      { signal }
    ),
  action: (
    payload: {
      agent: PluginAgent
      profile: string
      operation: string
      id: string
      revision: string
      enabled: boolean
      runtime?: boolean
      version?: string
    },
    signal: AbortSignal
  ) => apiJSON<PluginTask>('/plugins/actions', 'POST', payload, { signal }),
  connect: (address: string, token: string, signal: AbortSignal) =>
    apiJSON<PluginRuntime>('/plugins/runtime/connect', 'POST', { address, token }, { signal }),
  disconnect: (id: string, signal: AbortSignal) =>
    apiRequest(`/plugins/runtime?${new URLSearchParams({ id })}`, { method: 'DELETE', signal }),
  versions: (name: string, id: string, signal: AbortSignal) =>
    apiRequest<PluginVersions>(`/plugins/runtime/versions?${new URLSearchParams({ name, id })}`, { signal }),
  market: (
    payload: { agent: PluginAgent; profile: string; operation: string; source: string; revision: string },
    signal: AbortSignal
  ) => apiJSON<PluginTask>('/plugins/markets', 'POST', payload, { signal }),
  tasks: (agent: PluginAgent, signal: AbortSignal) =>
    apiRequest<{ tasks: PluginTask[] }>(`/plugins/tasks?agent=${agent}`, { signal }),
  cancel: (id: string, signal: AbortSignal) =>
    apiRequest<{ message: string }>(`/plugins/tasks/${encodeURIComponent(id)}`, { method: 'DELETE', signal })
}
