import type { ApiTab, ModelEntry } from '@/types'
import { PROTOCOL_DEFAULTS, type ProtocolDefaults } from '@/features/clients/utils/protocolDefaults'

/** 按 owned_by 中 pool:<协议列表> 的归属筛选并去重；归属不明的模型跳过。 */
export function filterProxyModelsByKind(entries: ModelEntry[], kind: ApiTab): string[] {
  const prefix = 'pool:'
  const result: string[] = []
  const seen = new Set<string>()
  for (const entry of entries) {
    const ownedBy = (entry.owned_by ?? '').trim()
    if (!ownedBy.startsWith(prefix)) continue
    const kinds = ownedBy.slice(prefix.length).split(',')
    if (!kinds.some(value => value.trim() === kind)) continue
    const id = entry.id.trim()
    if (!id || seen.has(id)) continue
    seen.add(id)
    result.push(id)
  }
  return result
}

/** 按客户端格式构造模型并替换完整模型列表，返回导入数量。 */
export function importProxyModels<TModel>(
  kind: ApiTab,
  modelIds: string[],
  buildModel: (modelId: string, defaults: ProtocolDefaults) => TModel,
  setModels: (models: TModel[]) => void
): number {
  const defaults = PROTOCOL_DEFAULTS[kind]
  const models = modelIds.map(id => buildModel(id, defaults))
  setModels(models)
  return models.length
}

export interface DSHImportModel {
  id: string
  name?: string
  input: string[]
  reasoningEfforts: Record<string, string | null>
  contextWindow?: number | null
  maxTokens?: number | null
}

export function buildDSHModel(modelId: string, defaults: ProtocolDefaults): DSHImportModel {
  return {
    id: modelId,
    name: modelId,
    input: ['text', 'image'],
    reasoningEfforts: { off: null, medium: 'medium', high: 'high', max: 'max' },
    contextWindow: defaults.contextLimit,
    maxTokens: defaults.outputLimit
  }
}

export interface OpenCodeImportModel {
  key: string
  apiModelId: string
  name: string
  contextLimit: number
  inputLimit: number
  outputLimit: number
  supportsImage: boolean
  variants: Record<string, { reasoningEffort: string }>
}

export function buildOpenCodeModel(modelId: string, defaults: ProtocolDefaults): OpenCodeImportModel {
  return {
    key: modelId,
    apiModelId: '',
    name: modelId,
    contextLimit: defaults.contextLimit,
    inputLimit: defaults.inputLimit,
    outputLimit: defaults.outputLimit,
    supportsImage: true,
    variants: {
      none: { reasoningEffort: 'none' },
      low: { reasoningEffort: 'low' },
      medium: { reasoningEffort: 'medium' },
      high: { reasoningEffort: 'high' },
      xhigh: { reasoningEffort: 'xhigh' },
      max: { reasoningEffort: 'max' }
    }
  }
}

export interface PiAgentImportModel {
  id: string
  name: string
  reasoning: boolean
  input: string[]
  contextWindow: number | null
  maxTokens: number | null
}

export function buildPiAgentModel(modelId: string, defaults: ProtocolDefaults): PiAgentImportModel {
  return {
    id: modelId,
    name: modelId,
    reasoning: true,
    input: ['text', 'image'],
    contextWindow: defaults.contextLimit,
    maxTokens: defaults.outputLimit
  }
}

export interface ClaudeCodeImportDefault {
  family: string
  model: string
  name: string
  supports1M: boolean
}

const CLAUDE_CODE_FAMILIES = ['fable', 'opus', 'sonnet', 'haiku']

// 每个系列取首个匹配模型；1M 后缀由后端按各系列的设置补齐。
export function buildClaudeCodeModelDefaults(
  modelIds: string[],
  supports1M: boolean
): ClaudeCodeImportDefault[] {
  const result: ClaudeCodeImportDefault[] = []
  const usedFamilies = new Set<string>()

  for (const modelId of modelIds) {
    const modelLower = modelId.toLowerCase()
    const family = CLAUDE_CODE_FAMILIES.find(value => modelLower.includes(value))
    if (!family || usedFamilies.has(family)) continue
    usedFamilies.add(family)
    result.push({ family, model: modelId, name: modelId, supports1M })
  }

  return result
}
