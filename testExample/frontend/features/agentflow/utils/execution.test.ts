import { describe, expect, it } from 'vitest'
import { executionGroups } from '@/features/agentflow/utils/execution'
import type { AgentStep } from '@/types/agent-flow'

function task(nodeId: string, overrides: Partial<AgentStep> = {}): AgentStep {
  return {
    nodeId,
    session: 'origin',
    controlRevision: 1,
    actions: [],
    client: 'example',
    agent: 'a',
    workspace: '/project',
    model: 'example/chat',
    thinkingLevel: 'high',
    retries: 0,
    sent: false,
    status: 'pending',
    ...overrides
  }
}

function group(steps: AgentStep[]) {
  const tasks = steps.map(({ nodeId, session, needs }) => ({
    id: nodeId,
    session,
    needs,
    input: `任务 ${nodeId}`,
    images: nodeId === 'one' ? ['first.png'] : []
  }))
  return executionGroups(steps, [], tasks)
}

describe('运行监控的任务和接力', () => {
  it.each(['/project', '/other'])('按逻辑会话分组，保留原顺序、图片和真实依赖，第二会话工作区 %s', workspace => {
    const groups = group([
      task('one', { status: 'completed', sent: true }),
      task('two', { session: 'B', workspace, status: 'running', sent: true }),
      task('three', { needs: ['one', 'two'] }),
      task('four')
    ])
    expect(groups.map(item => item.key)).toEqual(['origin', 'B'])
    expect(groups[0].done).toBe(1)
    const [first, third, fourth] = groups[0].tasks
    expect(first.task.node).toMatchObject({ images: ['first.png'], content: '任务 one' })
    expect(third.task.number).toBe('03')
    expect(third.sources.map(source => [source.task.number, source.label, source.adjacent])).toEqual([
      ['01', '待接力', true],
      ['02', '等待交付', false]
    ])
    expect(fourth.sources).toEqual([])
  })

  it('收到交付但上游尚未正常结束时，不显示已接力', () => {
    const steps = [task('one', { status: 'running', delivery: '结论', sent: true }), task('two', { needs: ['one'] })]
    const label = () => group(steps)[0].tasks[1].sources[0].label
    expect(label()).toBe('等待确认')
    steps[0].status = 'completed'
    steps[1].status = 'unknown'
    expect(label()).toBe('待核对')
    steps[1].status = 'dispatching'
    expect(label()).toBe('接力中')
    steps[1].sent = true
    expect(label()).toBe('已接力')
  })
})
