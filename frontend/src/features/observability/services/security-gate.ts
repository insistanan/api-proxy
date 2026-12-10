// 命令审核 API：待确认通知、审核决定与可用渠道。
import { apiRequest, apiEndpoint, apiJSONEndpoint } from '@/shared/services/http'
import type { GateChannelOption, GateDecision, GateDecisionResponse, GatePending, GatePendingResponse } from '@/types'

export const securityGateApi = {
  getGateChannels: apiEndpoint<{ channels: GateChannelOption[] }>('/security/gate/channels'),
  // 危险命令 AI 闸门：待确认列表 / 用户决定 / 会话级白黑名单
  async getGatePending(signal?: AbortSignal): Promise<GatePendingResponse> {
    return apiRequest('/security/gate/pending', { signal })
  },

  async decideGatePending(
    id: number,
    decision: 'allow' | 'block',
    signal?: AbortSignal
  ): Promise<{ pending: GatePending }> {
    return apiRequest(`/security/gate/pending/${id}/decision`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ decision }),
      signal
    })
  },

  listGateDecisions: apiEndpoint<GateDecisionResponse>('/security/gate/decisions'),

  addGateDecision: apiJSONEndpoint<{ conversationId: string; decision: 'allow' | 'block'; commandHash: string; rule?: string; command?: string; }, { decision: GateDecision; }>('/security/gate/decisions', 'POST'),

  async removeGateDecisions(
    conversationId: string,
    commandHash: string
  ): Promise<{ removed: number }> {
    return apiRequest(
      `/security/gate/decisions/${encodeURIComponent(conversationId)}?commandHash=${encodeURIComponent(commandHash)}`,
      { method: 'DELETE' }
    )
  },

}
