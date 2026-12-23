import { reactive } from 'vue'
import { MarkerType, type Edge, type Node } from '@xyflow/vue'
import type {
  AgentFlowEdge,
  AgentFlowEdgeKind,
  AgentFlowInput,
  AgentFlowNode,
  AgentFlowNodeKind,
  AgentModelOption,
  AgentRun,
  AgentRunStatus,
  InstalledAgent
} from '@/types/agent-flow'

export function modelThinkingLevelOptions(model?: AgentModelOption, agent?: InstalledAgent) {
  return [...new Set([...(model?.thinkingLevels ?? agent?.thinkingLevels ?? []), 'default'])].map(value => ({
    title: value === 'default' ? '客户端默认' : value,
    value
  }))
}

export function agentAvailability(agent: InstalledAgent) {
  if (!agent.installed) return agent.versionError || '未安装或命令不在 PATH 中'
  if (agent.managed) return '可调度'
  return agent.skillError || agent.versionError || '请查看检测详情'
}

export const DEFAULT_THINKING_LEVEL = 'default'

// 在替换本地草稿或切换到运行监控前，先确认响应确实包含画布。
export function hasFlowGraph(graph: AgentFlowInput | undefined): graph is AgentFlowInput {
  return (
    !!graph?.name &&
    Array.isArray(graph.nodes) &&
    graph.nodes.length > 0 &&
    graph.nodes.every(node => node?.id && Object.prototype.hasOwnProperty.call(NODE_DEFAULT_SIZE, node.kind)) &&
    Array.isArray(graph.edges) &&
    graph.edges.every(edge => edge?.source && edge.target)
  )
}

export function matchesManagedRun(run: AgentRun, id: string) {
  const steps = run?.execution?.steps
  return (
    run?.id === id &&
    Number.isSafeInteger(run.updatedAt) &&
    run.updatedAt > 0 &&
    !!runStatusMeta(run.status) &&
    hasFlowGraph(run.graph) &&
    Array.isArray(steps) &&
    steps.length > 0 &&
    steps.every(step => step?.nodeId && runStatusMeta(step.status))
  )
}

export type FlowCardData = {
  kind: AgentFlowNodeKind
  title: string
  content: string
  agentId: string
  model: string
  thinkingLevel: string
  workspacePath: string
  images: string[]
  paths: string[]
  retryLimit: number
  retrySeconds: number
}

export type FlowCanvasNode = Node<FlowCardData, AgentFlowNodeKind>

export const NODE_DEFAULT_SIZE: Record<AgentFlowNodeKind, { width: number; height: number }> = {
  workspace: { width: 260, height: 140 },
  agent: { width: 288, height: 220 },
  task: { width: 340, height: 278 }
}

export function createRequestId(): string {
  return Array.from(crypto.getRandomValues(new Uint8Array(16)), n => n.toString(16).padStart(2, '0')).join('')
}

export function createNodeId(prefix: AgentFlowNodeKind): string {
  const bytes = new Uint32Array(2)
  crypto.getRandomValues(bytes)
  const suffix = Array.from(bytes, n => n.toString(16)).join('')
  return `${prefix}-${suffix}`
}

export function toCanvasNode(node: AgentFlowNode): FlowCanvasNode {
  const fallback = NODE_DEFAULT_SIZE[node.kind]
  return {
    id: node.id,
    type: node.kind,
    position: { x: node.x, y: node.y },
    width: node.width ?? fallback.width,
    height: Math.max(node.height ?? 0, fallback.height),
    data: reactive<FlowCardData>({
      kind: node.kind,
      title: node.title ?? '',
      content: node.content ?? '',
      agentId: node.agentId ?? '',
      model: node.model ?? '',
      thinkingLevel: node.thinkingLevel || (node.kind === 'agent' ? DEFAULT_THINKING_LEVEL : ''),
      workspacePath: node.workspacePath ?? '',
      images: [...(node.images ?? [])],
      paths: [...(node.paths ?? [])],
      retryLimit: node.retryLimit ?? 0,
      retrySeconds: node.retrySeconds || 30
    })
  }
}

export function createEmptyNode(kind: AgentFlowNodeKind, x: number, y: number, defaultAgentId = ''): FlowCanvasNode {
  const titleMap: Record<AgentFlowNodeKind, string> = {
    workspace: '工作区',
    agent: '智能体',
    task: '任务'
  }
  return toCanvasNode({
    id: createNodeId(kind),
    kind,
    x,
    y,
    title: titleMap[kind],
    content: '',
    agentId: kind === 'agent' ? defaultAgentId : '',
    model: '',
    thinkingLevel: kind === 'agent' ? DEFAULT_THINKING_LEVEL : '',
    workspacePath: ''
  })
}

export function inferEdgeKind(
  sourceKind: AgentFlowNodeKind | undefined,
  targetKind: AgentFlowNodeKind | undefined
): AgentFlowEdgeKind | null {
  if (!sourceKind || !targetKind) return null
  // 同一「结合」内的逐个绑定：工作区 -> 智能体、智能体 -> 任务、工作区 -> 任务
  if (sourceKind === 'workspace' && (targetKind === 'agent' || targetKind === 'task')) return 'bind'
  if (sourceKind === 'agent' && targetKind === 'task') return 'bind'
  // 结合之间的上下游流转：任务 -> 任务 或 任务 -> 下游智能体
  if (sourceKind === 'task' && (targetKind === 'task' || targetKind === 'agent')) return 'flow'
  return null
}

export function toCanvasEdge(edge: AgentFlowEdge): Edge<{ kind: AgentFlowEdgeKind }> {
  const kind: AgentFlowEdgeKind = edge.kind === 'flow' ? 'flow' : 'bind'
  const isFlow = kind === 'flow'
  return {
    id: edge.id || `${edge.source}:${edge.target}`,
    source: edge.source,
    target: edge.target,
    data: { kind },
    label: isFlow ? '产出 → 输入' : '结合',
    animated: isFlow,
    style: isFlow
      ? { stroke: 'var(--primary)', strokeWidth: 2 }
      : { stroke: 'var(--muted-foreground)', strokeWidth: 1.75, strokeDasharray: '5 3' },
    markerEnd: {
      type: MarkerType.ArrowClosed,
      color: isFlow ? 'var(--primary)' : 'var(--muted-foreground)',
      width: 16,
      height: 16
    },
    interactionWidth: 24
  }
}

export function toFlowInput(name: string, description: string, nodes: FlowCanvasNode[], edges: Edge[]): AgentFlowInput {
  return {
    name,
    description,
    nodes: nodes.map(node => ({
      id: node.id,
      kind: node.data.kind,
      x: Math.round(node.position.x),
      y: Math.round(node.position.y),
      width: node.width ? Math.round(Number(node.width)) : undefined,
      height: node.height ? Math.round(Number(node.height)) : undefined,
      title: node.data.title,
      content: node.data.content,
      agentId: node.data.agentId || undefined,
      model: node.data.model || undefined,
      thinkingLevel: node.data.thinkingLevel || (node.data.kind === 'agent' ? DEFAULT_THINKING_LEVEL : undefined),
      workspacePath: node.data.workspacePath || undefined,
      images: node.data.images.length ? [...node.data.images] : undefined,
      paths: node.data.paths.length ? [...node.data.paths] : undefined,
      retryLimit: node.data.retryLimit || undefined,
      retrySeconds: node.data.retryLimit ? node.data.retrySeconds : undefined
    })),
    edges: edges.map(edge => ({
      id: edge.id,
      source: edge.source,
      target: edge.target,
      kind: edge.data?.kind === 'flow' ? 'flow' : 'bind'
    }))
  }
}

export function runStatusMeta(status: AgentRunStatus): { label: string; color: string; icon: string } {
  switch (status) {
    case 'dispatching':
      return { label: '派发中', color: 'primary', icon: 'mdi-send' }
    case 'pending':
      return { label: '待执行', color: 'secondary', icon: 'mdi-clock-outline' }
    case 'pausing':
      return { label: '暂停中', color: 'warning', icon: 'mdi-pause-circle' }
    case 'stopping':
      return { label: '停止中', color: 'warning', icon: 'mdi-stop-circle' }
    case 'paused':
      return { label: '已暂停', color: 'secondary', icon: 'mdi-pause-circle' }
    case 'interrupted':
      return { label: '待继续', color: 'warning', icon: 'mdi-play-circle' }
    case 'unknown':
      return { label: '待确认', color: 'warning', icon: 'mdi-help-circle' }
    case 'blocked':
      return { label: '上游阻断', color: 'error', icon: 'mdi-alert-circle' }
    case 'retrying':
      return { label: '等待自动继续', color: 'warning', icon: 'mdi-clock-outline' }
    case 'running':
      return { label: '运行中', color: 'primary', icon: 'mdi-play-circle' }
    case 'waiting_decision':
      return { label: '等待决策', color: 'warning', icon: 'mdi-help-circle' }
    case 'completed':
      return { label: '已完成', color: 'success', icon: 'mdi-check-circle' }
    case 'failed':
      return { label: '执行失败', color: 'error', icon: 'mdi-alert-circle' }
    case 'cancelled':
      return { label: '已取消', color: 'secondary', icon: 'mdi-stop-circle' }
  }
}
