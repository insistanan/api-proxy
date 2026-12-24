import { describe, expect, it } from 'vitest'
import type { CodexCatalogModel } from '@/types'
import { formatContextWindow, mergeCodexDisplayModels } from '@/features/clients/utils/codexCatalog'

const sampleModel = (overrides: Partial<CodexCatalogModel>): CodexCatalogModel => ({
  slug: 'gpt-5.6-sol',
  displayName: 'GPT-5.6 Sol',
  description: '',
  supportsImage: true,
  supportsFast: false,
  supportsPersistent: false,
  contextWindow: 272000,
  defaultReasoningLevel: 'medium',
  reasoningLevels: ['low', 'medium', 'high'],
  supportsSearchTool: true,
  priority: 1,
  visibility: 'list',
  builtin: true,
  builtinModified: false,
  ...overrides
})

describe('Codex 模型目录工具', () => {
  it('models.json 不存在时展示动态获取的内置模型，已定制条目优先覆盖内置视图', () => {
    const builtinA = sampleModel({ slug: 'gpt-5.6-sol', contextWindow: 272000 })
    const builtinB = sampleModel({ slug: 'gpt-5.6-luna', contextWindow: 272000 })
    const custom = sampleModel({ slug: 'my-deepseek', builtin: false, contextWindow: 128000 })
    const customizedA = sampleModel({
      slug: 'gpt-5.6-sol',
      displayName: 'Custom Sol',
      contextWindow: 500000,
      builtinModified: true
    })

    expect(mergeCodexDisplayModels([], [builtinA, builtinB]).map(item => item.slug)).toEqual([
      'gpt-5.6-luna',
      'gpt-5.6-sol'
    ])

    const merged = mergeCodexDisplayModels([customizedA, custom], [builtinA, builtinB])
    expect(merged.map(item => item.slug)).toEqual(['gpt-5.6-luna', 'gpt-5.6-sol', 'my-deepseek'])
    expect(merged.find(item => item.slug === 'gpt-5.6-sol')?.contextWindow).toBe(500000)
    expect(merged.find(item => item.slug === 'gpt-5.6-sol')?.builtinModified).toBe(true)
  })

  it('按 K / M 格式化上下文窗口', () => {
    expect(formatContextWindow(200000)).toBe('200K')
    expect(formatContextWindow(1000000)).toBe('1M')
    expect(formatContextWindow(1048576)).toBe('1M')
  })
})
