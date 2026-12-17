import { describe, expect, it } from 'vitest'
import {
  defaultContentSafety,
  normalizeContentSafety,
  validateAllowlistForSave,
  validateAllowlistItem,
  validateContentSafetyForSave
} from '@/features/settings/utils/contentSafetyForm'
import type { ContentSafetySettings } from '@/types'

describe('内容安全草稿', () => {
  it('只有缺失的范围使用默认值，显式 all 保留', () => {
    const settings = defaultContentSafety()
    expect(settings.sensitiveInfo.ipMaskScope).toBe('public')
    Reflect.deleteProperty(settings.sensitiveInfo, 'ipMaskScope')
    expect(normalizeContentSafety(settings).sensitiveInfo.ipMaskScope).toBe('public')
    settings.sensitiveInfo.ipMaskScope = 'all'
    expect(normalizeContentSafety(settings).sensitiveInfo.ipMaskScope).toBe('all')
  })

  it.each(['', 'future'])('保留关闭时的未知处置和范围 %s，开启时提示修正', value => {
    const settings = defaultContentSafety()
    Reflect.set(settings.sensitiveInfo, 'ipMaskScope', value)
    Reflect.set(settings.sensitiveData, 'mode', value)
    const draft = normalizeContentSafety(normalizeContentSafety(settings))
    expect(draft.sensitiveInfo.ipMaskScope).toBe(value)
    expect(draft.sensitiveData.mode).toBe(value)
    expect(validateContentSafetyForSave(draft)).toBeNull()
    draft.enabled = true
    expect(validateContentSafetyForSave(draft)).toContain('处置')
    draft.sensitiveData.mode = 'block'
    expect(validateContentSafetyForSave(draft)).toContain('IP 掩码范围')
  })
})

describe('放行列表精确值与通配模式的校验与规范化', () => {
  it('单条校验区分精确值与通配模式，且通配模式不允许仅填星号', () => {
    expect(validateAllowlistItem('', 'exact')).toBe('放行条目不能为空或纯空白')
    expect(validateAllowlistItem('   ', 'exact')).toBe('放行条目不能为空或纯空白')
    // 精确值中的 '*' 视为普通字符，允许包含也允许单独使用。
    expect(validateAllowlistItem('sk-demo-*', 'exact')).toBeNull()
    expect(validateAllowlistItem('*', 'exact')).toBeNull()
    // 通配模式必须含 '*'，但不能只有星号。
    expect(validateAllowlistItem('sk-demo-1', 'wildcard')).toBe('通配模式必须包含 * 通配符')
    expect(validateAllowlistItem('*', 'wildcard')).toBe("通配模式不能仅包含通配符 '*'")
    expect(validateAllowlistItem('**', 'wildcard')).toBe("通配模式不能仅包含通配符 '*'")
    expect(validateAllowlistItem('sk-demo-*', 'wildcard')).toBeNull()
    // 单条长度上限与后端保持一致。
    expect(validateAllowlistItem('a'.repeat(256), 'exact')).toBeNull()
    expect(validateAllowlistItem('a'.repeat(257), 'exact')).toContain('256')
  })

  it('整表校验按位置定位且不回显条目原文', () => {
    expect(validateAllowlistForSave({ enabled: true, entries: ['a', 'a'], patterns: [] })).toBe(
      '第 2 条精确放行值与先前条目重复'
    )
    expect(validateAllowlistForSave({ enabled: true, entries: ['sk-*'], patterns: ['sk-*', 'sk-*'] })).toBe(
      '第 2 条通配模式与先前条目重复'
    )
    // 精确值与通配模式同名不算重复（语义不同）。
    expect(validateAllowlistForSave({ enabled: true, entries: ['sk-*'], patterns: ['sk-*'] })).toBeNull()
    const tooMany = Array.from({ length: 1001 }, (_, i) => `v${i}`)
    expect(validateAllowlistForSave({ enabled: true, entries: tooMany, patterns: [] })).toContain('最多 1000 条')
  })

  it('保存前校验在总开关启用时纳入放行列表，关闭时允许保留草稿', () => {
    const draft = defaultContentSafety()
    draft.enabled = true
    draft.allowlist.enabled = true
    draft.allowlist.patterns = ['no-star']
    expect(validateContentSafetyForSave(draft)).toContain('通配模式')

    draft.allowlist.enabled = false
    expect(validateContentSafetyForSave(draft)).toBeNull()
    draft.allowlist.enabled = true
    expect(validateContentSafetyForSave(draft)).toContain('通配模式')
    draft.enabled = false
    expect(validateContentSafetyForSave(draft)).toBeNull()
  })

  it('清空精确条目后重读空列表不会重新填入默认值', () => {
    const settings = defaultContentSafety()
    Reflect.set(settings.allowlist, 'entries', null)
    settings.allowlist.patterns = ['example-*']
    const draft = normalizeContentSafety(settings)
    expect(draft.allowlist).toEqual({ enabled: true, entries: [], patterns: ['example-*'] })
    expect(normalizeContentSafety(draft).allowlist).toEqual(draft.allowlist)
    Reflect.deleteProperty(settings, 'allowlist')
    expect(normalizeContentSafety(settings).allowlist).toEqual(defaultContentSafety().allowlist)
  })

  it('规范化补齐 patterns 字段并保留精确值', () => {
    const defaults = defaultContentSafety()
    expect(defaults.allowlist.patterns).toEqual([])

    const normalized = normalizeContentSafety({
      ...defaults,
      allowlist: { enabled: true, entries: ['127.0.0.1'], patterns: ['sk-demo-*'] }
    })
    expect(normalized.allowlist.entries).toEqual(['127.0.0.1'])
    expect(normalized.allowlist.patterns).toEqual(['sk-demo-*'])

    // 旧配置没有 patterns 字段时补空数组，不影响旧条目。
    const legacy = normalizeContentSafety({
      ...defaults,
      allowlist: { enabled: true, entries: ['sk-old-*'] } as ContentSafetySettings['allowlist']
    })
    expect(legacy.allowlist.entries).toEqual(['sk-old-*'])
    expect(legacy.allowlist.patterns).toEqual([])
  })
})
