import { describe, expect, it } from 'vitest'
import { prepareQuickTestInput } from '@/features/channels/services/quick-tests'
import type { ApiTab } from '@/types/channel'

describe('后台测试请求构造', () => {
  it.each(['messages', 'responses', 'chat', 'gemini', 'images', 'embeddings', 'decisions'] as ApiTab[])(
    '%s 保留测试内容、思考档位和恢复信息',
    protocol => {
      const message = protocol === 'decisions' ? '{"question":"hello"}' : '任意测试内容'
      const input = prepareQuickTestInput(protocol, 'model-a', message, {
        kind: 'message',
        effort: 'high',
        view: { message }
      })
      expect(input.effort).toBe('high')
      expect(input.view).toEqual({ message })
      expect(JSON.stringify(input.body)).toContain(protocol === 'decisions' ? 'question' : '任意测试内容')
      expect(input.kind).toBe(['images', 'embeddings', 'decisions'].includes(protocol) ? protocol : 'message')
    }
  )

  it('能力测试的参考答案只放在任务元数据，不发给模型', () => {
    const probe = { kind: 'thinking' as const, prompt: '求未知数', expected: 'secret-answer' }
    const input = prepareQuickTestInput('chat', 'model-a', probe.prompt, { kind: 'thinking', effort: 'high', probe })
    expect(input.expected).toBe('secret-answer')
    expect(JSON.stringify(input.body)).not.toContain('secret-answer')
    expect(input.body).toMatchObject({ reasoning_effort: 'high' })
  })
})
