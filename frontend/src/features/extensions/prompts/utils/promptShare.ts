import type { SharedPrompt } from '@/types/prompt-library'

export const MAX_PACKAGE_BYTES = 8 * 1024 * 1024
export const MAX_PROMPTS = 200
export const SHARE_PREFIX = 'APXP1.'
const bytes = (text: string) => new TextEncoder().encode(text).byteLength
const record = (value: unknown): value is Record<string, unknown> =>
  !!value && typeof value === 'object' && !Array.isArray(value)

export function validatePrompt(value: unknown): SharedPrompt {
  if (
    !record(value) ||
    typeof value.title !== 'string' ||
    typeof value.content !== 'string' ||
    !Array.isArray(value.tags)
  )
    throw new Error('每条提示词须包含 title、content 和 tags')
  const title = value.title.trim(),
    content = value.content
  if (!title || [...title].length > 200 || /[\r\n\0]/.test(title))
    throw new Error('标题须为 1–200 个字符且不能含换行或空字符')
  if (!content.trim() || bytes(content) > 64 * 1024 || /\0/.test(content))
    throw new Error('正文不能为空、包含空字符或超过 64 KiB')
  if (value.tags.length > 20) throw new Error('每条提示词最多 20 个标签')
  const tags = value.tags.map(tag => {
    if (typeof tag !== 'string' || !tag.trim() || [...tag.trim()].length > 40 || /[\r\n\0]/.test(tag))
      throw new Error('标签须为 1–40 个字符且不能含换行或空字符')
    return tag.trim()
  })
  return { title, content, tags: [...new Set(tags)] }
}

export function packageJson(prompts: SharedPrompt[]): string {
  if (!prompts.length || prompts.length > MAX_PROMPTS) throw new Error('每个分享包须包含 1–200 条提示词，请分批分享')
  const text = JSON.stringify(
    { format: 'api-proxy.prompts', version: 1, prompts: prompts.map(validatePrompt) },
    null,
    2
  )
  if (bytes(text) > MAX_PACKAGE_BYTES) throw new Error('分享包不能超过 8 MiB，请分批分享')
  return text
}

function parsePackage(text: string): SharedPrompt[] {
  if (bytes(text) > MAX_PACKAGE_BYTES) throw new Error('分享包解压后不能超过 8 MiB')
  let value: unknown
  try {
    value = JSON.parse(text)
  } catch {
    throw new Error('分享内容不是有效的 JSON')
  }
  if (!record(value) || value.format !== 'api-proxy.prompts') throw new Error('无法识别的提示词分享格式')
  if (value.version !== 1) throw new Error('不支持此分享版本，请升级后再导入')
  if (!Array.isArray(value.prompts) || !value.prompts.length || value.prompts.length > MAX_PROMPTS)
    throw new Error('每个分享包须包含 1–200 条提示词')
  return value.prompts.map((item, i) => {
    try {
      return validatePrompt(item)
    } catch (error) {
      throw new Error(`第 ${i + 1} 条：${error instanceof Error ? error.message : String(error)}`)
    }
  })
}

async function readBounded(stream: ReadableStream<Uint8Array>): Promise<Uint8Array<ArrayBuffer>> {
  const reader = stream.getReader(),
    chunks: Uint8Array[] = []
  let size = 0
  try {
    while (true) {
      const { done, value } = await reader.read()
      if (done) break
      size += value.byteLength
      if (size > MAX_PACKAGE_BYTES) throw new Error('分享包解压后不能超过 8 MiB')
      chunks.push(value)
    }
  } finally {
    try {
      await reader.cancel()
    } finally {
      reader.releaseLock()
    }
  }
  const result = new Uint8Array(size)
  let offset = 0
  for (const chunk of chunks) {
    result.set(chunk, offset)
    offset += chunk.byteLength
  }
  return result
}

export function prepareShare(prompts: SharedPrompt[]) {
  const json = packageJson(prompts)
  return { json, encode: () => encodePackage(json) }
}

export function encodeShare(prompts: SharedPrompt[]): Promise<string> {
  return prepareShare(prompts).encode()
}

async function encodePackage(json: string): Promise<string> {
  if (!globalThis.CompressionStream) throw new Error('此浏览器不支持压缩分享码，请使用下载文件')
  const compressed = await readBounded(new Blob([json]).stream().pipeThrough(new globalThis.CompressionStream('gzip')))
  let binary = ''
  for (let i = 0; i < compressed.length; i += 8192) binary += String.fromCharCode(...compressed.subarray(i, i + 8192))
  return SHARE_PREFIX + globalThis.btoa(binary).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '')
}

export async function decodeShare(input: string): Promise<SharedPrompt[]> {
  if (input.length > MAX_PACKAGE_BYTES * 2) throw new Error('分享内容过大')
  const text = input.trim()
  if (text.startsWith('{')) return parsePackage(text)
  const compact = text.replace(/\s/g, '')
  if (!compact.startsWith(SHARE_PREFIX)) throw new Error('无法识别的分享码前缀或版本')
  const encoded = compact.slice(SHARE_PREFIX.length)
  if (!encoded || !/^[A-Za-z0-9_-]+$/.test(encoded) || encoded.length % 4 === 1)
    throw new Error('分享码的 Base64 内容已损坏')
  const binary = globalThis.atob(encoded.replace(/-/g, '+').replace(/_/g, '/'))
  const data = Uint8Array.from(binary, char => char.charCodeAt(0))
  if (!globalThis.DecompressionStream) throw new Error('此浏览器不支持解压分享码，请使用 JSON 文件')
  let output: Uint8Array<ArrayBuffer>
  try {
    output = await readBounded(new Blob([data]).stream().pipeThrough(new globalThis.DecompressionStream('gzip')))
  } catch (error) {
    throw new Error(`分享码解压失败：${error instanceof Error ? error.message : String(error)}`)
  }
  return parsePackage(new TextDecoder('utf-8', { fatal: true }).decode(output))
}

export function promptKey(prompt: SharedPrompt): string {
  return JSON.stringify([prompt.title.trim(), prompt.content])
}

export function importPreview(prompts: SharedPrompt[], existing: SharedPrompt[]) {
  const seen = new Set(existing.map(promptKey))
  return prompts.map(prompt => {
    const key = promptKey(prompt),
      duplicate = seen.has(key)
    seen.add(key)
    return { prompt, duplicate, selected: !duplicate }
  })
}

export function appendTags(prompt: SharedPrompt, tags: string[]): SharedPrompt {
  return validatePrompt({ ...prompt, tags: [...new Set([...prompt.tags, ...tags])] })
}
