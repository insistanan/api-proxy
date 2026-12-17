import { describe, expect, it } from 'vitest'
import {
  addModelMappingTarget,
  copyModelMappingDraft,
  loadModelMappingDraft,
  removeModelMappingSource,
  removeModelMappingTarget,
  reorderModelMappingSources,
  reorderModelMappingTargets,
  resolveOrderedMappingSources,
  syncModelMappingOrder
} from '@/features/channels/utils/modelMappingState'

describe('modelMappingState 规则编辑与显式顺序语义', () => {
  it('未显式指定顺序时保持空数组，仅在拖拽源规则后转为显式顺序', () => {
    const draft = loadModelMappingDraft({
      modelMapping: { demo: ['A'], 'demo-pro': ['B'] },
      modelMappingChannels: { 'demo-pro': { B: 'ch-b' } }
    })
    expect(draft.modelMappingOrder).toEqual([])
    expect(resolveOrderedMappingSources(draft.modelMappingOrder, draft.modelMapping)).toEqual(['demo', 'demo-pro'])

    // 调整目标顺序不触发显式源顺序
    const afterTargetReorder = reorderModelMappingTargets(
      addModelMappingTarget(draft, 'demo-pro', 'B2', 'ch-b2'),
      'demo-pro',
      ['B2', 'B']
    )
    expect(afterTargetReorder.modelMappingOrder).toEqual([])
    expect(afterTargetReorder.modelMapping['demo-pro']).toEqual(['B2', 'B'])
    expect(afterTargetReorder.modelMappingChannels).toEqual({
      'demo-pro': { B: 'ch-b', B2: 'ch-b2' }
    })

    // 主动拖拽源规则后转为显式顺序
    const afterSourceReorder = reorderModelMappingSources(afterTargetReorder, ['demo-pro', 'demo'])
    expect(afterSourceReorder.modelMappingOrder).toEqual(['demo-pro', 'demo'])
  })

  it('显式顺序下向已有源规则追加目标保持原优先级，新增源规则排在末尾', () => {
    const initial = loadModelMappingDraft({
      modelMapping: { opus: ['m1'], '*': ['m-fallback'] },
      modelMappingOrder: ['opus', '*'],
      modelMappingChannels: {}
    })

    const appendedExisting = addModelMappingTarget(initial, 'opus', 'm2', 'ch-2')
    expect(appendedExisting.modelMapping.opus).toEqual(['m1', 'm2'])
    expect(appendedExisting.modelMappingOrder).toEqual(['opus', '*'])
    expect(appendedExisting.modelMappingChannels).toEqual({ opus: { m2: 'ch-2' } })

    const addedNew = addModelMappingTarget(appendedExisting, 'sonnet', 'm3')
    expect(addedNew.modelMappingOrder).toEqual(['opus', '*', 'sonnet'])
  })

  it('删除最后一个目标或整条源规则时同步清理渠道登记与显式顺序', () => {
    const initial = loadModelMappingDraft({
      modelMapping: { opus: ['m1', 'm2'], sonnet: ['s1'] },
      modelMappingOrder: ['sonnet', 'opus'],
      modelMappingChannels: { opus: { m1: 'ch-1', m2: 'ch-2' }, sonnet: { s1: 'ch-s' } }
    })

    const afterOne = removeModelMappingTarget(initial, 'opus', 'm1')
    expect(afterOne.modelMapping.opus).toEqual(['m2'])
    expect(afterOne.modelMappingOrder).toEqual(['sonnet', 'opus'])
    expect(afterOne.modelMappingChannels).toEqual({ opus: { m2: 'ch-2' }, sonnet: { s1: 'ch-s' } })

    const afterLast = removeModelMappingTarget(afterOne, 'sonnet', 's1')
    expect(afterLast.modelMapping).toEqual({ opus: ['m2'] })
    expect(afterLast.modelMappingOrder).toEqual(['opus'])
    expect(afterLast.modelMappingChannels).toEqual({ opus: { m2: 'ch-2' } })

    const afterRemoveSource = removeModelMappingSource(afterLast, 'opus')
    expect(afterRemoveSource.modelMapping).toEqual({})
    expect(afterRemoveSource.modelMappingOrder).toEqual([])
    expect(afterRemoveSource.modelMappingChannels).toEqual({})
  })

  it('跨协议复制保留已有显式顺序并剔除外部渠道目标，同时不污染原对象', () => {
    const original = {
      modelMapping: { opus: ['local-opus', 'ext-opus'], sonnet: ['ext-only'], '*': ['local-all'] },
      modelMappingOrder: ['sonnet', 'opus', '*'],
      modelMappingChannels: { opus: { 'ext-opus': 'ch-ext' }, sonnet: { 'ext-only': 'ch-ext' } },
      defaultModel: ''
    }
    const copied = copyModelMappingDraft(original, 'messages', 'responses')
    expect(copied.modelMapping).toEqual({ opus: ['local-opus'], '*': ['local-all'] })
    expect(copied.modelMappingOrder).toEqual(['opus', '*'])
    expect(copied.modelMappingChannels).toEqual({})
    expect(original.modelMapping.sonnet).toEqual(['ext-only'])
    expect(syncModelMappingOrder([], copied.modelMapping)).toEqual([])
  })
})
