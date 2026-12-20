import { runStatusMeta } from '@/features/agentflow/utils/graph'
import type { AgentExecutionTask, AgentFlowNode, AgentRunStatus, AgentStep } from '@/types/agent-flow'

export function statusTone(status: AgentRunStatus) {
  const { color } = runStatusMeta(status)
  if (color === 'secondary') return 'var(--outline)'
  return color === 'error' ? 'var(--destructive)' : `var(--${color})`
}

export interface MonitorTask {
  step: AgentStep
  number: string
  group: string
  node: Pick<AgentFlowNode, 'content' | 'paths' | 'images'>
  title: string
}

export interface RelaySource {
  task: MonitorTask
  adjacent: boolean
  label: string
}

export function executionGroups(steps: AgentStep[], nodes: AgentFlowNode[], specs: AgentExecutionTask[]) {
  const titles = new Map(nodes.map(node => [node.id, node.title]))
  const tasks = new Map<string, MonitorTask>()
  const groups = new Map<string, MonitorTask[]>()
  for (const [index, step] of steps.entries()) {
    const group = step.session
    const spec = specs[index]
    if (spec?.id !== step.nodeId || spec.session !== group) throw new Error('任务与会话不匹配，请重新读取运行。')
    const node = { content: spec.input, paths: spec.paths, images: spec.images }
    const number = String(index + 1).padStart(2, '0')
    const task = { step, number, group, node, title: titles.get(step.nodeId) || `任务 ${number}` }
    tasks.set(step.nodeId, task)
    const list = groups.get(group) ?? []
    list.push(task)
    groups.set(group, list)
  }
  return Array.from(groups, ([key, list]) => {
    const { agent, client, workspace } = list[0].step
    return {
      key,
      client,
      workspace,
      title: titles.get(agent) || (key === 'origin' ? '发起会话' : `会话 ${key}`),
      done: list.filter(task => task.step.status === 'completed').length,
      tasks: list.map((task, i) => {
        // 同一会话的串行复用不等于产出接力，连线只来自计划中的真实依赖。
        const sources = (task.step.needs ?? []).map(id => {
          const source = tasks.get(id)
          if (!source) throw new Error(`未找到上游任务：${id}`)
          return { task: source, adjacent: source === list[i - 1], label: relayLabel(source.step, task.step) }
        })
        return { task, sources }
      })
    }
  })
}

function relayLabel(source: AgentStep, target: AgentStep) {
  if (target.sent) return '已接力'
  if (target.status === 'cancelled') return '已取消'
  if (target.status === 'blocked' || ['failed', 'cancelled', 'blocked'].includes(source.status)) return '已阻断'
  if (target.status === 'unknown') return '待核对'
  if (source.status !== 'completed') return source.delivery ? '等待确认' : '等待交付'
  return target.status === 'dispatching' ? '接力中' : '待接力'
}
