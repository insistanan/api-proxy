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

export type AgentAction = 'pause' | 'stop' | 'resume' | 'check' | 'message'
export type AgentRunSource = 'skill' | 'web'

export interface AgentRelayPolicy {
  naturalRelay: boolean
  autoResume: boolean
  shareImages: boolean
  shareHistory: boolean
}

export interface AgentStep {
  nodeId: string
  session: string
  turn?: string
  messageId?: string
  needs?: string[]
  takeover?: string
  requestedModel?: string
  requestedLevel?: string
  input?: string
  inputImages?: string[]
  queuedMessage?: boolean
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
  phase?: 'reserved' | 'preparing' | 'sending' | 'queued' | 'delivered' | 'ended' | 'unsent' | 'unknown'
  actions: AgentAction[]
  modelCheck?: boolean
  inFlight?: boolean
  decisionId?: string
  controlRevision: number
}

export interface AgentExecutionTask {
  id: string
  session: string
  input: string
  model?: string
  thinkingLevel?: string
  needs?: string[]
  paths?: string[]
  images?: string[]
  retryLimit?: number
  retrySeconds?: number
}

export interface AgentSessionSpec {
  id: string
  kind: 'current' | 'new'
  agent?: string
  client: string
  workspace: string
  model: string
  thinkingLevel: string
}

export interface AgentSession extends Pick<AgentSessionSpec, 'id' | 'kind' | 'client' | 'workspace'> {
  scope: string
  nativeId?: string
  model?: string
  thinkingLevel?: string
  observedModel?: string
  observedThinkingLevel?: string
  messageId?: string
  endIdle?: string
  turn?: string
  takeover?: string
}

export interface AgentExecutionPlan {
  version: number
  title: string
  origin?: string
  sessions: AgentSessionSpec[]
  tasks: AgentExecutionTask[]
}

export interface AgentExecution {
  plan: AgentExecutionPlan
  confirmedDigest: string
  planRevision?: number
  sessions: AgentSession[]
  steps: AgentStep[]
  control?: 'pause' | 'stop' | 'hold' | ''
  controlRevision: number
  actions: AgentAction[]
}

export interface AgentControl {
  commandId: string
  controlRevision: number
  action: AgentAction
  nodeId?: string
  taskRevision?: number
  turn?: string
  decisionId?: string
  model?: string
  thinkingLevel?: string
  input?: string
  images?: string[]
}

export interface AgentAppendInput {
  id: string
  planRevision: number
  sessions?: AgentSessionSpec[]
  tasks: AgentExecutionTask[]
  dependencies?: { task: string; needs: string[] }[]
}

export interface AgentControlReceipt {
  commandId: string
  runId: string
  acceptedAt: number
}

export type AgentEventType =
  'session_ready' | 'delta_text' | 'tool_call' | 'decision_needed' | 'completed' | 'failed' | 'cancelled'

export interface AgentModelOption {
  id: string
  name?: string
  thinkingLevels?: string[] | null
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

export interface AgentRunSummary {
  id: string
  title: string
  source: AgentRunSource
  status: AgentRunStatus
  revision: number
  updatedAt: number
  completedAt?: number
  taskCount: number
  doneCount: number
}

export interface AgentRun extends Omit<AgentRunSummary, 'taskCount' | 'doneCount'> {
  taskCount?: number
  doneCount?: number
  flowId?: string
  client: string
  model?: string
  thinkingLevel: string
  workspace?: string
  prompt?: string
  sessionId?: string
  summary?: string
  graph?: AgentFlowInput
  execution?: AgentExecution
  eventCount: number
  createdAt: number
}

export interface AgentRunDetail {
  run: AgentRun
  events: AgentRunEvent[]
}

export interface AgentRunDelta extends Pick<
  AgentExecution,
  'steps' | 'sessions' | 'control' | 'controlRevision' | 'actions'
> {
  kind: 'delta'
  plan?: AgentExecutionPlan
  planRevision?: number
  confirmedDigest?: string
  taskCount?: number
  runId: string
  baseRevision: number
  revision: number
  status: AgentRunStatus
  updatedAt: number
  completedAt?: number
  sessionId?: string
  model?: string
  thinkingLevel: string
  summary?: string
  doneCount: number
  eventCount: number
  events: AgentRunEvent[]
}

export type AgentCatalogStreamMessage =
  | { kind: 'catalog_snapshot'; runs: AgentRunSummary[] }
  | { kind: 'run_upsert'; run: AgentRunSummary }
  | { kind: 'run_deleted'; runId: string }

export type AgentRunStreamMessage =
  { kind: 'run_deleted'; runId: string } | ({ kind: 'snapshot' } & AgentRunDetail) | AgentRunDelta
