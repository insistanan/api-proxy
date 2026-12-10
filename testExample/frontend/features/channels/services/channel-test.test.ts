import { afterEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { useAuthStore } from '@/shared/stores/auth'
import { readCompleteTestStream, testChannelWithModel } from '@/features/channels/services/channel-test'
import { specialTestDefaults } from '@/features/channels/services/channel-special-test'

afterEach(() => { vi.restoreAllMocks(); vi.unstubAllGlobals() })

const sse = (...events: string[]) => new Response(events.map(event => `${event}\n\n`).join(''), {
  headers: { 'content-type': 'text/event-stream' }
})

async function collect(response: Response, apiType: 'chat' | 'gemini' = 'chat') {
  let text = ''
  await readCompleteTestStream(response, apiType, chunk => { text += chunk })
  return text
}

describe('专用测试的请求接线', () => {
  it('能力测试复用认证、指定渠道和思考策略，Chat 请求开启流式用量', async () => {
    setActivePinia(createPinia())
    vi.stubGlobal('localStorage', { getItem: () => null, setItem: vi.fn(), removeItem: vi.fn() })
    const auth = useAuthStore()
    auth.setApiKey('test-access-key')
    auth.confirmAuthentication(auth.generation)
    const fetcher = vi.fn().mockResolvedValueOnce(sse(
      'data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"name":"create_ticket","arguments":"{\\"title\\":\\"T-9F2A\\",\\"priority\\":3}"}}]},"finish_reason":"tool_calls"}]}',
      'data: {"choices":[],"usage":{"completion_tokens":20}}',
      'data: [DONE]'
    )).mockResolvedValueOnce(new Response('{}'))
    vi.stubGlobal('fetch', fetcher)
    const onProbeResult = vi.fn()
    const onTelemetry = vi.fn()
    await testChannelWithModel('chat', 'stable-id', 'selected-model', '调用工具', vi.fn(), {
      recordKind: 'tools', channelIndex: 7, thinking: 'high', onTelemetry, onProbeResult,
      probe: {
        kind: 'tools', prompt: '调用工具',
        tool: { name: 'create_ticket', description: '创建测试工单', parameters: {} },
        expected: { title: 'T-9F2A', priority: 3 }
      }
    })
    const [endpoint, request] = fetcher.mock.calls[0]
    expect(endpoint).toBe('/api/console/v1/chat/completions')
    expect(new Headers(request.headers).get('x-api-key')).toBe('test-access-key')
    expect(new Headers(request.headers).get('x-proxy-test-effort')).toBe('high')
    expect(JSON.parse(request.body)).toMatchObject({
      metadata: { channel_index: 7, purpose: 'quick_test' }, stream_options: { include_usage: true },
      tools: [{ type: 'function', function: { name: 'create_ticket' } }]
    })
    expect(onTelemetry).toHaveBeenCalledWith(expect.objectContaining({ outputTokens: 20, ttftMs: null, tokensPerSecond: null }))
    expect(onProbeResult).toHaveBeenCalledWith(expect.objectContaining({ status: 'passed' }), expect.anything())
    expect(fetcher.mock.calls[1][0]).toBe('/api/model-tests')
    expect(JSON.parse(fetcher.mock.calls[1][1].body)).toMatchObject({
      protocol: 'chat', channelId: 'stable-id', model: 'selected-model', effort: 'high',
      kind: 'tools', status: 'passed', telemetry: { outputTokens: 20, ttftMs: null, tokensPerSecond: null }
    })
  })

  it.each([false, true])('流中断记录为失败，保存异常必须可见（保存异常=%s）', async saveFails => {
    setActivePinia(createPinia())
    vi.stubGlobal('localStorage', { getItem: () => null, setItem: vi.fn(), removeItem: vi.fn() })
    const auth = useAuthStore()
    auth.setApiKey('test-access-key')
    auth.confirmAuthentication(auth.generation)
    const fetcher = vi.fn().mockResolvedValueOnce(sse('data: {"choices":[{"delta":{"content":"partial"}}]}'))
      .mockResolvedValueOnce(new Response(saveFails ? '{"error":"数据库不可写"}' : '{}', { status: saveFails ? 500 : 200 }))
    vi.stubGlobal('fetch', fetcher)
    await expect(testChannelWithModel('chat', 'a', 'm', 'hello', vi.fn(), {
      channelIndex: 0, recordKind: 'speed'
    })).rejects.toThrow(saveFails ? '测试记录保存失败：数据库不可写' : '正常结束标记')
    expect(JSON.parse(fetcher.mock.calls[1][1].body)).toMatchObject({
      protocol: 'chat', channelId: 'a', model: 'm', kind: 'speed', status: 'error'
    })
  })

  it('认证切换后不会把旧测试写入新会话', async () => {
    setActivePinia(createPinia())
    vi.stubGlobal('localStorage', { getItem: () => null, setItem: vi.fn(), removeItem: vi.fn() })
    const auth = useAuthStore()
    auth.setApiKey('test-access-key')
    auth.confirmAuthentication(auth.generation)
    const fetcher = vi.fn().mockResolvedValueOnce(sse('data: {"choices":[{"delta":{"content":"ok"},"finish_reason":"stop"}]}'))
    vi.stubGlobal('fetch', fetcher)
    await expect(testChannelWithModel('chat', 'a', 'm', 'hello', vi.fn(), {
      channelIndex: 0, recordKind: 'message', onTelemetry: () => auth.clearAuth()
    })).rejects.toThrow('认证会话已更改')
    expect(fetcher).toHaveBeenCalledTimes(1)
  })

  it.each(['TimeoutError', 'AbortError'])('区分超时和主动取消：%s', async name => {
    setActivePinia(createPinia())
    vi.stubGlobal('localStorage', { getItem: () => null, setItem: vi.fn(), removeItem: vi.fn() })
    const auth = useAuthStore()
    auth.setApiKey('test-access-key')
    auth.confirmAuthentication(auth.generation)
    const fetcher = vi.fn().mockResolvedValueOnce(new Response('{}'))
    vi.stubGlobal('fetch', fetcher)
    await expect(testChannelWithModel('chat', 'a', 'm', 'hello', vi.fn(), {
      channelIndex: 0, recordKind: 'speed', signal: AbortSignal.abort(new DOMException('stopped', name))
    })).rejects.toThrow('stopped')
    expect(fetcher.mock.calls[0][0]).toBe('/api/model-tests')
    expect(JSON.parse(fetcher.mock.calls[0][1].body).status).toBe(name === 'TimeoutError' ? 'error' : 'cancelled')
  })

  it.each([
    ['images', { data: [{ url: 'https://example.com/image.png' }] }],
    ['embeddings', { data: [0, 1, 2].map(index => ({ index, embedding: [1, 0] })) }],
    ['decisions', { answers: { result: { type: 'choice', choice: 'travel' } } }]
  ] as const)('%s 携带指定渠道和访问认证，并交付结构化结果', async (protocol, response) => {
    setActivePinia(createPinia())
    vi.stubGlobal('localStorage', { getItem: () => null, setItem: vi.fn(), removeItem: vi.fn() })
    const auth = useAuthStore()
    auth.setApiKey('test-access-key')
    auth.confirmAuthentication(auth.generation)
    const fetcher = vi.fn().mockResolvedValue(new Response(JSON.stringify(response), { headers: { 'Content-Type': 'application/json' } }))
    vi.stubGlobal('fetch', fetcher)
    const onResult = vi.fn()
    const onChunk = vi.fn()
    await testChannelWithModel(protocol, 'stable-id', 'selected-model', specialTestDefaults[protocol], onChunk, { channelIndex: 7, onResult })
    const [endpoint, request] = fetcher.mock.calls[0]
    expect(endpoint).toBe(`/api/console/v1/${protocol === 'images' ? 'images/generations' : protocol}`)
    expect(new Headers(request.headers).get('x-api-key')).toBe('test-access-key')
    expect(JSON.parse(request.body)).toMatchObject({ model: 'selected-model', metadata: { channel_index: 7, purpose: 'quick_test' } })
    if (protocol === 'embeddings' || protocol === 'decisions') {
      expect(JSON.parse(request.body).metadata).toEqual({ channel_index: 7, purpose: 'quick_test' })
    }
    expect(onResult).toHaveBeenCalledWith(expect.objectContaining({ kind: protocol }))
    expect(onChunk).not.toHaveBeenCalled()
  })
})

describe('推理测试的完整流判定', () => {
  it('拼接所有增量并接受正常结束', async () => {
    const response = sse(
      'data: {"choices":[{"delta":{"content":"答案："}}]}',
      'data: {"choices":[{"delta":{"content":"21"},"finish_reason":"stop"}]}',
      'data: [DONE]'
    )
    await expect(collect(response)).resolves.toBe('答案：21')
  })

  it('缺少终止原因时即使有 DONE 也不能当成完整回答', async () => {
    const response = sse(
      'data: {"choices":[{"delta":{"content":"21"}}]}',
      'data: [DONE]'
    )
    await expect(collect(response)).rejects.toThrow('正常结束标记')
  })

  it('长度截断、拒绝和工具调用都必须失败', async () => {
    await expect(collect(sse('data: {"choices":[{"delta":{"content":"21"},"finish_reason":"length"}]}'))).rejects.toThrow('length')
    await expect(collect(sse('data: {"choices":[{"delta":{"refusal":"不行"}}]}'))).rejects.toThrow('拒绝')
    await expect(collect(sse('data: {"choices":[{"delta":{"tool_calls":[{"id":"t"}]},"finish_reason":"stop"}]}'))).rejects.toThrow('工具调用')
  })

  it('错误事件不能作为正常回答返回', async () => {
    await expect(collect(sse('data: {"error":{"message":"上游限流"}}'))).rejects.toThrow('上游限流')
  })

  it('没有正文时明确失败', async () => {
    await expect(collect(sse('data: {"choices":[{"delta":{},"finish_reason":"stop"}]}'))).rejects.toThrow('没有返回任何文本')
  })

  it('Gemini 的函数调用不能被当成文本答案', async () => {
    const response = sse(
      'data: {"candidates":[{"content":{"parts":[{"functionCall":{"name":"run","args":{}}}]},"finishReason":"STOP"}]}'
    )
    await expect(collect(response, 'gemini')).rejects.toThrow('工具调用')
  })

  it('流在完整事件前关闭时保留已完成内容并失败', async () => {
    const response = new Response('data: {"choices":[{"delta":{"content":"21"}}]}', {
      headers: { 'content-type': 'text/event-stream' }
    })
    await expect(collect(response)).rejects.toThrow('完整事件结束前关闭')
  })
})
