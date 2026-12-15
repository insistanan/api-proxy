import { describe, expect, it, vi } from 'vitest'
import { readTranslation } from '@/features/extensions/skills/services/translation'

const sse = (events: unknown[], done = false) =>
  new Response(events.map(event => `data: ${JSON.stringify(event)}\n\n`).join('') + (done ? 'data: [DONE]\n\n' : ''), {
    headers: { 'content-type': 'text/event-stream' }
  })
const json = (body: unknown) => new Response(JSON.stringify(body), { headers: { 'content-type': 'application/json' } })

describe('readTranslation', () => {
  it('messages 流式累积文本并要求 end_turn 与 message_stop', async () => {
    const onUpdate = vi.fn()
    const text = await readTranslation(
      sse([
        { type: 'content_block_start', content_block: { type: 'text', text: '' } },
        { type: 'content_block_delta', delta: { type: 'text_delta', text: '你好' } },
        { type: 'content_block_delta', delta: { type: 'text_delta', text: '世界' } },
        { type: 'message_delta', delta: { stop_reason: 'end_turn' } },
        { type: 'message_stop' }
      ]),
      'messages',
      onUpdate
    )
    expect(text).toBe('你好世界')
    expect(onUpdate).toHaveBeenLastCalledWith('你好世界')
  })

  it('messages 非流式 max_tokens 拒绝发布', async () => {
    await expect(
      readTranslation(json({ content: [{ type: 'text', text: 'x' }], stop_reason: 'max_tokens' }), 'messages', vi.fn())
    ).rejects.toThrow('翻译未正常完成（max_tokens）')
  })

  it('messages 工具调用报错', async () => {
    await expect(
      readTranslation(sse([{ type: 'content_block_start', content_block: { type: 'tool_use' } }]), 'messages', vi.fn())
    ).rejects.toThrow('翻译返回了工具调用或拒绝')
  })

  it('messages 缺少 message_stop 视为未完成', async () => {
    await expect(
      readTranslation(
        sse([
          { type: 'content_block_delta', delta: { type: 'text_delta', text: 'a' } },
          { type: 'message_delta', delta: { stop_reason: 'end_turn' } }
        ]),
        'messages',
        vi.fn()
      )
    ).rejects.toThrow('翻译响应缺少正常终态')
  })

  it('responses 终态全文覆盖流式增量', async () => {
    const text = await readTranslation(
      sse([
        { type: 'response.output_text.delta', delta: '草稿' },
        {
          type: 'response.completed',
          response: {
            status: 'completed',
            output: [{ type: 'message', status: 'completed', content: [{ type: 'output_text', text: '终稿' }] }]
          }
        }
      ]),
      'responses',
      vi.fn()
    )
    expect(text).toBe('终稿')
  })

  it('responses 非流式优先使用 output_text', async () => {
    expect(
      await readTranslation(json({ status: 'completed', output_text: '结果', output: [] }), 'responses', vi.fn())
    ).toBe('结果')
  })

  it('responses incomplete 与非文本输出报错', async () => {
    await expect(readTranslation(sse([{ type: 'response.incomplete' }]), 'responses', vi.fn())).rejects.toThrow(
      '模型未能完成翻译'
    )
    await expect(
      readTranslation(json({ status: 'completed', output: [{ type: 'function_call' }] }), 'responses', vi.fn())
    ).rejects.toThrow('翻译返回了非文本输出')
  })

  it('gemini 流式按 STOP 结束，并跳过 thought', async () => {
    const text = await readTranslation(
      sse([
        { candidates: [{ content: { parts: [{ text: '想法', thought: true }, { text: 'A' }] } }] },
        { candidates: [{ content: { parts: [{ text: 'B' }] }, finishReason: 'STOP' }] }
      ]),
      'gemini',
      vi.fn()
    )
    expect(text).toBe('AB')
  })

  it('gemini 拦截与工具调用报错', async () => {
    await expect(
      readTranslation(json({ promptFeedback: { blockReason: 'SAFETY' } }), 'gemini', vi.fn())
    ).rejects.toThrow('模型拒绝了翻译请求')
    await expect(
      readTranslation(sse([{ candidates: [{ content: { parts: [{ functionCall: {} }] } }] }]), 'gemini', vi.fn())
    ).rejects.toThrow('翻译返回了工具调用')
  })

  it('chat 流式要求 DONE 标记', async () => {
    const events = [{ choices: [{ delta: { content: '译文' } }] }, { choices: [{ delta: {}, finish_reason: 'stop' }] }]
    expect(await readTranslation(sse(events, true), 'chat', vi.fn())).toBe('译文')
    await expect(readTranslation(sse(events), 'chat', vi.fn())).rejects.toThrow('翻译流缺少 DONE 结束标记')
  })

  it('chat 非流式 length 与工具调用报错', async () => {
    await expect(
      readTranslation(json({ choices: [{ message: { content: 'x' }, finish_reason: 'length' }] }), 'chat', vi.fn())
    ).rejects.toThrow('翻译未正常完成（length）')
    await expect(
      readTranslation(json({ choices: [{ message: { tool_calls: [{}] }, finish_reason: 'stop' }] }), 'chat', vi.fn())
    ).rejects.toThrow('翻译返回了拒绝或工具调用')
  })

  it('错误事件与空文本报错', async () => {
    await expect(readTranslation(json({ error: { message: '上游炸了' } }), 'chat', vi.fn())).rejects.toThrow('上游炸了')
    await expect(
      readTranslation(json({ choices: [{ message: { content: '  ' }, finish_reason: 'stop' }] }), 'chat', vi.fn())
    ).rejects.toThrow('翻译未返回可用文本')
  })
})
