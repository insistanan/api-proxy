// 渠道模型映射草稿状态与原子编辑操作。
// 统一维护 modelMapping、modelMappingOrder 和 modelMappingChannels 三份关联数据，
// 并严格区分“未指定显式顺序（空数组，沿用默认规则匹配）”与“用户已显式指定顺序”。
import { isConversationProtocol } from '@/features/channels/services/channel-api'
import type { ApiTab, Channel } from '@/types/channel'

export interface ModelMappingDraft {
  modelMapping: Record<string, string[]>
  /** 空数组表示沿用默认匹配规则（* 与精确匹配优先）；非空表示按顺序逐条优先匹配。 */
  modelMappingOrder: string[]
  modelMappingChannels: Record<string, Record<string, string>>
}

export interface CopiedModelMappingResult extends ModelMappingDraft {
  defaultModel: string
}

/** 清理并深拷贝模型映射：去掉空白键值与重复目标。 */
export function cloneModelMapping(mapping?: Record<string, string[]>): Record<string, string[]> {
  const cloned: Record<string, string[]> = {}
  if (!mapping) return cloned
  for (const [rawSource, rawTargets] of Object.entries(mapping)) {
    const source = rawSource.trim()
    if (!source || !Array.isArray(rawTargets)) continue
    const targets: string[] = []
    const seen = new Set<string>()
    for (const rawTarget of rawTargets) {
      const target = rawTarget.trim()
      if (!target || seen.has(target)) continue
      seen.add(target)
      targets.push(target)
    }
    if (targets.length > 0) {
      cloned[source] = targets
    }
  }
  return cloned
}

/**
 * 同步显式源键顺序：
 * - order 为空（未显式指定）或 mapping 为空时返回 []，保留旧渠道默认匹配语义；
 * - order 非空时保留 mapping 中仍存在的键（去重），并将 mapping 新增键追加到末尾。
 */
export function syncModelMappingOrder(order: string[] | null | undefined, mapping: Record<string, string[]>): string[] {
  const keys = Object.keys(mapping)
  if (keys.length === 0 || !order || order.length === 0) return []
  const remaining = new Set(keys)
  const synced: string[] = []
  for (const rawSource of order) {
    const source = rawSource.trim()
    if (remaining.delete(source)) synced.push(source)
  }
  return [...synced, ...remaining]
}

/** 返回界面展示与拖拽所需的源键列表：有显式顺序按显式顺序，否则按当前映射键排列。 */
export function resolveOrderedMappingSources(
  order: string[] | null | undefined,
  mapping: Record<string, string[]>
): string[] {
  const explicit = syncModelMappingOrder(order, mapping)
  return explicit.length > 0 ? explicit : Object.keys(mapping)
}

/**
 * 目标渠道登记深拷贝，并按已清理的模型映射剪枝：
 * 只保留 mapping 中仍存在的 源→目标 对，且渠道 ID 非空。
 * 调用方必须先对 mapping 调用 cloneModelMapping，保证两者一致。
 */
export function cloneModelMappingChannels(
  mapping: Record<string, string[]>,
  channels?: Record<string, Record<string, string>>
): Record<string, Record<string, string>> {
  const cloned: Record<string, Record<string, string>> = {}
  for (const [source, targets] of Object.entries(mapping)) {
    const sourceChannels = channels?.[source]
    if (!sourceChannels) continue
    const kept: Record<string, string> = {}
    for (const target of targets) {
      const channelId = sourceChannels[target]?.trim()
      if (channelId) {
        kept[target] = channelId
      }
    }
    if (Object.keys(kept).length > 0) {
      cloned[source] = kept
    }
  }
  return cloned
}

/** 从服务端渠道构造隔离的映射草稿，忠实保留显式/隐式顺序状态。 */
export function loadModelMappingDraft(
  channel: Pick<Channel, 'modelMapping' | 'modelMappingOrder' | 'modelMappingChannels'>
): ModelMappingDraft {
  const modelMapping = cloneModelMapping(channel.modelMapping)
  return {
    modelMapping,
    modelMappingOrder: syncModelMappingOrder(channel.modelMappingOrder, modelMapping),
    modelMappingChannels: cloneModelMappingChannels(modelMapping, channel.modelMappingChannels)
  }
}

/** 为指定 源→目标 设置或清除目标渠道登记，返回新副本。 */
function withTargetChannel(
  channels: Record<string, Record<string, string>>,
  source: string,
  target: string,
  channelId: string
): Record<string, Record<string, string>> {
  const updated: Record<string, Record<string, string>> = {}
  for (const [key, map] of Object.entries(channels)) {
    updated[key] = { ...map }
  }
  const sourceChannels = { ...(updated[source] || {}) }
  const trimmedChannelId = channelId.trim()
  if (trimmedChannelId) {
    sourceChannels[target] = trimmedChannelId
  } else {
    delete sourceChannels[target]
  }
  if (Object.keys(sourceChannels).length > 0) {
    updated[source] = sourceChannels
  } else {
    delete updated[source]
  }
  return updated
}

/**
 * 新增一条 源→目标 映射（可附带目标渠道 ID）。
 * - 已有源规则追加目标时保持原显式顺序位置；
 * - 新增源规则在已启用显式顺序时追加到末尾；
 * - 未启用显式顺序时继续保持空数组，避免把遗留渠道悄悄切为显式顺序。
 */
export function addModelMappingTarget(
  draft: ModelMappingDraft,
  rawSource: string,
  rawTarget: string,
  channelId = ''
): ModelMappingDraft {
  const source = rawSource.trim()
  const target = rawTarget.trim()
  if (!source || !target) return draft
  const existingTargets = draft.modelMapping[source] || []
  if (existingTargets.includes(target)) return draft

  const isNewSource = !(source in draft.modelMapping)
  const modelMapping: Record<string, string[]> = {
    ...draft.modelMapping,
    [source]: [...existingTargets, target]
  }

  let modelMappingOrder: string[] = []
  if (draft.modelMappingOrder.length > 0) {
    const synced = syncModelMappingOrder(draft.modelMappingOrder, draft.modelMapping)
    modelMappingOrder = isNewSource ? [...synced, source] : synced
  }

  const modelMappingChannels = channelId.trim()
    ? withTargetChannel(draft.modelMappingChannels, source, target, channelId)
    : cloneModelMappingChannels(modelMapping, draft.modelMappingChannels)

  return { modelMapping, modelMappingOrder, modelMappingChannels }
}

/** 删除指定源下的单个目标，同步清理渠道登记；删空最后一个目标时一并移除源规则与顺序项。 */
export function removeModelMappingTarget(draft: ModelMappingDraft, source: string, target: string): ModelMappingDraft {
  const existingTargets = draft.modelMapping[source]
  if (!existingTargets) return draft

  const nextTargets = existingTargets.filter(item => item !== target)
  const modelMapping = { ...draft.modelMapping }
  if (nextTargets.length === 0) {
    delete modelMapping[source]
  } else {
    modelMapping[source] = nextTargets
  }

  const modelMappingOrder =
    draft.modelMappingOrder.length > 0 ? syncModelMappingOrder(draft.modelMappingOrder, modelMapping) : []
  const modelMappingChannels = cloneModelMappingChannels(
    modelMapping,
    withTargetChannel(draft.modelMappingChannels, source, target, '')
  )

  return { modelMapping, modelMappingOrder, modelMappingChannels }
}

/** 删除整条源规则及其关联顺序和目标渠道登记。 */
export function removeModelMappingSource(draft: ModelMappingDraft, source: string): ModelMappingDraft {
  if (!(source in draft.modelMapping)) return draft
  const modelMapping = { ...draft.modelMapping }
  delete modelMapping[source]
  const modelMappingOrder =
    draft.modelMappingOrder.length > 0 ? syncModelMappingOrder(draft.modelMappingOrder, modelMapping) : []
  const modelMappingChannels = cloneModelMappingChannels(modelMapping, draft.modelMappingChannels)
  return { modelMapping, modelMappingOrder, modelMappingChannels }
}

/** 调整单条源规则下的目标顺序；不改变源优先级，也不丢失目标渠道归属。 */
export function reorderModelMappingTargets(
  draft: ModelMappingDraft,
  source: string,
  nextTargets: string[]
): ModelMappingDraft {
  if (!(source in draft.modelMapping)) return draft
  const modelMapping = {
    ...draft.modelMapping,
    [source]: [...nextTargets]
  }
  return {
    modelMapping,
    modelMappingOrder: [...draft.modelMappingOrder],
    modelMappingChannels: cloneModelMappingChannels(modelMapping, draft.modelMappingChannels)
  }
}

/** 用户主动拖拽源规则后，将本次排列固化为显式匹配顺序。 */
export function reorderModelMappingSources(draft: ModelMappingDraft, nextSources: string[]): ModelMappingDraft {
  return {
    modelMapping: cloneModelMapping(draft.modelMapping),
    modelMappingOrder: syncModelMappingOrder(nextSources, draft.modelMapping),
    modelMappingChannels: cloneModelMappingChannels(draft.modelMapping, draft.modelMappingChannels)
  }
}

/** 同协议或跨协议复制渠道时的模型映射转换，保留显式/隐式顺序边界并按目标协议清理外部渠道引用。 */
export function copyModelMappingDraft(
  channel: Pick<Channel, 'modelMapping' | 'modelMappingOrder' | 'modelMappingChannels' | 'defaultModel'>,
  sourceType: ApiTab,
  targetType: ApiTab
): CopiedModelMappingResult {
  const base = loadModelMappingDraft(channel)
  if (sourceType === targetType) {
    return { ...base, defaultModel: channel.defaultModel || '' }
  }

  let defaultModel = ''
  // 跨协议不能把原先转给其他渠道的模型悄悄改成由当前供应商处理。
  let modelMapping: Record<string, string[]> = Object.fromEntries(
    Object.entries(base.modelMapping)
      .map(
        ([source, targets]) => [source, targets.filter(target => !base.modelMappingChannels[source]?.[target])] as const
      )
      .filter(([, targets]) => targets.length > 0)
  )

  // 对话入口之间保留模型名；其他入口使用不同类型的模型，必须重新配置。
  if (!isConversationProtocol(sourceType) || !isConversationProtocol(targetType)) {
    modelMapping = {}
  } else if (sourceType === 'chat' && channel.defaultModel?.trim()) {
    modelMapping = { '*': [channel.defaultModel.trim()] }
  }

  if (targetType === 'chat') {
    const targets = modelMapping['*']
    // 只有唯一的本渠道通配映射才能无歧义地转换为 Chat 默认模型。
    if (targets?.length === 1) {
      defaultModel = targets[0]
    }
    modelMapping = {}
  }

  return {
    modelMapping,
    modelMappingOrder: syncModelMappingOrder(base.modelMappingOrder, modelMapping),
    modelMappingChannels: {},
    defaultModel
  }
}
