// 快捷测试的请求构造、流测量与显式结果记录。
import { saveModelTest, TestRecordSaveError } from '@/features/channels/services/model-tests'
import type { ModelTestRecord } from '@/types/model-test'
import { proxyStreamRequest } from '@/shared/services/http'
import { useAuthStore } from '@/shared/stores/auth'
import { readSSEStream } from '@/shared/utils/sse'
import { applyProbeRequest, type ProbeChallenge, type ProbeEvidence, type ProbeVerdict, type TestTelemetry } from '@/features/channels/services/channel-probe'
import { readMeasuredTestStream } from '@/features/channels/services/channel-probe-stream'
import type { ApiTab } from '@/features/channels/services/channel-api'
import { buildSpecialTestBody, parseSpecialTestResult, type SpecialTestOptions, type SpecialTestResult } from '@/features/channels/services/channel-special-test'

export interface TestChannelContext extends SpecialTestOptions {
  recordKind?: ModelTestRecord['kind']
  probe?: ProbeChallenge
  onTelemetry?: (_value: TestTelemetry) => void
  onProbeResult?: (_result: ProbeVerdict, _evidence: ProbeEvidence) => void
  onResult?: (_result: SpecialTestResult) => void
  purpose?: 'quick_test'
  channelIndex?: number
  thinking?: string
  sessionId?: string
  threadId?: string
  interactionId?: string
  onInteractionId?: (_id: string) => void
  responseId?: string
  onResponseId?: (_id: string) => void
  signal?: AbortSignal
  messages?: Array<{ role: 'user' | 'assistant'; content: string }>
  /** 只接受协议正常终态；截断、拒绝、工具调用和异常停止都作为失败返回。 */
  requireComplete?: boolean
}

export async function testChannelWithModel(
  apiType: ApiTab,
  channelId: string,
  model: string | undefined,
  message: string,
  onChunk: (_chunk: string) => void,
  options?: TestChannelContext
): Promise<void> {
  if (!options?.recordKind) return executeChannelTest(apiType, channelId, model, message, onChunk, options)
  const auth = useAuthStore()
  const generation = auth.generation
  let telemetry: TestTelemetry | undefined
  let verdict: ProbeVerdict | undefined
  let failure: unknown
  let failed = false
  try {
    await executeChannelTest(apiType, channelId, model, message, onChunk, {
      ...options,
      onTelemetry: value => { telemetry = value; options.onTelemetry?.(value) },
      onProbeResult: (result, evidence) => { verdict = result; options.onProbeResult?.(result, evidence) }
    })
  } catch (error) {
    failed = true
    failure = error
  }
  if (generation !== auth.generation) throw new DOMException('认证会话已更改', 'AbortError')
  try {
    await saveModelTest({
      protocol: apiType, channelId, model: model?.trim() ?? '', effort: options.thinking ?? '',
      kind: options.recordKind,
      status: failed ? options.signal?.aborted && options.signal.reason?.name !== 'TimeoutError' ? 'cancelled' : 'error' : verdict?.status ?? 'passed',
      telemetry
    })
  } catch (error) {
    if (failed && error instanceof TestRecordSaveError) {
      throw new TestRecordSaveError(`${error.message}；测试失败：${failure instanceof Error ? failure.message : String(failure)}`)
    }
    throw error
  }
  if (failed) throw failure
}

const executeChannelTest = async (
  apiType: ApiTab,
  channelId: string,
  model: string | undefined,
  message: string,
  onChunk: (_chunk: string) => void,
  sessionContext?: TestChannelContext
): Promise<void> => {
  if (!channelId.trim()) throw new Error('渠道缺少稳定 ID，无法执行测试')
  const channelIndex = sessionContext?.channelIndex ?? Number(channelId)
  if (!Number.isInteger(channelIndex) || channelIndex < 0) {
    throw new Error('快捷测试缺少有效的渠道索引')
  }

  const authStore = useAuthStore()
  const accessKey = authStore.apiKey?.trim() || ''
  if (!accessKey) throw new Error('缺少访问密钥，请先完成登录认证')

  const sessionId = sessionContext?.sessionId || crypto.randomUUID()
  const threadId = sessionContext?.threadId || `thread-${crypto.randomUUID()}`
  const selectedModel = model?.trim() || ''
  if (!selectedModel) throw new Error('请选择或输入用于快捷测试的模型')
  const testPurpose = sessionContext?.purpose || 'quick_test'
  // 向量和决策接口不接受会话 metadata，只携带转发前会移除的选渠字段。
  const metadata = {
    channel_index: channelIndex,
    purpose: testPurpose,
    ...(apiType === 'embeddings' || apiType === 'decisions' ? {} : { user_id: sessionId, session_id: sessionId, thread_id: threadId })
  }

  const headers: Record<string, string> = { 'x-proxy-purpose': testPurpose }
  if (sessionContext?.thinking) headers['x-proxy-test-effort'] = sessionContext.thinking
  const { endpoint, body } = buildTestRequest(apiType, selectedModel, message, metadata, sessionId, sessionContext)
  if (sessionContext?.probe) applyProbeRequest(apiType, body, sessionContext.probe)
  if (apiType === 'chat' && sessionContext?.onTelemetry) body.stream_options = { include_usage: true }

  const started = performance.now()
  const response = await proxyStreamRequest(endpoint, {
    method: 'POST',
    headers,
    body: JSON.stringify(body),
    signal: sessionContext?.signal
  })

  if (apiType === 'images' || apiType === 'embeddings' || apiType === 'decisions') {
    const result = parseSpecialTestResult(apiType, await response.json(), sessionContext)
    if (result.kind === 'embeddings' && Array.isArray(body.input) && result.vectors.length !== body.input.length) {
      throw new Error(`向量数量不匹配：发送 ${body.input.length} 条文本，收到 ${result.vectors.length} 条向量`)
    }
    if (sessionContext?.onResult) sessionContext.onResult(result)
    else onChunk(JSON.stringify(result.raw, null, 2))
    return
  }

  if (!response.body) throw new Error('上游响应缺少响应体')
  if (sessionContext?.probe || sessionContext?.onTelemetry) {
    await readMeasuredTestStream(response, apiType, started, onChunk, sessionContext)
    return
  }
  if (sessionContext?.requireComplete) {
    await readCompleteTestStream(response, apiType, onChunk, sessionContext)
    return
  }
  await readTestStream(response.body, apiType, onChunk, sessionContext)
}

export function buildTestRequest(
  apiType: ApiTab,
  selectedModel: string,
  message: string,
  metadata: Record<string, string | number>,
  sessionId: string,
  sessionContext?: TestChannelContext
): { endpoint: string; body: Record<string, unknown> } {
  let endpoint = ''
  let body: Record<string, unknown> = {}
  switch (apiType) {
    case 'messages':
      endpoint = '/v1/messages'
      body = {
        model: selectedModel,
        max_tokens: 8192,
        messages: [{ role: 'user', content: message }],
        metadata,
        stream: true
      }
      break
    case 'responses':
      endpoint = '/v1/responses'
      body = { model: selectedModel, input: message, metadata, stream: true }
      if (sessionContext?.responseId) body.previous_response_id = sessionContext.responseId
      break
    case 'gemini':
      endpoint = `/v1beta/models/${encodeURIComponent(selectedModel.replace(/^models\//, ''))}:streamGenerateContent`
      body = { contents: [{ role: 'user', parts: [{ text: message }] }], metadata }
      if (sessionContext?.interactionId) body.previous_interaction_id = sessionContext.interactionId
      break
    case 'chat':
      endpoint = '/v1/chat/completions'
      body = {
        model: selectedModel,
        messages: [{ role: 'user', content: message }],
        metadata,
        user: sessionId,
        stream: true
      }
      break
    case 'images':
      endpoint = '/v1/images/generations'
      body = buildSpecialTestBody(apiType, selectedModel, message, metadata, sessionContext)
      break
    case 'embeddings':
      endpoint = '/v1/embeddings'
      body = buildSpecialTestBody(apiType, selectedModel, message, metadata, sessionContext)
      break
    case 'decisions':
      endpoint = '/v1/decisions'
      body = buildSpecialTestBody(apiType, selectedModel, message, metadata, sessionContext)
      break
  }
  return { endpoint, body }
}

export async function readCompleteTestStream(
  response: Response,
  apiType: ApiTab,
  onChunk: (_chunk: string) => void,
  sessionContext?: TestChannelContext
): Promise<void> {
  // 只接受协议正常终态：截断、拒绝、工具调用和上游错误都不能当成回答。
  let complete = false
  let sawText = false
  const send = (text: string) => {
    if (!text) return
    sawText = true
    onChunk(text)
  }
  const errorMessage = (value: unknown): string => {
    const row = rowOf(value)
    const error = rowOf(row.error)
    return String(error.message ?? row.message ?? row.error ?? '模型返回错误')
  }
  await readSSEStream<Record<string, unknown>>(response, row => {
    if (!row || typeof row !== 'object') return
    // 三个对话协议的流错误事件形状不同，但都带 error 或 type=error。
    if (row.error || row.type === 'error') throw new Error(errorMessage(row))
    if (apiType === 'messages') {
      const delta = rowOf(row.delta)
      if (row.type === 'content_block_start') {
        const block = rowOf(row.content_block)
        if (block.type === 'tool_use' || block.type === 'server_tool_use') throw new Error('模型返回了工具调用而非作答')
        if (block.type === 'refusal') throw new Error('模型拒绝了作答')
        send(textOfContent(block.text))
      }
      if (row.type === 'content_block_delta' && delta.type === 'text_delta') send(typeof delta.text === 'string' ? delta.text : '')
      if (row.type === 'message_delta' && delta.stop_reason != null) {
        const reason = String(delta.stop_reason)
        if (reason !== 'end_turn' && reason !== 'stop_sequence') throw new Error(`模型未正常结束（${reason}），已接收内容仅作为草稿`)
      }
      if (row.type === 'message_stop') complete = true
      return
    }
    if (apiType === 'responses') {
      if (row.type === 'response.failed' || row.type === 'response.incomplete') throw new Error(errorMessage(rowOf(row.response).error ?? row))
      if (row.type === 'response.refusal.delta' || row.type === 'response.refusal.done') throw new Error('模型拒绝了作答')
      if (row.type === 'response.output_text.delta' && typeof row.delta === 'string') send(row.delta)
      if (row.type === 'response.completed') {
        const result = rowOf(row.response)
        if (result.error) throw new Error(errorMessage(result))
        if (typeof result.status === 'string' && result.status !== 'completed') throw new Error(`模型未正常结束（${result.status}），已接收内容仅作为草稿`)
        const output = Array.isArray(result.output) ? result.output : []
        const refused = output.some(item => {
          const value = rowOf(item)
          if (value.type !== 'message' || !Array.isArray(value.content)) return false
          return value.content.some(part => rowOf(part).type === 'refusal')
        })
        if (refused) throw new Error('模型拒绝了作答')
        if (!sawText && typeof result.output_text === 'string') send(result.output_text)
        if (typeof result.id === 'string') {
          sessionContext?.onResponseId?.(result.id)
          sessionContext?.onInteractionId?.(result.id)
        }
        complete = true
      }
      return
    }
    if (apiType === 'gemini') {
      if (rowOf(row.promptFeedback).blockReason) throw new Error('模型拒绝了作答')
      if (typeof row.id === 'string') sessionContext?.onInteractionId?.(row.id)
      const candidate = firstOf(row.candidates)
      const parts = rowOf(candidate.content).parts
      if (Array.isArray(parts)) {
        if (parts.some(part => rowOf(part).functionCall)) throw new Error('模型返回了工具调用而非作答')
        send(parts.map(part => {
          const value = rowOf(part)
          return value.thought === true || value.type === 'thinking' ? '' : typeof value.text === 'string' ? value.text : ''
        }).join(''))
      }
      if (candidate.finishReason != null) {
        const reason = String(candidate.finishReason)
        if (reason !== 'STOP') throw new Error(`模型未正常结束（${reason}），已接收内容仅作为草稿`)
        complete = true
      }
      return
    }
    if (apiType === 'chat') {
      const choice = firstOf(row.choices)
      const message = rowOf(choice.delta ?? choice.message)
      if (message.refusal || message.tool_calls) throw new Error('模型拒绝了作答或返回了工具调用')
      send(textOfContent(message.content))
      if (choice.finish_reason != null) {
        const reason = String(choice.finish_reason)
        if (reason !== 'stop') throw new Error(`模型未正常结束（${reason}），已接收内容仅作为草稿`)
        complete = true
      }
    }
  }, { signal: sessionContext?.signal })
  // [DONE] 只是分隔符，不能代替 finish_reason；缺少终止原因按截断处理。
  if (!complete) throw new Error('响应缺少正常结束标记，已接收内容仅作为草稿')
  if (!sawText) throw new Error('模型没有返回任何文本')
}

function rowOf(value: unknown): Record<string, unknown> {
  return value && typeof value === 'object' && !Array.isArray(value) ? value as Record<string, unknown> : {}
}

function firstOf(value: unknown): Record<string, unknown> {
  return rowOf(Array.isArray(value) ? value[0] : undefined)
}

function textOfContent(value: unknown): string {
  if (typeof value === 'string') return value
  if (!Array.isArray(value)) return ''
  return value.map(part => {
    const item = rowOf(part)
    return item.thought === true || item.type === 'thinking' ? '' : typeof item.text === 'string' ? item.text : ''
  }).join('')
}

async function readTestStream(
  stream: ReadableStream<Uint8Array>,
  apiType: ApiTab,
  onChunk: (_chunk: string) => void,
  sessionContext?: TestChannelContext
): Promise<void> {
  const reader = stream.getReader()
  const decoder = new TextDecoder()
  let buffer = ''
  const processLine = (line: string) => handleStreamLine(line, apiType, onChunk, sessionContext)
  try {
    while (true) {
      const { done, value } = await reader.read()
      if (done) break
      buffer += decoder.decode(value, { stream: true })
      const lines = buffer.split('\n')
      buffer = lines.pop() || ''
      lines.forEach(processLine)
    }
    buffer += decoder.decode()
    if (buffer) processLine(buffer)
  } finally {
    reader.releaseLock()
  }
}

function handleStreamLine(
  line: string,
  apiType: ApiTab,
  onChunk: (_chunk: string) => void,
  sessionContext?: TestChannelContext
) {
  if (!line.trim() || !line.startsWith('data:')) return
  const data = line.slice(5).trim()
  if (data === '[DONE]') return
  // SSE 事件载荷：各协议字段并集，按 apiType 取各自关心的字段。
  let parsed: {
    type?: string
    delta?: { text?: string }
    response?: { id?: string }
    id?: string
    candidates?: Array<{ content?: { parts?: Array<{ text?: string }> } }>
    choices?: Array<{ delta?: { content?: string } }>
    completion?: string
  }
  try {
    parsed = JSON.parse(data)
  } catch {
    return
  }
  if (apiType === 'responses' && parsed.type === 'response.completed' && parsed.response?.id) {
    sessionContext?.onResponseId?.(parsed.response.id)
    sessionContext?.onInteractionId?.(parsed.response.id)
  }
  if (apiType === 'gemini' && parsed.id) sessionContext?.onInteractionId?.(parsed.id)
  const content =
    apiType === 'messages'
      ? parsed.delta?.text
      : apiType === 'responses'
        ? parsed.type === 'response.output_text.delta'
          ? parsed.delta
          : parsed.completion
        : apiType === 'gemini'
          ? parsed.candidates?.[0]?.content?.parts?.[0]?.text
          : parsed.choices?.[0]?.delta?.content
  if (typeof content === 'string' && content) onChunk(content)
}

/**
 * 测试渠道连通性（旧版接口，使用默认模型，支持多轮会话）
 * 委托给 testChannelWithModel 实现
 */
export const testChannel = async (
  apiType: ApiTab,
  channelId: string,
  message: string,
  onChunk: (_chunk: string) => void,
  sessionContext?: TestChannelContext
): Promise<void> => {
  return testChannelWithModel(apiType, channelId, undefined, message, onChunk, sessionContext)
}
