// Messages / Responses / Gemini / Chat 渠道的通用自定义上游参数。键是最终上游请求体里的点号路径，
// 校验规则与后端 conversion.NormalizeExtraParams 保持一致，值类型规则复用 Images 的实现。
import { compileImagesExtraParams, type ImagesExtraParamRow } from '@/features/channels/utils/imagesExtraParams'

const reservedRoots = new Set([
  'model',
  'stream',
  'stream_options',
  'messages',
  'input',
  'contents',
  'system',
  'systemInstruction',
  'system_instruction',
  'tools',
  'previous_response_id'
])

export function compileChannelExtraParams(rows: ImagesExtraParamRow[]): {
  params: Record<string, string>
  error: string
} {
  const compiled = compileImagesExtraParams(rows, validateKey)
  if (compiled.error) return compiled
  const { params } = compiled
  const keys = Object.keys(params).sort()
  for (const [index, key] of keys.entries()) {
    const nested = keys.slice(index + 1).find(other => other.startsWith(`${key}.`))
    if (nested) return { params: {}, error: `自定义参数 ${key} 与 ${nested} 互相包含，请只保留一个` }
  }
  return { params, error: '' }
}

function validateKey(key: string): string {
  if (!key) return '自定义参数名不能为空'
  if (/[\r\n\\*?#|@]/.test(key)) return `自定义参数名 ${key} 不能包含换行或 \\ * ? # | @`
  const segments = key.split('.')
  if (segments.some(segment => !segment.trim() || segment !== segment.trim()))
    return `自定义参数名 ${key} 含有空的路径段`
  if (reservedRoots.has(segments[0])) return `自定义参数不能使用保留字段 ${segments[0]}`
  return ''
}
