import { createPinia, setActivePinia } from 'pinia'
import { effectScope } from 'vue'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { agentFlowApi } from '@/api/agent-flow'
import { useAgentRuns } from '@/features/agentflow/composables/useAgentRuns'
import { useRunControl } from '@/features/agentflow/composables/useRunControl'
import { applyDelta, runSummary, validateSnapshot } from '@/features/agentflow/utils/runStream'
import { ApiError } from '@/shared/services/http'
import { useAuthStore } from '@/shared/stores/auth'
import type { AgentCatalogStreamMessage, AgentRun, AgentRunDelta, AgentRunStreamMessage } from '@/types/agent-flow'

function run(id: string, revision: number): AgentRun {
  const session = { id: 'origin', kind: 'current' as const, client: 'example', workspace: '/project' }
  const config = { model: 'example/chat', thinkingLevel: 'high' }
  return {
    id,
    revision,
    updatedAt: revision,
    createdAt: 1,
    title: id,
    status: 'running',
    source: 'skill',
    client: session.client,
    eventCount: 0,
    taskCount: 1,
    ...config,
    execution: {
      confirmedDigest: 'mock-digest',
      planRevision: 1,
      controlRevision: 2,
      actions: ['pause', 'stop'],
      plan: {
        version: 1,
        title: id,
        origin: session.id,
        sessions: [{ ...session, ...config }],
        tasks: [{ id: 'task', session: session.id, input: '核对原生输入' }]
      },
      sessions: [{ ...session, scope: 'test' }],
      steps: [
        {
          nodeId: 'task',
          session: session.id,
          turn: 'turn-1',
          agent: 'agent',
          client: session.client,
          workspace: session.workspace,
          status: 'running',
          sent: true,
          retries: 0,
          controlRevision: 3,
          actions: ['pause', 'stop'],
          ...config
        }
      ]
    }
  }
}

function progress(previous: AgentRun): AgentRunDelta {
  return {
    kind: 'delta',
    runId: previous.id,
    baseRevision: previous.revision,
    revision: previous.revision + 1,
    status: 'running',
    updatedAt: previous.updatedAt + 1,
    thinkingLevel: 'high',
    controlRevision: 2,
    actions: ['pause', 'stop'],
    doneCount: 0,
    eventCount: 2,
    events: [9, 4].map(id => ({ id, runId: previous.id, createdAt: id, type: 'delta_text' })),
    steps: [{ ...previous.execution!.steps[0], progress: '已核对' }],
    sessions: [{ ...previous.execution!.sessions[0], nativeId: 'native-1' }]
  }
}

function untilAbort(signal: AbortSignal) {
  return new Promise<void>(resolve => signal.addEventListener('abort', () => resolve(), { once: true }))
}

let scope: ReturnType<typeof effectScope>
beforeEach(() => {
  setActivePinia(createPinia())
  scope = effectScope()
})
afterEach(() => {
  scope.stop()
  vi.useRealTimers()
  vi.restoreAllMocks()
})

describe('运行目录与详情同步', () => {
  let catalog: (message: AgentCatalogStreamMessage) => void
  const streams = new Map<string, (message: AgentRunStreamMessage) => void>()
  beforeEach(() => {
    streams.clear()
    vi.spyOn(agentFlowApi, 'streamCatalog').mockImplementation((receive, signal) => {
      catalog = receive
      return untilAbort(signal)
    })
    vi.spyOn(agentFlowApi, 'streamRun').mockImplementation((id, receive, signal) => {
      streams.set(id, receive)
      return untilAbort(signal)
    })
  })

  it('同一次提交替换会话与任务并排序、去重事件，缺口和错误归属不修改原快照', () => {
    const snapshot = { run: run('a', 1), events: [] }
    snapshot.run.summary = '旧摘要'
    snapshot.run.execution!.control = 'hold'
    validateSnapshot('a', snapshot)
    const msg = { ...progress(snapshot.run), control: '' as const, summary: '' }
    msg.events.push(msg.events[0])
    const next = applyDelta(snapshot, msg)
    expect(next.events.map(event => event.id)).toEqual([4, 9])
    expect(next.run.summary).toBe('')
    expect(next.run.execution!.control).toBe('')
    expect(next.run.execution!.steps[0].progress).toBe('已核对')
    expect(next.run.execution!.sessions[0].nativeId).toBe('native-1')
    expect(next.run.execution!.plan).toBe(snapshot.run.execution!.plan)
    expect(applyDelta(next, msg)).toBe(next)
    expect(() => applyDelta(snapshot, { ...msg, baseRevision: 2, revision: 3 })).toThrow(/不连续/)
    expect(() => applyDelta(snapshot, { ...msg, eventCount: 3 })).toThrow(/缺失/)
    expect(() => applyDelta(snapshot, { ...msg, runId: 'b' })).toThrow()
    expect(snapshot.run.execution!.steps[0].progress).toBeUndefined()
    expect(snapshot.events).toEqual([])
  })

  it('计划修订一次更新任务、会话、顺序和计数，不清除已有交付', () => {
    const initial = run('a', 8)
    const execution = initial.execution!
    execution.steps[0].delivery = '已有交付'
    const original = { ...execution.steps[0] }
    const extra = {
      ...original,
      nodeId: 'extra',
      session: 'new-session',
      status: 'pending' as const,
      delivery: undefined,
      needs: ['task'],
      sent: false
    }
    const session = { ...execution.sessions[0], id: 'new-session', nativeId: undefined, turn: undefined }
    const msg = progress(initial)
    msg.planRevision = 2
    msg.confirmedDigest = 'revised-digest'
    msg.taskCount = 2
    msg.eventCount = 0
    msg.events = []
    msg.plan = {
      ...execution.plan,
      sessions: [...execution.plan.sessions, { ...execution.plan.sessions[0], id: session.id }],
      tasks: [...execution.plan.tasks, { id: 'extra', session: session.id, input: '增加复核', needs: ['task'] }]
    }
    msg.steps = [original, extra]
    msg.sessions = [...execution.sessions, session]
    const result = applyDelta({ run: initial, events: [] }, msg)
    expect(result.run.taskCount).toBe(2)
    expect(result.run.execution).toMatchObject({ planRevision: 2, confirmedDigest: 'revised-digest' })
    expect(result.run.execution!.steps.map(s => s.nodeId)).toEqual(['task', 'extra'])
    expect(result.run.execution!.sessions.map(s => s.id)).toEqual(['origin', 'new-session'])
    expect(result.run.execution!.steps[0].delivery).toBe('已有交付')
    expect(execution.steps).toHaveLength(1)
  })

  it('截断目录时保留选中项，迟到更新不能覆盖新详情，切换和删除后忽略旧回调', () => {
    const state = scope.run(useAgentRuns)!
    state.startCatalogStream()
    state.upsert(run('new', 5))
    expect(state.activeRun.value).toBeNull()
    const receive = streams.get('new')!
    receive({ kind: 'snapshot', run: run('new', 6), events: [] })
    const recent = Array.from({ length: 120 }, (_, i) => runSummary(run(`other-${i}`, i + 10)))
    catalog({ kind: 'catalog_snapshot', runs: recent })
    expect(state.runs.value).toHaveLength(101)
    expect(state.runs.value[state.runs.value.length - 1]?.id).toBe('new')
    catalog({ kind: 'run_upsert', run: runSummary(run('new', 4)) })
    expect(state.runs.value[state.runs.value.length - 1]?.revision).toBe(6)
    catalog({ kind: 'run_upsert', run: runSummary(run('new', 8)) })
    expect(state.activeRun.value?.revision).toBe(6)
    expect(state.runs.value[state.runs.value.length - 1]).not.toHaveProperty('execution')
    state.selectedRunId.value = 'other-119'
    receive({ kind: 'snapshot', run: run('new', 9), events: [] })
    expect(state.activeRun.value).toBeNull()
    catalog({ kind: 'run_deleted', runId: 'new' })
    catalog({ kind: 'run_upsert', run: runSummary(run('new', 10)) })
    expect(state.upsert(run('new', 11))).toBe(false)
    const old = streams.get('other-119')!
    useAuthStore().generation++
    catalog({ kind: 'run_upsert', run: runSummary(run('old', 9)) })
    old({ kind: 'snapshot', run: run('other-119', 130), events: [] })
    expect(state.runs.value).toEqual([])
    expect(state.selectedRunId.value).toBe('')
    expect(state.activeRun.value).toBeNull()
  })

  it('详情连接遇到修订缺口后重新订阅，一次快照恢复事件和任务', async () => {
    vi.useFakeTimers()
    const first = run('a', 1)
    vi.mocked(agentFlowApi.streamRun).mockImplementationOnce(async (_, receive) => {
      receive({ kind: 'snapshot', run: first, events: [] })
      receive(progress(run('a', 3)))
    })
    const state = scope.run(useAgentRuns)!
    state.upsert(first)
    await vi.advanceTimersByTimeAsync(0)
    expect(state.streamError.value).toMatch(/不连续/)
    expect(state.activeRun.value?.revision).toBe(1)
    await vi.advanceTimersByTimeAsync(1500)
    const next = applyDelta({ run: run('a', 3), events: [] }, progress(run('a', 3)))
    streams.get('a')!({ kind: 'snapshot', ...next })
    expect(state.activeRun.value?.revision).toBe(4)
    expect(state.events.value).toEqual(next.events)
    expect(state.streamError.value).toBe('')
    expect(agentFlowApi.streamRun).toHaveBeenCalledTimes(2)
  })

  it('详情 404 后丢弃已删除运行，继续订阅下一条', async () => {
    vi.mocked(agentFlowApi.streamRun).mockRejectedValueOnce(new ApiError('已删除', 404))
    const state = scope.run(useAgentRuns)!
    state.startCatalogStream()
    catalog({ kind: 'catalog_snapshot', runs: [runSummary(run('removed', 4)), runSummary(run('next', 3))] })
    await Promise.resolve()
    expect(state.selectedRunId.value).toBe('next')
    expect(state.runs.value.map(item => item.id)).toEqual(['next'])
    expect(agentFlowApi.streamRun).toHaveBeenCalledTimes(2)
  })

  it('runSummary 保留已结束运行的 completedAt，不把未结束运行标成已结束', () => {
    expect(runSummary(run('active', 1)).completedAt).toBeUndefined()
    expect(runSummary({ ...run('done', 2), status: 'completed', completedAt: 1700000000 }).completedAt).toBe(1700000000)
  })
})

describe('运行控制命令', () => {
  function setup() {
    const current = run('a', 8)
    const plan = current.execution!
    const step = plan.steps[0]
    step.status = 'waiting_decision'
    step.decisionId = 'decision-1'
    step.decision = { question: '选择范围' }
    step.actions = ['resume', 'stop']
    const reload = vi.fn(async (_id: string) => {})
    const control = scope.run(() => useRunControl({ run: current, plan, reload }))!
    const command = { ...control.command('resume', step), input: '仅当前目录' }
    return { current, plan, step, reload, control, command }
  }

  it('其他任务进展不阻止回答，目标换轮、旧决策或整体暂停使原命令失效', () => {
    const { current, plan, step, control, command } = setup()
    expect(command).toMatchObject({ controlRevision: 2, taskRevision: 3, turn: 'turn-1', decisionId: 'decision-1' })
    expect(command).not.toHaveProperty('revision')
    plan.steps.push({ ...step, nodeId: 'other', progress: '整理中' })
    current.revision++
    current.updatedAt++
    expect(control.eligible(command)).toBe(true)
    step.turn = 'turn-2'
    expect(control.eligible(command)).toBe(false)
    step.turn = command.turn
    step.decisionId = 'decision-2'
    expect(control.eligible(command)).toBe(false)
    step.decisionId = command.decisionId
    plan.control = 'pause'
    plan.controlRevision++
    expect(control.eligible(command)).toBe(false)
  })

  it('提交断线时只读一次，读失败后锁定写入，手动重读不重发', async () => {
    const { reload, control, command } = setup()
    const send = vi.spyOn(agentFlowApi, 'control').mockRejectedValue(new Error('连接中断'))
    reload.mockRejectedValueOnce(new Error('暂时离线'))
    const pending = control.submit(command)
    expect(await control.submit(command)).toBe(false)
    expect(await pending).toBe(false)
    expect(reload).toHaveBeenCalledTimes(1)
    expect(control.locked.value).toBe(true)
    expect(await control.submit(command)).toBe(false)
    await control.refresh()
    expect(control.locked.value).toBe(false)
    expect(reload).toHaveBeenCalledTimes(2)
    expect(send).toHaveBeenCalledTimes(1)
  })

  it('追加断线保留原请求，禁止换编号，核对后只重发同一请求', async () => {
    const { reload, control } = setup()
    const input = {
      id: 'append-request-001',
      planRevision: 1,
      tasks: [{ id: 'extra', session: 'origin', input: '增加复核', needs: ['task-1'] }]
    }
    const send = vi.spyOn(agentFlowApi, 'appendTasks').mockRejectedValueOnce(new Error('连接中断'))
    expect(await control.append(input)).toBe(false)
    expect(control.pendingAppend.value).toEqual(input)
    expect(control.unconfirmed.value).toBe(true)
    expect(reload).toHaveBeenCalledTimes(1)
    expect(await control.append({ ...input, id: 'append-request-002' })).toBe(false)
    expect(send).toHaveBeenCalledTimes(1)
    send.mockResolvedValueOnce({ commandId: input.id, runId: 'a', acceptedAt: 10 })
    expect(await control.append(input)).toBe(true)
    expect(send.mock.calls[1].slice(0, 2)).toEqual(['a', input])
    expect(control.pendingAppend.value).toBeUndefined()
  })

  it('已受理后读取失败仍返回受理事实，保留只重读入口', async () => {
    const { reload, control, command } = setup()
    vi.spyOn(agentFlowApi, 'control').mockResolvedValue({ commandId: command.commandId, runId: 'a', acceptedAt: 10 })
    reload.mockRejectedValueOnce(new Error('读取超时'))
    expect(await control.submit(command)).toBe(true)
    expect(control.notice.value).toMatch(/受理/)
    expect(control.reloadRequired.value).toBe(true)
    expect(reload).toHaveBeenCalledWith('a')
  })
})
