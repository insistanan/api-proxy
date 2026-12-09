import { describe, expect, it, vi } from 'vitest'
import { applyProbeRequest, evaluateProbe, type ProbeChallenge, type ProbeEvidence, type TestTelemetry } from '@/features/channels/services/channel-probe'
import { ProbeStreamAccumulator, readMeasuredTestStream } from '@/features/channels/services/channel-probe-stream'
import type { ApiTab } from '@/types'

const evidence = (extra: Partial<ProbeEvidence> = {}): ProbeEvidence => ({ text: '391', thinking: '', reasoningTokens: null, calls: [], ...extra })
const toolProbe: ProbeChallenge = {
  kind: 'tools',
  prompt: '创建工单',
  tool: { name: 'create_ticket', description: '创建一条本地测试工单', parameters: {} },
  expected: { title: 'T-9F2A', priority: 3 }
}
const thinkingProbe: ProbeChallenge = { kind: 'thinking', prompt: '反推原数', expected: '391' }
const sse = (events: unknown[]) => new Response(events.map(event => `data: ${JSON.stringify(event)}\n\n`).join(''), { headers: { 'Content-Type': 'text/event-stream' } })

describe('能力测试必须验证返回证据', () => {
  it.each([
    [evidence({ text: '我支持工具调用' }), 'failed'],
    [evidence({ calls: [{ name: 'create_ticket', arguments: '{"title":"T-9F2A","priority":3}' }] }), 'passed'],
    [evidence({ calls: [{ name: 'get_weather', arguments: '{"title":"T-9F2A","priority":3}' }] }), 'failed'],
    [evidence({ calls: [{ name: 'create_ticket', arguments: '{"title":"T-9F2A","priority":4}' }] }), 'failed'],
    [evidence({ calls: [{ name: 'create_ticket', arguments: '{"title":"T-9F2A","priority":"3"}' }] }), 'failed'],
    [evidence({ calls: [{ name: 'create_ticket', arguments: '{"title":"T-9F2A","priority":3,"extra":1}' }] }), 'failed'],
    [evidence({ calls: [{ name: 'create_ticket', arguments: '{"title":"T-9F2A",' }] }), 'failed']
  ] as const)('校验工具名、参数类型与完整 JSON %#', (value, status) => {
    expect(evaluateProbe(toolProbe, value).status).toBe(status)
  })

  it('正确答案不能代替思考证据，错误答案也不能因有思考而通过', () => {
    expect(evaluateProbe(thinkingProbe, evidence()).status).toBe('unverified')
    expect(evaluateProbe(thinkingProbe, evidence({ thinking: '先减后除' })).status).toBe('passed')
    expect(evaluateProbe(thinkingProbe, evidence({ reasoningTokens: 12 })).status).toBe('passed')
    expect(evaluateProbe(thinkingProbe, evidence({ text: '392', reasoningTokens: 12 })).status).toBe('failed')
  })

  it('视觉答案只接受本次生成的分组字母', () => {
    const probe: ProbeChallenge = { kind: 'vision', prompt: '识图', expected: 'B', image: 'data:image/png;base64,aW1hZ2U=' }
    expect(evaluateProbe(probe, evidence({ text: 'B' })).status).toBe('passed')
    expect(evaluateProbe(probe, evidence({ text: 'A' })).status).toBe('failed')
    expect(evaluateProbe(probe, evidence({ text: 'B 组更多' })).status).toBe('failed')
  })

  it.each(['chat', 'messages', 'responses', 'gemini'] as const)('%s 的图片请求携带图片与问题，不携带本地判定字段', api => {
    const body: Record<string, unknown> = {}
    applyProbeRequest(api, body, { kind: 'vision', prompt: '读取图片', expected: 'A', image: 'data:image/png;base64,aW1hZ2U=' })
    expect(JSON.stringify(body)).toContain(api === 'chat' || api === 'responses' ? 'data:image/png;base64,aW1hZ2U=' : 'aW1hZ2U=')
    expect(JSON.stringify(body)).toContain('读取图片')
    expect(JSON.stringify(body)).not.toContain('"expected"')
  })

  it('工具请求只声明工具与随机参数，不泄露预期结果之外的字段', () => {
    const body: Record<string, unknown> = {}
    applyProbeRequest('chat', body, toolProbe)
    expect(body).toMatchObject({ tools: [{ type: 'function', function: { name: 'create_ticket' } }] })
    expect(JSON.stringify(body)).not.toContain('"expected"')
  })
})

describe('四种协议的流式能力证据', () => {
  const cases: Array<[ApiTab, Record<string, unknown>[]]> = [
    ['chat', [
      { choices: [{ delta: { tool_calls: [{ index: 0, function: { name: 'create_ticket', arguments: '{"title":' } }] } }] },
      { choices: [{ delta: { tool_calls: [{ index: 0, function: { arguments: '"T-9F2A","priority":3}' } }] }, finish_reason: 'tool_calls' }] }
    ]],
    ['messages', [
      { type: 'content_block_start', index: 2, content_block: { type: 'tool_use', name: 'create_ticket', input: {} } },
      { type: 'content_block_delta', index: 2, delta: { type: 'input_json_delta', partial_json: '{"title":"T-9F2A","priority":3}' } },
      { type: 'message_delta', delta: { stop_reason: 'tool_use' } }, { type: 'message_stop' }
    ]],
    ['responses', [
      { type: 'response.output_item.added', output_index: 0, item: { type: 'function_call', name: 'create_ticket', arguments: '' } },
      { type: 'response.function_call_arguments.delta', output_index: 0, delta: '{"title":"T-9F2A","priority":3}' },
      { type: 'response.completed', response: { status: 'completed', output: [{ type: 'function_call', name: 'create_ticket', arguments: '{"title":"T-9F2A","priority":3}' }] } }
    ]],
    ['gemini', [{ candidates: [{ content: { parts: [{ functionCall: { name: 'create_ticket', args: { title: 'T-9F2A', priority: 3 } } }] }, finishReason: 'STOP' }] }]]
  ]

  it.each(cases)('%s 拼接并验证真实工具调用', (api, events) => {
    const stream = new ProbeStreamAccumulator(api, true)
    events.forEach(event => stream.accept(event))
    const result = stream.finish()
    expect(result.calls).toHaveLength(1)
    expect(evaluateProbe(toolProbe, result).status).toBe('passed')
  })

  it.each(cases)('%s 的普通消息测试不接受工具调用', (api, events) => {
    const stream = new ProbeStreamAccumulator(api, false)
    expect(() => { events.forEach(event => stream.accept(event)); stream.finish() }).toThrow('工具调用')
  })

  it.each(['chat', 'messages', 'responses', 'gemini'] as const)('%s 缺少正常终态时不能通过', api => {
    const stream = new ProbeStreamAccumulator(api, false)
    expect(() => stream.finish()).toThrow('正常结束')
  })

  it('Messages 缺少 message_stop 及长度截断均失败', () => {
    const stream = new ProbeStreamAccumulator('messages', false)
    stream.accept({ type: 'content_block_delta', delta: { type: 'text_delta', text: '391' } })
    stream.accept({ type: 'message_delta', delta: { stop_reason: 'end_turn' } })
    expect(() => stream.finish()).toThrow('正常结束')
    expect(() => stream.accept({ type: 'message_delta', delta: { stop_reason: 'max_tokens' } })).toThrow('max_tokens')
  })

  it('Responses 的错误和拒绝不能作为成功结果', () => {
    const stream = new ProbeStreamAccumulator('responses', false)
    expect(() => stream.accept({ type: 'response.incomplete' })).toThrow('截断')
    expect(() => stream.accept({ type: 'response.completed', response: { output: [{ type: 'message', content: [{ type: 'refusal' }] }] } })).toThrow('拒绝')
  })

  it('Gemini 将 thought 与正文分离，思考用量独立读取', () => {
    const stream = new ProbeStreamAccumulator('gemini', false)
    stream.accept({ candidates: [{ content: { parts: [{ thought: true, text: '计算中' }, { text: '391' }] }, finishReason: 'STOP' }], usageMetadata: { candidatesTokenCount: 5, thoughtsTokenCount: 20 } })
    expect(stream.finish()).toMatchObject({ text: '391', thinking: '计算中', reasoningTokens: 20 })
    expect(stream.outputTokens).toBe(5)
  })
})

describe('性能指标口径', () => {
  it('首字延迟跳过心跳和思考，生成速度扣除思考 token', async () => {
    const clock = vi.spyOn(performance, 'now').mockReturnValueOnce(1300).mockReturnValueOnce(2300)
    const onTelemetry = vi.fn()
    try {
      await readMeasuredTestStream(sse([
        { choices: [{ delta: { reasoning_content: '先思考' } }] },
        { choices: [{ delta: { content: '391' }, finish_reason: 'stop' }] },
        { choices: [], usage: { completion_tokens: 120, completion_tokens_details: { reasoning_tokens: 20 } } }
      ]), 'chat', 1000, vi.fn(), { onTelemetry })
      expect(onTelemetry).toHaveBeenCalledWith({ ttftMs: 300, totalMs: 1300, outputTokens: 120, tokensPerSecond: 100, reasoningTokens: 20 })
    } finally {
      clock.mockRestore()
    }
  })

  it('Claude 的 thinking_tokens 也用于扣除思考速度', async () => {
    const clock = vi.spyOn(performance, 'now').mockReturnValueOnce(1300).mockReturnValueOnce(2300)
    const onTelemetry = vi.fn()
    try {
      await readMeasuredTestStream(sse([
        { type: 'content_block_delta', delta: { type: 'thinking_delta', thinking: '先思考' } },
        { type: 'content_block_start', content_block: { type: 'text', text: '391' } },
        { type: 'message_delta', delta: { stop_reason: 'end_turn' }, usage: { output_tokens: 120, output_tokens_details: { thinking_tokens: 20 } } },
        { type: 'message_stop' }
      ]), 'messages', 1000, vi.fn(), { onTelemetry })
      expect(onTelemetry).toHaveBeenCalledWith({ ttftMs: 300, totalMs: 1300, outputTokens: 120, tokensPerSecond: 100, reasoningTokens: 20 })
    } finally {
      clock.mockRestore()
    }
  })

  it('没有用量时不伪造 token 速度', async () => {
    const onTelemetry = vi.fn()
    await readMeasuredTestStream(sse([{ choices: [{ delta: { content: '391' }, finish_reason: 'stop' }] }]), 'chat', performance.now(), vi.fn(), { onTelemetry })
    const telemetry: TestTelemetry = onTelemetry.mock.calls[0][0]
    expect(telemetry.outputTokens).toBeNull()
    expect(telemetry.tokensPerSecond).toBeNull()
  })

  it('思考用量超过总输出时不伪造零速度', async () => {
    const clock = vi.spyOn(performance, 'now').mockReturnValueOnce(100).mockReturnValueOnce(1100)
    const onTelemetry = vi.fn()
    try {
      await readMeasuredTestStream(sse([
        { choices: [{ delta: { content: '391' }, finish_reason: 'stop' }], usage: { completion_tokens: 10, completion_tokens_details: { reasoning_tokens: 20 } } }
      ]), 'chat', 0, vi.fn(), { onTelemetry })
      expect(onTelemetry.mock.calls[0][0].tokensPerSecond).toBeNull()
    } finally {
      clock.mockRestore()
    }
  })

  it('收到思考内容但无法从总用量分离时不夸大正文速度', async () => {
    const clock = vi.spyOn(performance, 'now').mockReturnValueOnce(100).mockReturnValueOnce(1100)
    const onTelemetry = vi.fn()
    try {
      await readMeasuredTestStream(sse([
        { choices: [{ delta: { reasoning_content: '计算中' } }] },
        { choices: [{ delta: { content: '391' }, finish_reason: 'stop' }], usage: { completion_tokens: 100 } }
      ]), 'chat', 0, vi.fn(), { onTelemetry })
      expect(onTelemetry.mock.calls[0][0].tokensPerSecond).toBeNull()
    } finally {
      clock.mockRestore()
    }
  })

  it('中途失败不交付成功指标或能力判定', async () => {
    const onTelemetry = vi.fn()
    const onProbeResult = vi.fn()
    await expect(readMeasuredTestStream(sse([{ error: { message: '限流' } }]), 'chat', 0, vi.fn(), { probe: thinkingProbe, onTelemetry, onProbeResult })).rejects.toThrow('限流')
    expect(onTelemetry).not.toHaveBeenCalled()
    expect(onProbeResult).not.toHaveBeenCalled()
  })
})
