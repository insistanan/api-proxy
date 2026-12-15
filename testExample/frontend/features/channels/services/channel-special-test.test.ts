import { describe, expect, it } from 'vitest'
import {
  buildSpecialTestBody,
  parseSpecialTestResult,
  specialTestDefaults
} from '@/features/channels/services/channel-special-test'

const metadata = { channel_index: 3, purpose: 'quick_test' }

describe('协议专用快捷测试', () => {
  it('生图使用提示词，支持 URL 和 base64 图片', () => {
    expect(buildSpecialTestBody('images', 'image-model', specialTestDefaults.images, metadata)).toEqual({
      model: 'image-model',
      prompt: specialTestDefaults.images,
      n: 1,
      stream: false,
      metadata
    })
    expect(
      parseSpecialTestResult('images', { data: [{ url: 'https://example.com/cat.png', revised_prompt: 'cat' }] })
    ).toMatchObject({
      kind: 'images',
      images: [{ src: 'https://example.com/cat.png', prompt: 'cat' }]
    })
    expect(parseSpecialTestResult('images', { data: [{ b64_json: 'iVBORw0KGgoAAAANSUhEUg==' }] })).toMatchObject({
      images: [{ src: 'data:image/png;base64,iVBORw0KGgoAAAANSUhEUg==' }]
    })
    expect(parseSpecialTestResult('images', { output_format: 'svg', data: [{ b64_json: 'PHN2Zy8+' }] })).toMatchObject({
      images: [{ src: 'data:image/svg+xml;base64,PHN2Zy8+' }]
    })
  })

  it('向量输入按行拆分，按索引排序并计算前两条文本相似度', () => {
    expect(buildSpecialTestBody('embeddings', 'embed-model', '第一条\n\n 第二条 ', metadata)).toEqual({
      model: 'embed-model',
      input: ['第一条', '第二条'],
      encoding_format: 'float',
      metadata
    })
    const result = parseSpecialTestResult('embeddings', {
      data: [
        { index: 1, embedding: [0.6, 0.8] },
        { index: 0, embedding: [1, 0] }
      ]
    })
    expect(result).toMatchObject({
      kind: 'embeddings',
      vectors: [
        { index: 0, values: [1, 0] },
        { index: 1, values: [0.6, 0.8] }
      ]
    })
    if (result.kind !== 'embeddings') throw new Error('结果类型错误')
    expect(result.similarity).toBeCloseTo(0.6)
    expect(
      parseSpecialTestResult('embeddings', {
        data: [
          { index: 0, embedding: [0, 0] },
          { index: 1, embedding: [1, 0] }
        ]
      })
    ).toMatchObject({ similarity: undefined })
  })

  it('决策发送 state 和具名选择题，答案必须匹配给定选项', () => {
    const options = { decisionQuestion: '是否允许？', decisionCriteria: '{"allow":"允许","block":"阻止"}' }
    expect(buildSpecialTestBody('decisions', 'decision-model', '{"message":"hello"}', metadata, options)).toEqual({
      model: 'decision-model',
      state: { message: 'hello' },
      metadata,
      questions: { result: { type: 'choice', instructions: '是否允许？', criteria: { allow: '允许', block: '阻止' } } }
    })
    expect(
      parseSpecialTestResult('decisions', { answers: { result: { type: 'choice', choice: 'allow' } } }, options)
    ).toMatchObject({
      kind: 'decisions',
      choice: 'allow',
      label: '允许'
    })
    expect(() =>
      parseSpecialTestResult('decisions', { answers: { result: { type: 'choice', choice: 'toString' } } }, options)
    ).toThrow('决策答案无效')
    expect(() =>
      buildSpecialTestBody('decisions', 'm', '{}', metadata, { ...options, decisionCriteria: '{"allow":"允许"}' })
    ).toThrow('至少包含两个')
    expect(() => buildSpecialTestBody('decisions', 'm', 'plain text', metadata)).toThrow('JSON 对象')
  })

  it.each([
    ['images', { data: [] }, '未返回生成图片'],
    ['images', { data: [{ url: 'javascript:alert(1)' }] }, '图片缺少'],
    ['images', { data: [{ b64_json: 'aGVsbG8=' }] }, '无法识别图片格式'],
    ['embeddings', { data: [{ index: 0, embedding: [] }] }, '向量格式无效'],
    ['embeddings', { data: [{ index: 0, embedding: ['wrong'] }] }, '向量格式无效'],
    [
      'embeddings',
      {
        data: [
          { index: 0, embedding: [1] },
          { index: 1, embedding: [1, 2] }
        ]
      },
      '维度不一致'
    ],
    ['embeddings', { data: [{ index: 1, embedding: [1] }] }, '索引或维度不一致'],
    ['decisions', { answers: {} }, 'JSON 对象'],
    ['images', { error: { message: 'quota exceeded' } }, 'quota exceeded']
  ] as const)('%s 异常响应明确报错：%s', (protocol, response, message) => {
    expect(() => parseSpecialTestResult(protocol, response)).toThrow(message)
  })
})
