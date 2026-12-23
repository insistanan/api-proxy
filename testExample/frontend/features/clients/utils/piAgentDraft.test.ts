import { describe, expect, it } from 'vitest'
import { newProviderDraft, toEditableModel, toProviderObj } from '@/features/clients/utils/piAgentDraft'

describe('Pi 模型思考等级', () => {
  it('普通等级缺失时沿用原生默认，扩展等级须显式启用', () => {
    const model = toEditableModel({
      id: 'example',
      reasoning: true,
      thinkingLevelMap: { medium: null, high: 'strong' }
    })
    expect(model.thinkingLevels.off.enabled).toBe(true)
    expect(model.thinkingLevels.minimal.enabled).toBe(true)
    expect(model.thinkingLevels.medium.enabled).toBe(false)
    expect(model.thinkingLevels.high).toEqual({ enabled: true, value: 'strong' })
    expect(model.thinkingLevels.xhigh.enabled).toBe(false)
    expect(model.thinkingLevels.max.enabled).toBe(false)
    model.thinkingLevels.max.enabled = true
    const provider = newProviderDraft()
    provider.models.push(model)
    expect(toProviderObj(provider).models).toEqual([
      { id: 'example', reasoning: true, thinkingLevelMap: { medium: null, high: 'strong', xhigh: null, max: 'max' } }
    ])
  })
})
