import { describe, expect, it } from 'vitest'
import { DEFAULT_THINKING_LEVEL, modelThinkingLevelOptions } from '@/features/agentflow/utils/graph'
import type { InstalledAgent } from '@/types/agent-flow'

const agent: InstalledAgent = {
  id: 'pi',
  displayName: 'Pi',
  installed: true,
  managed: true,
  defaultThinkingLevel: 'default',
  thinkingLevels: ['off', 'high', 'max'],
  models: []
}

describe('编排思考等级选项', () => {
  it.each([
    { levels: null, expected: ['off', 'high', 'max', 'default'] },
    { levels: undefined, expected: ['off', 'high', 'max', 'default'] },
    { levels: [], expected: ['default'] },
    { levels: ['max'], expected: ['max', 'default'] }
  ])('区分静态未知与明确不支持：$levels', ({ levels, expected }) => {
    expect(
      modelThinkingLevelOptions({ id: 'example/chat', thinkingLevels: levels }, agent).map(item => item.value)
    ).toEqual(expected)
  })

  it('新会话使用客户端默认策略，不隐式指定 high', () => {
    expect(DEFAULT_THINKING_LEVEL).toBe('default')
    const options = modelThinkingLevelOptions(undefined, agent)
    expect(options[options.length - 1]).toEqual({ title: '客户端默认', value: 'default' })
  })
})
