import { expect, it } from 'vitest'
import {
  reorderModelMappingSources,
  reorderModelMappingTargets,
  type ModelMappingDraft
} from '@/features/channels/utils/modelMappingState'

it('拖动备选保留渠道和默认优先级，拖动源规则只改变显式优先级', () => {
  const draft: ModelMappingDraft = {
    modelMapping: { a: ['a1', 'a2'], b: ['b1'] },
    modelMappingOrder: [],
    modelMappingChannels: { a: { a2: 'other' } }
  }
  const targets = reorderModelMappingTargets(draft, 'a', ['a2', 'a1'])
  expect(targets.modelMapping.a).toEqual(['a2', 'a1'])
  expect(targets.modelMappingOrder).toEqual([])
  const next = reorderModelMappingSources(targets, ['b', 'a'])
  expect(next.modelMappingOrder).toEqual(['b', 'a'])
  expect(next.modelMappingChannels.a.a2).toBe('other')
  expect(next.modelMapping.a).toEqual(['a2', 'a1'])
  expect(draft.modelMapping.a).toEqual(['a1', 'a2'])
})
