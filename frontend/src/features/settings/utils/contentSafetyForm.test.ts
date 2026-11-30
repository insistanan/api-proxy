import { describe, expect, it } from 'vitest'
import { defaultContentSafety, normalizeContentSafety, validateContentSafetyForSave } from '@/features/settings/utils/contentSafetyForm'

describe('内容安全总开关', () => {
  it('默认关闭，与处置模式分开保存', () => {
    const settings = defaultContentSafety()
    expect(settings.enabled).toBe(false)
    settings.sensitiveData.mode = 'mask'
    expect(normalizeContentSafety(settings).enabled).toBe(false)
  })

  it('关闭后保留规则，重新开启不丢失草稿', () => {
    const settings = defaultContentSafety()
    settings.enabled = true
    settings.sensitiveData.mode = 'mask'
    settings.dangerousCmd.enabled = true
    settings.dangerousCmd.enabledRules = ['destructive']
    settings.dangerousCmd.aiGate.enabled = true
    const configured = normalizeContentSafety(settings)
    configured.enabled = false
    const disabled = normalizeContentSafety(configured)
    expect(disabled.enabled).toBe(false)
    expect(disabled.dangerousCmd).toEqual(settings.dangerousCmd)
    expect(disabled.sensitiveData.mode).toBe('mask')
    disabled.enabled = true
    expect(normalizeContentSafety(disabled)).toEqual({ ...configured, enabled: true })
  })

  it('关闭总开关可保留未完成的草稿；启用时先提示缺少的规则，再提示闸门依赖', () => {
    const settings = defaultContentSafety()
    settings.credential.enabled = true
    settings.dangerousCmd.aiGate.enabled = true

    expect(validateContentSafetyForSave(settings)).toBeNull()
    settings.enabled = true
    expect(validateContentSafetyForSave(settings)).toBe('凭据保护已启用，但未选择任何规则')
    settings.credential.enabled = false
    expect(validateContentSafetyForSave(settings)).toBe('危险命令 AI 闸门依赖危险命令检测：请先启用危险命令检测')
  })
})
