import { apiDownload, apiJSON, apiReadResponse, apiRequest, apiStreamRequest } from '@/shared/services/http'
import { readSSEStream } from '@/shared/utils/sse'
import type {
  AgentCatalogStreamMessage,
  AgentAppendInput,
  AgentControl,
  AgentControlReceipt,
  AgentFlow,
  AgentFlowInput,
  AgentRelayPolicy,
  AgentRunDetail,
  AgentRunStreamMessage,
  InstalledAgent
} from '@/types/agent-flow'

const BASE = '/agent-flows'

export const agentFlowApi = {
  relayPolicy: (signal: AbortSignal) => apiRequest<AgentRelayPolicy>(`${BASE}/relay-policy`, { signal }),

  setRelayPolicy: (previous: AgentRelayPolicy, field: keyof AgentRelayPolicy, enabled: boolean, signal: AbortSignal) =>
    apiJSON<AgentRelayPolicy>(`${BASE}/relay-policy`, 'PUT', { previous, field, enabled }, { signal }),

  listAgents: (force = false, signal?: AbortSignal) =>
    apiRequest<InstalledAgent[]>(`${BASE}/agents${force ? '?force=1' : ''}`, { signal }),

  listFlows: (signal?: AbortSignal) => apiRequest<AgentFlow[]>(`${BASE}/flows`, { signal }),

  createFlow: (input: AgentFlowInput, requestId: string) =>
    apiJSON<AgentFlow>(`${BASE}/flows`, 'POST', { ...input, requestId }),

  updateFlow: (flow: AgentFlow) => apiJSON<AgentFlow>(`${BASE}/flows/${encodeURIComponent(flow.id)}`, 'PUT', flow),

  deleteFlow: (id: string, updatedAt: number) =>
    apiRequest<null>(`${BASE}/flows/${encodeURIComponent(id)}?updatedAt=${encodeURIComponent(updatedAt)}`, {
      method: 'DELETE'
    }),

  launch: (id: string, flowId: string, graph: AgentFlowInput) =>
    apiJSON<AgentRunDetail>(`${BASE}/runs`, 'POST', { id, flowId, graph }),

  control: (runId: string, cmd: AgentControl, signal?: AbortSignal) =>
    apiJSON<AgentControlReceipt>(`${BASE}/runs/${encodeURIComponent(runId)}/control`, 'POST', cmd, { signal }),

  appendTasks: (runId: string, input: AgentAppendInput, signal?: AbortSignal) =>
    apiJSON<AgentControlReceipt>(`${BASE}/runs/${encodeURIComponent(runId)}/tasks`, 'POST', input, { signal }),

  uploadImage: (file: File, signal: AbortSignal) =>
    apiRequest<{ id: string }>(`${BASE}/images`, {
      method: 'POST',
      body: file,
      signal,
      headers: { 'Content-Type': 'application/octet-stream' }
    }),

  image: (id: string, signal: AbortSignal) =>
    apiReadResponse(`${BASE}/images/${encodeURIComponent(id)}`, response => response.blob(), { signal }),

  exportTemplate: (graph: AgentFlowInput, format: 'code' | 'json' | 'zip') =>
    apiDownload(`${BASE}/templates/export?format=${format}`, graph),

  importTemplate: (source: Blob, confirm: boolean) =>
    apiRequest<AgentFlowInput>(`${BASE}/templates/import?confirm=${confirm ? '1' : '0'}`, {
      method: 'POST',
      body: source,
      headers: { 'Content-Type': 'application/octet-stream' }
    }),

  getRun: (runId: string, signal?: AbortSignal) =>
    apiRequest<AgentRunDetail>(`${BASE}/runs/${encodeURIComponent(runId)}`, { signal }),

  deleteRun: (runId: string, force = false) =>
    apiRequest<null>(`${BASE}/runs/${encodeURIComponent(runId)}${force ? '?force=true' : ''}`, { method: 'DELETE' }),

  async streamCatalog(onMessage: (message: AgentCatalogStreamMessage) => void, signal: AbortSignal): Promise<void> {
    const response = await apiStreamRequest(`${BASE}/stream`, { signal })
    await readSSEStream<AgentCatalogStreamMessage>(response, onMessage, { signal })
  },

  async streamRun(
    runId: string,
    onMessage: (message: AgentRunStreamMessage) => void,
    signal: AbortSignal
  ): Promise<void> {
    const response = await apiStreamRequest(`${BASE}/runs/${encodeURIComponent(runId)}/stream`, { signal })
    await readSSEStream<AgentRunStreamMessage>(response, onMessage, { signal })
  }
}
