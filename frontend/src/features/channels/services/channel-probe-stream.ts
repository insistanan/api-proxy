import type { ApiTab } from '@/types'
import { readSSEStream } from '@/shared/utils/sse'
import { evaluateProbe, type ProbeChallenge, type ProbeEvidence, type ProbeVerdict, type TestTelemetry } from '@/features/channels/services/channel-probe'

type Row = Record<string, unknown>
const row = (value: unknown): Row => value && typeof value === 'object' && !Array.isArray(value) ? value as Row : {}
const list = (value: unknown): Row[] => Array.isArray(value) ? value.map(row) : []
const str = (value: unknown) => typeof value === 'string' ? value : ''
const count = (value: unknown): number | null => typeof value === 'number' && Number.isFinite(value) && value >= 0 ? value : null

export class ProbeStreamAccumulator {
  text = ''
  thinking = ''
  complete = false
  outputTokens: number | null = null
  reasoningTokens: number | null = null
  private messageStop = false
  private calls = new Map<string, { name: string; arguments: string }>()
  constructor(private api: ApiTab, private allowTools: boolean) {}

  private call(key: string, name: unknown, args: unknown, append = false) {
    const previous = this.calls.get(key) ?? { name: '', arguments: '' }
    this.calls.set(key, {
      name: str(name) || previous.name,
      arguments: append ? previous.arguments + str(args) : typeof args === 'object' && args !== null ? JSON.stringify(args) : str(args) || previous.arguments
    })
  }

  private usage(value: unknown) {
    const usage = row(value)
    const details = row(usage.output_tokens_details ?? usage.completion_tokens_details)
    this.outputTokens = count(usage.output_tokens ?? usage.completion_tokens ?? usage.candidatesTokenCount) ?? this.outputTokens
    // Claude 的思考明细字段是 thinking_tokens，OpenAI/Gemini 分别是 reasoning_tokens/thoughtsTokenCount。
    // 缺失时保留上一次值，避免后续不含明细的 usage 事件覆盖已读到的拆分。
    this.reasoningTokens = count(details.reasoning_tokens ?? details.thinking_tokens ?? usage.thoughtsTokenCount) ?? this.reasoningTokens
  }

  private stop(reason: unknown, allowed: string[]) {
    if (reason == null) return
    if (!allowed.includes(String(reason))) throw new Error(`模型未正常结束（${String(reason)}）`)
    if (!this.allowTools && ['tool_use', 'tool_calls'].includes(String(reason))) throw new Error('模型返回了工具调用而非作答')
    this.complete = true
  }

  accept(event: Row): string {
    if (event.error || event.type === 'error') throw new Error(str(row(event.error).message) || str(event.message) || '模型返回错误')
    const before = this.text.length
    this.usage(event.usage ?? event.usageMetadata)
    if (this.api === 'messages') this.messages(event)
    if (this.api === 'chat') this.chat(event)
    if (this.api === 'responses') this.responses(event)
    if (this.api === 'gemini') this.gemini(event)
    return this.text.slice(before)
  }

  private messages(event: Row) {
    const delta = row(event.delta)
    const block = row(event.content_block)
    const key = String(event.index ?? 0)
    if (event.type === 'message_start') this.usage(row(event.message).usage)
    if (event.type === 'content_block_start') {
      if (block.type === 'text') this.text += str(block.text)
      if (block.type === 'thinking') this.thinking += str(block.thinking)
      if (block.type === 'tool_use') this.call(key, block.name, block.input && Object.keys(row(block.input)).length ? block.input : '')
      if (block.type === 'refusal') throw new Error('模型拒绝作答')
    }
    if (event.type === 'content_block_delta') {
      if (delta.type === 'text_delta') this.text += str(delta.text)
      if (delta.type === 'thinking_delta') this.thinking += str(delta.thinking)
      if (delta.type === 'input_json_delta') this.call(key, '', delta.partial_json, true)
    }
    if (event.type === 'message_delta') this.stop(delta.stop_reason, ['end_turn', 'stop_sequence', 'tool_use'])
    // message_stop 本身无法证明未被截断，还必须收到合法 stop_reason。
    if (event.type === 'message_stop') {
      if (!this.complete) throw new Error('响应缺少正常结束原因')
      this.messageStop = true
    }
  }

  private chat(event: Row) {
    const choice = list(event.choices)[0] ?? {}
    const delta = row(choice.delta ?? choice.message)
    if (delta.refusal) throw new Error('模型拒绝作答')
    this.text += str(delta.content)
    this.thinking += str(delta.reasoning_content) || str(delta.reasoning)
    for (const call of list(delta.tool_calls)) {
      const fn = row(call.function)
      this.call(String(call.index ?? 0), fn.name, fn.arguments, true)
    }
    this.stop(choice.finish_reason, ['stop', 'tool_calls'])
  }

  private responses(event: Row) {
    const type = str(event.type)
    if (['response.failed', 'response.incomplete', 'response.refusal.delta', 'response.refusal.done'].includes(type)) {
      throw new Error(str(row(row(event.response).error).message) || '响应失败、截断或被拒绝')
    }
    if (type === 'response.output_text.delta') this.text += str(event.delta)
    if (type === 'response.reasoning_summary_text.delta' || type === 'response.reasoning_text.delta') this.thinking += str(event.delta)
    const item = row(event.item)
    const key = String(event.output_index ?? 0)
    if (type === 'response.output_item.added' && item.type === 'function_call') this.call(key, item.name, item.arguments)
    if (type === 'response.function_call_arguments.delta') this.call(key, '', event.delta, true)
    if (type === 'response.output_item.done' && item.type === 'function_call') this.call(key, item.name, item.arguments)
    if (type !== 'response.completed') return
    const response = row(event.response)
    if (response.error || (response.status && response.status !== 'completed')) throw new Error('模型未正常结束')
    this.usage(response.usage)
    const output = list(response.output)
    if (output.some(value => list(value.content).some(part => part.type === 'refusal'))) throw new Error('模型拒绝作答')
    if (!this.text) this.text = str(response.output_text) || output.flatMap(value => list(value.content)).filter(part => part.type === 'output_text').map(part => str(part.text)).join('')
    output.forEach((value, index) => {
      if (value.type === 'function_call') this.call(String(index), value.name, value.arguments)
      if (value.type === 'reasoning' && !this.thinking) this.thinking = list(value.summary).map(part => str(part.text)).join('')
    })
    this.complete = true
  }

  private gemini(event: Row) {
    if (row(event.promptFeedback).blockReason) throw new Error('模型拒绝作答')
    const candidate = list(event.candidates)[0] ?? {}
    for (const part of list(row(candidate.content).parts)) {
      if (part.thought === true) this.thinking += str(part.text)
      else this.text += str(part.text)
      if (part.functionCall) {
        const call = row(part.functionCall)
        this.call(String(this.calls.size), call.name, call.args)
      }
    }
    this.stop(candidate.finishReason, ['STOP'])
  }

  finish(): ProbeEvidence {
    if (!this.complete || (this.api === 'messages' && !this.messageStop)) throw new Error('响应缺少正常结束标记，已接收内容仅作为草稿')
    if (this.calls.size && !this.allowTools) throw new Error('模型返回了工具调用而非作答')
    if (!this.text && !this.calls.size) throw new Error('模型没有返回任何文本或工具调用')
    return { text: this.text, thinking: this.thinking, reasoningTokens: this.reasoningTokens, calls: [...this.calls.values()] }
  }
}

export async function readMeasuredTestStream(
  response: Response,
  api: ApiTab,
  started: number,
  onChunk: (_chunk: string) => void,
  options: {
    signal?: AbortSignal
    probe?: ProbeChallenge
    onTelemetry?: (_value: TestTelemetry) => void
    onProbeResult?: (_result: ProbeVerdict, _evidence: ProbeEvidence) => void
    onResponseId?: (_id: string) => void
    onInteractionId?: (_id: string) => void
  }
) {
  const accumulator = new ProbeStreamAccumulator(api, options.probe?.kind === 'tools')
  let firstText: number | null = null
  await readSSEStream<Row>(response, event => {
    const text = accumulator.accept(event)
    if (api === 'responses' && event.type === 'response.completed' && typeof row(event.response).id === 'string') {
      const id = str(row(event.response).id)
      options.onResponseId?.(id)
      options.onInteractionId?.(id)
    }
    if (api === 'gemini' && typeof event.id === 'string') options.onInteractionId?.(event.id)
    if (text) {
      firstText ??= performance.now()
      onChunk(text)
    }
  }, { signal: options.signal })
  const evidence = accumulator.finish()
  const end = performance.now()
  const generationMs = firstText === null ? 0 : end - firstText
  const unknownThinkingUsage = api !== 'gemini' && accumulator.thinking.trim() && accumulator.reasoningTokens === null
  const textTokens = accumulator.outputTokens === null || unknownThinkingUsage ? null
    : accumulator.outputTokens - (api === 'gemini' ? 0 : accumulator.reasoningTokens ?? 0)
  options.onTelemetry?.({
    ttftMs: firstText === null ? null : firstText - started,
    totalMs: end - started,
    outputTokens: accumulator.outputTokens,
    // 思考 token 不应计入正文吐字速度；缺少可信用量时不做字符估算。
    tokensPerSecond: generationMs >= 50 && textTokens !== null && textTokens > 0 ? textTokens * 1000 / generationMs : null,
    reasoningTokens: accumulator.reasoningTokens
  })
  if (options.probe) options.onProbeResult?.(evaluateProbe(options.probe, evidence), evidence)
}
