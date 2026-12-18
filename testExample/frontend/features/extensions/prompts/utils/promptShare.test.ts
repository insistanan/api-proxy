// @vitest-environment node
import { describe, expect, it } from 'vitest'
import {
  appendTags,
  decodeShare,
  importPreview,
  packageJson,
  prepareShare,
  validatePrompt
} from '@/features/extensions/prompts/utils/promptShare'

const prompt = {
  title: '代码审查 🌲',
  content: '  请审查以下代码\n保持缩进：\n  中文 / emoji 🐈\n',
  tags: ['Go', '代码审查']
}

describe('提示词分享格式', () => {
  it('中文、emoji、标签和正文空白经过 JSON / gzip 分享码往返后保持一致', async () => {
    const prompts = [prompt, { ...prompt, title: '长正文', content: '中文🌲'.repeat(5000) }]
    const code = await prepareShare(prompts).encode()
    expect(code.startsWith('APXP1.')).toBe(true)
    expect(await decodeShare(code)).toEqual(prompts)
    expect(await decodeShare(code.match(/.{1,60}/g)!.join('\n '))).toEqual(prompts)
    expect(await decodeShare(packageJson(prompts))).toEqual(prompts)
  })
  it('分享只包含可移植字段', () => {
    const text = packageJson([{ ...prompt, id: 'local', pinned: true } as typeof prompt])
    expect(text).not.toContain('local')
    expect(text).not.toContain('pinned')
  })
  it.each([
    'bad',
    'APXP2.abcd',
    'APXP1.!',
    'APXP1.a',
    'APXP1.YWJj',
    '{',
    '{"format":"other"}',
    '{"format":"api-proxy.prompts","version":2}',
    '{"format":"api-proxy.prompts","version":1,"prompts":[]}'
  ])('拒绝损坏或未知格式：%s', async input => {
    await expect(decodeShare(input)).rejects.toThrow()
  })
  it('严格校验标签、正文和条目总数', () => {
    expect(() => validatePrompt({ ...prompt, tags: ['a'.repeat(41)] })).toThrow('标签')
    expect(() => validatePrompt({ ...prompt, content: '中'.repeat(22000) })).toThrow('64 KiB')
    expect(() => packageJson(Array.from({ length: 201 }, () => prompt))).toThrow('200')
    expect(() => packageJson(Array.from({ length: 200 }, () => ({ ...prompt, content: 'a'.repeat(64000) })))).toThrow(
      '8 MiB'
    )
  })
  it('超过解压上限时中断读取', async () => {
    const compressed = new Blob(['a'.repeat(8 * 1024 * 1024 + 1)])
      .stream()
      .pipeThrough(new globalThis.CompressionStream('gzip'))
    const bytes = new Uint8Array(await new Response(compressed).arrayBuffer())
    const code =
      'APXP1.' +
      globalThis
        .btoa(String.fromCharCode(...bytes))
        .replace(/\+/g, '-')
        .replace(/\//g, '_')
        .replace(/=+$/, '')
    await expect(decodeShare(code)).rejects.toThrow('8 MiB')
  })
})

describe('导入预览', () => {
  it('按标题和正文识别本地及分享包内部重复，允许同名异内容', () => {
    const preview = importPreview(
      [prompt, { ...prompt, content: '不同正文' }, { ...prompt, content: '不同正文' }],
      [prompt]
    )
    expect(preview.map(item => item.selected)).toEqual([false, true, false])
  })
  it('统一追加标签时合并去重且不修改原数据', () => {
    expect(appendTags(prompt, ['Go', '来自朋友']).tags).toEqual(['Go', '代码审查', '来自朋友'])
    expect(prompt.tags).toEqual(['Go', '代码审查'])
    expect(() =>
      appendTags(
        prompt,
        Array.from({ length: 20 }, (_, i) => `tag${i}`)
      )
    ).toThrow('20')
  })
})
