import { describe, expect, it } from 'vitest'
import { executionGroups } from '@/features/agentflow/utils/execution'
import type { AgentStep } from '@/types/agent-flow'

function task(nodeId: string, overrides: Partial<AgentStep> = {}): AgentStep {
  return {
    nodeId,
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

describe('运行监控的任务和接力', () => {
  it('保留原顺序和图片，只连接真实上游，区分同组相邻和跨工作区接力', () => {
    const groups = executionGroups(
      [
        task('one', { status: 'completed', sent: true }),
        task('two', { workspace: '/other', status: 'running', sent: true }),
        task('three', { needs: ['one', 'two'] }),
        task('four')
      ],
      [{ id: 'one', kind: 'task', x: 0, y: 0, title: '原生输入', images: ['first.png'] }]
    )
    expect(groups).toHaveLength(2)
    expect(groups[0].done).toBe(1)
    const [first, third, fourth] = groups[0].tasks
    expect(first.task.node?.images).toEqual(['first.png'])
    expect(third.task.number).toBe('03')
    expect(third.sources.map(source => [source.task.number, source.label, source.adjacent])).toEqual([
      ['01', '待接力', true],
      ['02', '等待交付', false]
    ])
    expect(fourth.sources).toEqual([])
  })

  it('收到交付但上游尚未正常结束时，不显示已接力', () => {
    const steps = [task('one', { status: 'running', delivery: '结论', sent: true }), task('two', { needs: ['one'] })]
    const label = () => executionGroups(steps, [])[0].tasks[1].sources[0].label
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
