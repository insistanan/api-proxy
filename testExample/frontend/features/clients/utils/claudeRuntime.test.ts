import { describe, expect, it } from 'vitest'
import { claudeWindowError, compactEstimate, proxyPreset, runtimeChanges } from '@/features/clients/utils/claudeRuntime'
import type { ClaudeCodeRuntime } from '@/types'

const runtime: ClaudeCodeRuntime = {
  model: 'opus[1m]',
  subagentModel: 'haiku',
  effortLevel: 'medium',
  maxContextTokens: '',
  autoCompactWindow: '160000',
  autoCompactPercent: '',
  disable1M: false,
  disableTraffic: false,
  disableTelemetry: true,
  disableErrors: false,
  disableFeedback: false,
  disableSurvey: false,
  disableMarketplace: false,
  disableTitle: false,
  disableSuggestions: false,
  disableAttribution: false
}

describe('Claude Code 运行设置', () => {
  it('精简预设只修改草稿，清理 1M 声明并保留模型、推理与独立隐私偏好', () => {
    const models = [{ family: 'opus', model: 'proxy[1M]', name: 'Proxy', supports1M: true }]
    const draft = proxyPreset(runtime, models)
    expect(draft.models).toEqual([{ family: 'opus', model: 'proxy', name: 'Proxy', supports1M: false }])
    expect(models[0]?.supports1M).toBe(true)
    expect(claudeWindowError(draft.runtime, draft.models)).toBe('')
    expect(runtimeChanges(runtime, draft.runtime)).toEqual({
      model: 'opus',
      maxContextTokens: '200000',
      autoCompactWindow: '',
      autoCompactPercent: '85',
      disable1M: true,
      disableTraffic: true,
      disableMarketplace: true,
      disableTitle: true,
      disableSuggestions: true
    })
    expect(runtimeChanges(draft.runtime, runtime)).toMatchObject({ disableTraffic: false, maxContextTokens: '' })
  })

  it.each(['0', '-1', '101', '85%', '85.5'])('拒绝无效的压缩比例 %s', autoCompactPercent => {
    const draft = proxyPreset(runtime, [])
    expect(claudeWindowError({ ...draft.runtime, autoCompactPercent }, [])).not.toBe('')
  })

  it('预估随上下文和比例变化，不写入固定窗口', () => {
    const draft = proxyPreset(runtime, []).runtime
    expect(compactEstimate(draft)).toBe(170000)
    const larger = { ...draft, disable1M: false, maxContextTokens: '256000' }
    expect(compactEstimate(larger)).toBe(217600)
    expect(runtimeChanges(draft, larger)).toEqual({ disable1M: false, maxContextTokens: '256000' })
    expect(compactEstimate({ ...larger, autoCompactPercent: '75' })).toBe(192000)
    expect(compactEstimate({ ...larger, nativeCompactWindow: true })).toBeNull()
    expect(compactEstimate({ ...larger, maxContextTokens: '' })).toBeNull()
    expect(runtimeChanges(runtime, { ...runtime, autoCompactWindow: '' })).toEqual({
      autoCompactWindow: '',
      autoCompactPercent: ''
    })
  })

  it('检查高优先级模型覆盖与已勾选的模型族', () => {
    const draft = { ...runtime, model: 'opus', maxContextTokens: '256000', autoCompactWindow: '200k' }
    expect(claudeWindowError(draft, [])).toBe('')
    expect(claudeWindowError(draft, [], 'other[1M]')).toContain('ANTHROPIC_MODEL')
    expect(claudeWindowError(draft, [{ family: 'opus', model: 'gateway', name: '', supports1M: true }])).toContain(
      '冲突'
    )
  })
})
