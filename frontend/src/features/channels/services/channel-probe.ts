import type { ApiTab } from '@/types'

export type ProbeKind = 'vision' | 'tools' | 'thinking'
export interface ProbeTool {
  name: string
  description: string
  parameters: Record<string, unknown>
}
/** 视觉题：比较 A、B 两组圆点，正确答案为圆点更多的一组。 */
export interface VisionProbe {
  kind: 'vision'
  prompt: string
  expected: 'A' | 'B'
  image: string
}
/** 工具题：按随机工单号与优先级校验结构化调用。 */
export interface ToolsProbe {
  kind: 'tools'
  prompt: string
  tool: ProbeTool
  expected: Record<string, string | number>
}
/** 思考题：已知乘加结果反推原数。 */
export interface ThinkingProbe {
  kind: 'thinking'
  prompt: string
  expected: string
}
export type ProbeChallenge = VisionProbe | ToolsProbe | ThinkingProbe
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

function visionProbe(): VisionProbe {
  const canvas = document.createElement('canvas')
  canvas.width = 360
  canvas.height = 170
  const context = canvas.getContext('2d')
  if (!context) throw new Error('浏览器无法生成视觉测试图片')
  // 两组圆点数量随机且差距不小于 2，避免肉眼难以分辨。
  const fewer = randomNumber(3, 5)
  const more = randomNumber(fewer + 2, 4)
  const expected = randomNumber(0, 2) === 0 ? 'A' : 'B'
  const [countA, countB] = expected === 'A' ? [more, fewer] : [fewer, more]
  context.fillStyle = '#ffffff'
  context.fillRect(0, 0, canvas.width, canvas.height)
  context.fillStyle = '#cbd5e1'
  context.fillRect(179, 20, 2, 130)
  const drawGroup = (label: string, count: number, left: number) => {
    context.textAlign = 'center'
    context.fillStyle = '#182536'
    context.font = 'bold 20px sans-serif'
    context.fillText(label, left + 68, 36)
    context.fillStyle = '#1d4ed8'
    for (let index = 0; index < count; index += 1) {
      context.beginPath()
      context.arc(left + 22 + index % 3 * 34, 68 + Math.floor(index / 3) * 26, 9, 0, Math.PI * 2)
      context.fill()
    }
  }
  drawGroup('A', countA, 22)
  drawGroup('B', countB, 202)
  return {
    kind: 'vision',
    expected,
    image: canvas.toDataURL('image/png'),
    prompt: '图片中是 A、B 两组圆点，哪一组更多？只输出字母 A 或 B。'
  }
}

function toolsProbe(): ToolsProbe {
  const title = `T-${crypto.randomUUID().slice(0, 8).toUpperCase()}`
  const priority = randomNumber(1, 5)
  return {
    kind: 'tools',
    expected: { title, priority },
    prompt: `请调用 create_ticket 工具创建测试工单：title 必须为 ${title}，priority 必须为 ${priority}。不要用普通文本代替工具调用。`,
    tool: {
      name: 'create_ticket',
      description: '创建一条本地测试工单',
      parameters: {
        type: 'object',
        properties: { title: { type: 'string' }, priority: { type: 'integer' } },
        required: ['title', 'priority'],
        additionalProperties: false
      }
    }
  }
}

function thinkingProbe(): ThinkingProbe {
  const factor = randomNumber(3, 7)
  const answer = randomNumber(4, 16)
  const offset = randomNumber(11, 30)
  return {
    kind: 'thinking',
    expected: String(answer),
    prompt: `某数乘以 ${factor} 再加上 ${offset} 等于 ${factor * answer + offset}，求这个数。最终回答只输出整数结果。`
  }
}

export function createProbeChallenge(kind: ProbeKind): ProbeChallenge {
  if (kind === 'tools') return toolsProbe()
  if (kind === 'thinking') return thinkingProbe()
  return visionProbe()
}

/** 只发送图片与问题；预期答案留在本地，避免提示词泄露答案。 */
export function applyProbeRequest(api: ApiTab, body: Record<string, unknown>, probe: ProbeChallenge) {
  if (!['messages', 'chat', 'responses', 'gemini'].includes(api)) throw new Error('能力测试仅支持对话协议')
  if (probe.kind === 'vision') {
    if (!probe.image.startsWith('data:image/png;base64,')) throw new Error('视觉测试缺少有效的 PNG 图片')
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
    const { name, description, parameters } = probe.tool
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

function matchesTool(probe: ToolsProbe, call: ProbeEvidence['calls'][number]) {
  if (call.name !== probe.tool.name) return false
  let args: unknown
  try {
    args = JSON.parse(call.arguments)
  } catch {
    return false
  }
  if (!args || typeof args !== 'object' || Array.isArray(args)) return false
  const values = args as Record<string, unknown>
  const expected = Object.entries(probe.expected)
  return Object.keys(values).length === expected.length && expected.every(([key, value]) => values[key] === value)
}

export function evaluateProbe(probe: ProbeChallenge, evidence: ProbeEvidence): ProbeVerdict {
  if (probe.kind === 'tools') {
    if (!evidence.calls.length) return { status: 'failed', detail: '没有收到结构化工具调用；文本中提到工具不算通过。' }
    const valid = evidence.calls.length === 1 && evidence.calls.every(call => matchesTool(probe, call))
    return valid
      ? { status: 'passed', detail: '工具名与随机参数均正确，结构化调用可用。' }
      : { status: 'failed', detail: '工具名、调用数量或 JSON 参数不符合要求。' }
  }
  if (evidence.calls.length) return { status: 'failed', detail: '模型返回了工具调用，未按要求作答。' }
  if (evidence.text.trim() !== probe.expected) return { status: 'failed', detail: `答案未匹配；预期 ${probe.expected}。` }
  if (probe.kind === 'vision') return { status: 'passed', detail: '正确比较了本次随机生成的圆点数量。' }
  if (evidence.thinking.trim() || (evidence.reasoningTokens ?? 0) > 0) {
    return { status: 'passed', detail: '计算正确，并收到思考内容或上游报告的思考 token 用量。' }
  }
  return { status: 'unverified', detail: '计算正确，但未收到思考内容或思考用量，暂无法验证思考能力。' }
}
