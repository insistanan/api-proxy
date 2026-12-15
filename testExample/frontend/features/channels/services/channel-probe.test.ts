import { describe, expect, it } from 'vitest'
import { applyProbeRequest, type ProbeChallenge } from '@/features/channels/services/channel-probe'

const toolProbe: ProbeChallenge = {
  kind: 'tools',
  prompt: '创建工单',
  tool: { name: 'create_ticket', description: '创建一条本地测试工单', parameters: {} },
  expected: { title: 'T-9F2A', priority: 3 }
}

describe('能力测试的上游请求', () => {
  it.each(['chat', 'messages', 'responses', 'gemini'] as const)(
    '%s 的图片请求携带图片与问题，不携带本地判定字段',
    api => {
      const body: Record<string, unknown> = {}
      applyProbeRequest(api, body, {
        kind: 'vision',
        prompt: '读取图片',
        expected: 'A',
        image: 'data:image/png;base64,aW1hZ2U='
      })
      expect(JSON.stringify(body)).toContain(
        api === 'chat' || api === 'responses' ? 'data:image/png;base64,aW1hZ2U=' : 'aW1hZ2U='
      )
      expect(JSON.stringify(body)).toContain('读取图片')
      expect(JSON.stringify(body)).not.toContain('"expected"')
    }
  )

  it('工具请求保留工具声明，参考答案不进入请求体', () => {
    const body: Record<string, unknown> = {}
    applyProbeRequest('chat', body, toolProbe)
    expect(body).toMatchObject({ tools: [{ type: 'function', function: { name: 'create_ticket' } }] })
    expect(JSON.stringify(body)).not.toContain('"expected"')
  })
})
