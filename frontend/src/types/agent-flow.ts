export type AgentFlowNodeKind = 'workspace' | 'agent' | 'task'
export type AgentFlowEdgeKind = 'bind' | 'flow'
export type AgentRunStatus =
  | 'running'
  | 'waiting_decision'
  | 'completed'
  | 'failed'
  | 'cancelled'
  | 'dispatching'
  | 'pending'
  | 'pausing'
  | 'stopping'
  | 'paused'
  | 'interrupted'
  | 'unknown'
  | 'retrying'
  | 'blocked'

export interface AgentStep {
  nodeId: string
  turn?: string
  needs?: string[]
  takeover?: string
  requestedModel?: string
  input?: string
  client: string
  agent: string
  model: string
  thinkingLevel: string
  workspace: string
  sessionId?: string
  status: AgentRunStatus
  reason?: string
  progress?: string
  decision?: AgentDecisionPayload
  delivery?: string
  missingImages?: number
  retries: number
  retryAt?: number
  sent: boolean
  intent?: 'pause' | 'stop'
}

export interface AgentControl {
  action: 'pause' | 'stop' | 'resume' | 'check'
  nodeId?: string
  model?: string
  input?: string
}
export type AgentRunSource = 'skill' | 'web'
export type AgentEventType =
  'session_ready' | 'delta_text' | 'tool_call' | 'decision_needed' | 'completed' | 'failed' | 'cancelled'

export interface AgentModelOption {
  id: string
  name?: string
  thinkingLevels?: string[]
}

export interface InstalledAgent {
  id: string
  displayName: string
  installed: boolean
  managed: boolean
  skillError?: string
  version?: string
  versionError?: string
  configError?: string
  defaultModel?: string
  defaultThinkingLevel: string
  thinkingLevels: string[]
  models: AgentModelOption[]
}

export interface AgentFlowNode {
  id: string
  kind: AgentFlowNodeKind
  x: number
  y: number
  width?: number
  height?: number
  title?: string
  content?: string
  agentId?: string
  model?: string
  thinkingLevel?: string
  workspacePath?: string
  paths?: string[]
  images?: string[]
  retryLimit?: number
  retrySeconds?: number
}

export interface AgentFlowEdge {
  id?: string
  source: string
  target: string
  kind?: AgentFlowEdgeKind
}

export interface AgentFlowInput {
  name: string
  description?: string
  nodes: AgentFlowNode[]
  edges: AgentFlowEdge[]
}

export interface AgentFlow extends AgentFlowInput {
  id: string
  createdAt: number
  updatedAt: number
}

export interface AgentDecisionOption {
  id: string
  label: string
  reason?: string
  recommended?: boolean
}

export interface AgentDecisionPayload {
  question: string
  options?: AgentDecisionOption[]
}

export interface AgentUsageInfo {
  inputTokens?: number
  outputTokens?: number
  durationMs?: number
}

export interface AgentRunEvent {
  id: number
  runId: string
  nodeId?: string
  type: AgentEventType
  channel?: 'text' | 'thinking'
  text?: string
  toolName?: string
  toolTarget?: string
  sessionId?: string
  decision?: AgentDecisionPayload
  usage?: AgentUsageInfo
  createdAt: number
}

export interface AgentRun {
  id: string
  flowId?: string
  title: string
  source: AgentRunSource
  status: AgentRunStatus
  client: string
  model?: string
  thinkingLevel: string
  workspace?: string
  prompt?: string
  sessionId?: string
  summary?: string
  graph: AgentFlowInput
  execution?: { steps: AgentStep[]; control?: 'pause' | 'stop' | 'hold' }
  eventCount: number
  createdAt: number
  updatedAt: number
  completedAt?: number
}

export interface AgentRunDetail {
  run: AgentRun
  events: AgentRunEvent[]
}

export type AgentCatalogStreamMessage =
  | { kind: 'catalog_snapshot'; runs: AgentRun[] }
  | { kind: 'run_upsert'; run: AgentRun }
  | { kind: 'run_deleted'; runId: string }

export type AgentRunStreamMessage =
  | { kind: 'run_deleted'; runId: string }
  | { kind: 'snapshot'; run: AgentRun; events?: AgentRunEvent[] }
  | { kind: 'state'; run: AgentRun }
  | { kind: 'event'; run: AgentRun; event: AgentRunEvent }
