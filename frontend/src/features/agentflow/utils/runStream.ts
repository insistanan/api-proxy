import { runStatusMeta } from '@/features/agentflow/utils/graph'
import type { AgentRun, AgentRunDelta, AgentRunDetail, AgentRunSummary } from '@/types/agent-flow'

export function runSummary(run: AgentRun): AgentRunSummary {
  const { id, title, source, status, revision, updatedAt, completedAt } = run
  return {
    id,
    title,
    source,
    status,
    revision,
    updatedAt,
    ...(completedAt ? { completedAt } : {}),
    taskCount: run.taskCount ?? 0,
    doneCount: run.doneCount ?? 0
  }
}

function positive(value: number) {
  return Number.isSafeInteger(value) && value > 0
}

function validateRun(run: AgentRun) {
  if (!positive(run.revision) || !positive(run.updatedAt) || !runStatusMeta(run.status)) {
    throw new Error('运行状态或修订无效，正在重新同步…')
  }
  const e = run.execution
  if (!e && !run.taskCount) return
  if (
    !e ||
    !positive(e.controlRevision) ||
    !Array.isArray(e.actions) ||
    e.plan?.version !== 1 ||
    !Array.isArray(e.sessions) ||
    !Array.isArray(e.steps) ||
    !e.steps.length ||
    e.steps.length !== run.taskCount ||
    e.plan.tasks.length !== e.steps.length ||
    e.plan.sessions.length !== e.sessions.length
  ) {
    throw new Error('运行计划不完整，正在重新同步…')
  }
  const sessions = new Set(e.sessions.map(item => item.id))
  const tasks = new Set<string>()
  for (const [index, step] of e.steps.entries()) {
    const spec = e.plan.tasks[index]
    if (
      !step.nodeId ||
      step.nodeId !== spec.id ||
      tasks.has(step.nodeId) ||
      !sessions.has(step.session) ||
      spec.session !== step.session ||
      !positive(step.controlRevision) ||
      !Array.isArray(step.actions) ||
      !runStatusMeta(step.status) ||
      !!step.decision !== !!step.decisionId ||
      step.needs?.some(id => !tasks.has(id))
    ) {
      throw new Error('任务与运行计划不符，正在重新同步…')
    }
    tasks.add(step.nodeId)
  }
}

export function validateSnapshot(id: string, { run, events }: AgentRunDetail) {
  if (
    run.id !== id ||
    !Array.isArray(events) ||
    run.eventCount !== events.length ||
    events.some((event, i) => event.runId !== id || !positive(event.id) || (i > 0 && event.id <= events[i - 1].id))
  ) {
    throw new Error('运行记录不完整，正在重新同步…')
  }
  validateRun(run)
}

function replaceItems<T>(items: T[], changes: T[], key: (item: T) => string) {
  if (!changes.length) return items
  const byId = new Map(changes.map(item => [key(item), item]))
  const result = items.map(item => {
    const id = key(item)
    const change = byId.get(id)
    byId.delete(id)
    return change ?? item
  })
  if (byId.size || new Set(changes.map(key)).size !== changes.length)
    throw new Error('任务或会话标识无效，正在重新同步…')
  return result
}

// SSE 回调抛错会关闭当前读取器。重连后由同一订阅端点重新发送一致快照。
export function applyDelta(current: AgentRunDetail | undefined, msg: AgentRunDelta): AgentRunDetail {
  if (!current || msg.kind !== 'delta' || msg.runId !== current.run.id || !positive(msg.revision)) {
    throw new Error('缺少对应的运行快照，正在重新同步…')
  }
  const { run, events } = current
  if (msg.revision <= run.revision) return current
  const execution = run.execution
  if (!execution || msg.baseRevision !== run.revision || msg.revision !== msg.baseRevision + 1) {
    throw new Error('运行更新不连续，正在重新同步…')
  }
  const next: AgentRun = {
    ...run,
    revision: msg.revision,
    updatedAt: msg.updatedAt,
    completedAt: msg.completedAt,
    sessionId: msg.sessionId,
    model: msg.model,
    thinkingLevel: msg.thinkingLevel,
    summary: msg.summary,
    doneCount: msg.doneCount,
    taskCount: msg.taskCount ?? run.taskCount,
    status: msg.status,
    eventCount: msg.eventCount,
    execution: {
      ...execution,
      actions: msg.actions,
      control: msg.control,
      controlRevision: msg.controlRevision,
      plan: msg.plan ?? execution.plan,
      planRevision: msg.planRevision ?? execution.planRevision,
      confirmedDigest: msg.confirmedDigest ?? execution.confirmedDigest,
      steps: msg.plan ? msg.steps : replaceItems(execution.steps, msg.steps, step => step.nodeId),
      sessions: msg.plan ? msg.sessions : replaceItems(execution.sessions, msg.sessions, session => session.id)
    }
  }
  validateRun(next)
  const incoming = new Map<number, AgentRunDetail['events'][number]>()
  const cursor = events.length ? events[events.length - 1].id : 0
  for (const event of msg.events) {
    if (event.runId !== run.id || !positive(event.id)) throw new Error('事件归属无效，正在重新同步…')
    if (event.id > cursor) incoming.set(event.id, event)
  }
  if (events.length + incoming.size !== next.eventCount) throw new Error('运行事件缺失，正在重新同步…')
  return {
    run: next,
    events: incoming.size ? events.concat([...incoming.values()].sort((a, b) => a.id - b.id)) : events
  }
}
