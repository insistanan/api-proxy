import type { ApiTab } from '@/types/channel'

export const specialTestDefaults = {
  images: '画一只坐在窗边晒太阳的橘猫，水彩插画，柔和的暖色光线，无文字。',
  embeddings: '小猫坐在窗边晒太阳。\n一只猫在窗旁享受阳光。\n今天下雨了，出门需要带伞。',
  decisions: '{\n  "message": "请帮我查询明天下午从北京到上海的航班。"\n}'
} as const
export const defaultDecisionQuestion = '判断 state.message 的主要意图，从给定选项中选择最符合的一项。'
export const defaultDecisionCriteria =
  '{\n  "travel": "查询航班、酒店或安排出行",\n  "weather": "查询天气或降雨情况",\n  "other": "不属于以上意图"\n}'

export interface SpecialTestOptions {
  decisionQuestion?: string
  decisionCriteria?: string
}
export type SpecialTestResult =
  | { kind: 'images'; images: Array<{ src: string; prompt?: string }>; raw: unknown }
  | { kind: 'embeddings'; vectors: Array<{ index: number; values: number[] }>; similarity?: number; raw: unknown }
  | { kind: 'decisions'; choice: string; label: string; raw: unknown }

function objectOf(value: unknown): Record<string, unknown> {
  if (!value || typeof value !== 'object' || Array.isArray(value)) throw new Error('响应必须是 JSON 对象')
  return value as Record<string, unknown>
}
function parseObject(text: string, name: string): Record<string, unknown> {
  try {
    return objectOf(JSON.parse(text))
  } catch (error) {
    throw new Error(`${name}必须是有效的 JSON 对象：${error instanceof Error ? error.message : String(error)}`)
  }
}
export function decisionCriteria(options: SpecialTestOptions): Record<string, string> {
  const criteria = parseObject(options.decisionCriteria ?? defaultDecisionCriteria, '决策选项')
  if (
    Object.keys(criteria).length < 2 ||
    Object.entries(criteria).some(([key, value]) => !key.trim() || typeof value !== 'string' || !value.trim())
  ) {
    throw new Error('决策选项至少包含两个具名选项，每个选项须填写说明')
  }
  return criteria as Record<string, string>
}
export function buildSpecialTestBody(
  apiType: ApiTab,
  model: string,
  message: string,
  metadata: Record<string, string | number>,
  options: SpecialTestOptions = {}
): Record<string, unknown> {
  if (apiType === 'images') return { model, prompt: message, n: 1, stream: false, metadata }
  if (apiType === 'embeddings') {
    const input = message
      .split('\n')
      .map(line => line.trim())
      .filter(Boolean)
    if (!input.length) throw new Error('请填写至少一条待向量化文本')
    return { model, input, encoding_format: 'float', metadata }
  }
  if (apiType === 'decisions') {
    const instructions = (options.decisionQuestion ?? defaultDecisionQuestion).trim()
    if (!instructions) throw new Error('请填写决策问题')
    return {
      model,
      state: parseObject(message, '决策输入'),
      questions: { result: { type: 'choice', instructions, criteria: decisionCriteria(options) } },
      metadata
    }
  }
  throw new Error('当前协议不支持专用测试')
}

export function parseSpecialTestResult(
  apiType: ApiTab,
  value: unknown,
  options: SpecialTestOptions = {}
): SpecialTestResult {
  const result = objectOf(value)
  if (result.error) throw new Error(`上游返回错误：${JSON.stringify(result.error)}`)
  if (apiType === 'images') {
    if (!Array.isArray(result.data) || !result.data.length) throw new Error('上游未返回生成图片')
    const images = result.data.map(value => {
      const item = objectOf(value)
      let src = typeof item.url === 'string' ? item.url : ''
      if (typeof item.b64_json === 'string' && item.b64_json) {
        const formats: Record<string, string> = {
          png: 'image/png',
          jpeg: 'image/jpeg',
          jpg: 'image/jpeg',
          webp: 'image/webp',
          gif: 'image/gif',
          svg: 'image/svg+xml'
        }
        const format = String(item.output_format ?? result.output_format ?? '')
        const data = item.b64_json
        let mime = formats[format]
        if (!mime) {
          if (data.startsWith('iVBORw0KGgo')) mime = 'image/png'
          else if (data.startsWith('/9j/')) mime = 'image/jpeg'
          else if (data.startsWith('R0lGOD')) mime = 'image/gif'
          else if (data.startsWith('UklGR')) mime = 'image/webp'
          else {
            let prefix: string
            try {
              prefix = atob(data.slice(0, 128)).trimStart()
            } catch {
              throw new Error('上游返回的图片不是有效的 base64 数据')
            }
            if (prefix.startsWith('<svg') || prefix.startsWith('<?xml')) mime = 'image/svg+xml'
            else throw new Error('无法识别图片格式，请让上游返回 output_format')
          }
        }
        src = `data:${mime};base64,${data}`
      }
      if (!/^(https?:\/\/|data:image\/(png|jpeg|webp|gif|svg\+xml);base64,)/i.test(src))
        throw new Error('图片缺少可显示的 URL 或 base64 数据')
      return { src, prompt: typeof item.revised_prompt === 'string' ? item.revised_prompt : undefined }
    })
    return { kind: 'images', images, raw: value }
  }
  if (apiType === 'embeddings') {
    if (!Array.isArray(result.data) || !result.data.length) throw new Error('上游未返回向量')
    const vectors = result.data
      .map(value => {
        const item = objectOf(value)
        if (
          !Number.isInteger(item.index) ||
          !Array.isArray(item.embedding) ||
          !item.embedding.length ||
          item.embedding.some(n => typeof n !== 'number' || !Number.isFinite(n))
        )
          throw new Error('上游向量格式无效，应返回索引及非空数值数组')
        return { index: item.index as number, values: item.embedding as number[] }
      })
      .sort((a, b) => a.index - b.index)
    if (
      new Set(vectors.map(vector => vector.index)).size !== vectors.length ||
      vectors.some((vector, index) => vector.index !== index || vector.values.length !== vectors[0].values.length)
    )
      throw new Error('返回向量的索引或维度不一致')
    let similarity: number | undefined
    if (vectors.length > 1) {
      const [a, b] = vectors.map(vector => vector.values)
      const dot = a.reduce((sum, v, i) => sum + v * b[i], 0)
      const norm = a.reduce((n, value) => Math.hypot(n, value), 0) * b.reduce((n, value) => Math.hypot(n, value), 0)
      if (norm > 0) similarity = dot / norm
    }
    return { kind: 'embeddings', vectors, similarity, raw: value }
  }
  if (apiType === 'decisions') {
    const answer = objectOf(objectOf(result.answers).result)
    const criteria = decisionCriteria(options)
    if (
      answer.type !== 'choice' ||
      typeof answer.choice !== 'string' ||
      !Object.prototype.hasOwnProperty.call(criteria, answer.choice)
    )
      throw new Error('上游决策答案无效，应返回 questions.result 对应的具名选项')
    return { kind: 'decisions', choice: answer.choice, label: criteria[answer.choice], raw: value }
  }
  throw new Error('当前协议不支持专用测试结果')
}
