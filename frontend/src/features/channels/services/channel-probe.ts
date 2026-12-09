import type { ApiTab } from '@/types'

export type ProbeKind = 'vision' | 'tools' | 'thinking'
export interface ProbeChallenge {
  kind: ProbeKind
  prompt: string
  expected: string
  image?: string
}
export interface ProbeVerdict {
  status: 'passed' | 'failed' | 'unverified'
  detail: string
}
export interface TestTelemetry {
  ttftMs: number | null
  totalMs: number
  outputTokens: number | null
  tokensPerSecond: number | null
  reasoningTokens: number | null
}
export interface ProbeEvidence {
  text: string
  thinking: string
  reasoningTokens: number | null
  calls: Array<{ name: string; arguments: string }>
}

function randomNumber(min: number, range: number) {
  const value = new Uint32Array(1)
  crypto.getRandomValues(value)
  return min + value[0] % range
}

export function createProbeChallenge(kind: ProbeKind): ProbeChallenge {
  if (kind === 'tools') {
    const expected = crypto.randomUUID()
    return { kind, expected, prompt: `请调用 probe_echo 工具，code 参数必须为 ${expected}。不要用普通文本代替工具调用。` }
  }
  if (kind === 'thinking') {
    const a = randomNumber(123, 700)
    const b = randomNumber(23, 70)
    return { kind, expected: String(a * b), prompt: `请认真思考并计算 ${a} × ${b}。最终回答只输出整数结果。` }
  }
  const expected = String(randomNumber(100000, 900000))
  const canvas = document.createElement('canvas')
  canvas.width = 320
  canvas.height = 100
  const context = canvas.getContext('2d')
  if (!context) throw new Error('浏览器无法生成视觉测试图片')
  context.fillStyle = '#ffffff'
  context.fillRect(0, 0, canvas.width, canvas.height)
  context.fillStyle = '#182536'
  context.font = 'bold 54px monospace'
  context.textAlign = 'center'
  context.fillText(expected, 160, 70)
  return { kind, expected, image: canvas.toDataURL('image/png'), prompt: '识别图片中的六位数字，只输出这六位数字。' }
}

/** 只发送图片与问题；预期答案留在本地，避免提示词泄露答案。 */
export function applyProbeRequest(api: ApiTab, body: Record<string, unknown>, probe: ProbeChallenge) {
  if (!['messages', 'chat', 'responses', 'gemini'].includes(api)) throw new Error('能力测试仅支持对话协议')
  if (probe.kind === 'vision') {
    if (!probe.image?.startsWith('data:image/png;base64,')) throw new Error('视觉测试缺少有效的 PNG 图片')
    const data = probe.image.slice('data:image/png;base64,'.length)
    if (api === 'messages') body.messages = [{ role: 'user', content: [
      { type: 'image', source: { type: 'base64', media_type: 'image/png', data } }, { type: 'text', text: probe.prompt }
    ] }]
    if (api === 'chat') body.messages = [{ role: 'user', content: [
      { type: 'text', text: probe.prompt }, { type: 'image_url', image_url: { url: probe.image } }
    ] }]
    if (api === 'responses') body.input = [{ role: 'user', content: [
      { type: 'input_text', text: probe.prompt }, { type: 'input_image', image_url: probe.image }
    ] }]
    if (api === 'gemini') body.contents = [{ role: 'user', parts: [
      { inlineData: { mimeType: 'image/png', data } }, { text: probe.prompt }
    ] }]
  }
  if (probe.kind === 'tools') {
    const name = 'probe_echo'
    const description = '提交指定的测试验证码'
    const parameters = { type: 'object', properties: { code: { type: 'string' } }, required: ['code'], additionalProperties: false }
    if (api === 'messages') {
      body.tools = [{ name, description, input_schema: parameters }]
      body.tool_choice = { type: 'auto' }
    }
    if (api === 'chat') {
      body.tools = [{ type: 'function', function: { name, description, parameters } }]
      body.tool_choice = 'auto'
    }
    if (api === 'responses') {
      body.tools = [{ type: 'function', name, description, parameters }]
      body.tool_choice = 'auto'
    }
    if (api === 'gemini') {
      body.tools = [{ functionDeclarations: [{ name, description, parameters }] }]
      body.toolConfig = { functionCallingConfig: { mode: 'AUTO' } }
    }
  }
  if (probe.kind === 'thinking') {
    if (api === 'messages') body.thinking = { type: 'enabled', budget_tokens: 2048 }
    if (api === 'chat') body.reasoning_effort = 'high'
    if (api === 'responses') body.reasoning = { effort: 'high', summary: 'auto' }
    if (api === 'gemini') body.generationConfig = { thinkingConfig: { includeThoughts: true } }
  }
}

export function evaluateProbe(probe: ProbeChallenge, evidence: ProbeEvidence): ProbeVerdict {
  if (probe.kind === 'tools') {
    if (!evidence.calls.length) return { status: 'failed', detail: '没有收到结构化工具调用；文本中提到工具不算通过。' }
    const valid = evidence.calls.length === 1 && evidence.calls.every(call => {
      if (call.name !== 'probe_echo') return false
      try {
        const args = JSON.parse(call.arguments)
        return args && typeof args === 'object' && args.code === probe.expected && Object.keys(args).length === 1
      } catch { return false }
    })
    return valid
      ? { status: 'passed', detail: '工具名和随机验证码参数均正确，结构化调用可用。' }
      : { status: 'failed', detail: '工具名、调用数量或 JSON 参数不符合要求。' }
  }
  if (evidence.calls.length) return { status: 'failed', detail: '模型返回了工具调用，未按要求作答。' }
  if (evidence.text.trim() !== probe.expected) return { status: 'failed', detail: `答案未匹配；预期 ${probe.expected}。` }
  if (probe.kind === 'vision') return { status: 'passed', detail: '正确识别了本次随机生成的图片验证码。' }
  if (evidence.thinking.trim() || (evidence.reasoningTokens ?? 0) > 0) {
    return { status: 'passed', detail: '计算正确，并收到思考内容或上游报告的思考 token 用量。' }
  }
  return { status: 'unverified', detail: '计算正确，但未收到思考内容或思考用量，暂无法验证思考能力。' }
}
