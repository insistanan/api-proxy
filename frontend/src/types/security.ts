// 危险命令 AI 闸门类型（待确认列表 / 会话级白黑名单）。

export interface GateChannelOption {
  poolId?: string
  poolName?: string
  kind: string
  id: string
  name: string
  defaultModel: string
  models: string[]
}

/** 一条等待用户决定的危险命令命中 */
export interface GatePending {
  id: number
  createdAt: string
  conversationId: string
  requestId: string
  apiType: string
  model?: string
  rule: string
  command: string
  commandHash?: string
  toolName?: string
  executionContext?: string
  /** code_block / tool */
  source: string
  /** AI 裁决：allow（已放行待否决）/ block（等待放行） */
  aiVerdict: 'allow' | 'block'
  aiReason?: string
  expiresAt: string
  status: string
}

/** 同一会话内，完整命令和执行上下文相同时生效的人工决定 */
export interface GateDecision {
  id: number
  conversationId: string
  decision: 'allow' | 'block'
  rule?: string
  commandSnippet?: string
  commandHash?: string
  createdAt: string
}

export interface GatePendingResponse {
  enabled?: boolean
  pending: GatePending[]
}

export interface GateDecisionResponse {
  decisions: GateDecision[]
}
