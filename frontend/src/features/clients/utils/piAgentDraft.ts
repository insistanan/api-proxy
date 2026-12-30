import type { PiAgentModel, PiAgentModelCost, PiAgentProvider } from '@/types'
import { parseJSONObject } from '@/shared/utils/parseJSONObject'
import { newDraftId, draftJSON } from '@/features/clients/utils/providerDraft'

export interface EditableModel extends Required<
  Pick<PiAgentModel, 'id' | 'name' | 'api' | 'baseUrl' | 'reasoning' | 'contextWindow' | 'maxTokens' | 'input'>
> {
  localId: string
  cost: { [K in keyof PiAgentModelCost]: number | null }
  thinkingLevels: Record<string, { enabled: boolean; value: string }>
  headersText: string
  compatText: string
}

export interface EditableProvider extends Required<
  Pick<
    PiAgentProvider,
    'id' | 'name' | 'api' | 'baseUrl' | 'authHeader' | 'hasOAuth' | 'apiKeyMasked' | 'apiKeyPresent'
  >
> {
  localId: string
  persisted: boolean
  apiKey: string
  oauth: string
  headersText: string
  compatText: string
  modelOverridesText: string
  models: EditableModel[]
}

export const thinkingLevelsList = [
  { key: 'off', label: '关闭' },
  { key: 'minimal', label: '最低' },
  { key: 'low', label: '低' },
  { key: 'medium', label: '中' },
  { key: 'high', label: '高' },
  { key: 'xhigh', label: '极高' },
  { key: 'max', label: '最高' }
]

// 安全字符串：任何 undefined/null 都转为 ''
const s = (v: unknown): string => (v == null ? '' : String(v))

export const toEditableModel = (m: PiAgentModel): EditableModel => {
  return {
    localId: newDraftId(),
    id: s(m.id),
    name: s(m.name),
    api: s(m.api),
    baseUrl: s(m.baseUrl),
    reasoning: m.reasoning ?? null,
    contextWindow: m.contextWindow ?? null,
    maxTokens: m.maxTokens ?? null,
    cost: {
      input: m.cost?.input ?? null,
      output: m.cost?.output ?? null,
      cacheRead: m.cost?.cacheRead ?? null,
      cacheWrite: m.cost?.cacheWrite ?? null
    },
    thinkingLevels: Object.fromEntries(
      thinkingLevelsList.map(({ key }) => {
        const value = m.thinkingLevelMap?.[key]
        const extended = key === 'xhigh' || key === 'max'
        return [
          key,
          {
            enabled: value !== null && (!extended || typeof value === 'string'),
            value: typeof value === 'string' ? value : ''
          }
        ]
      })
    ),
    input: ['text', 'image'].filter(kind => m.input?.includes(kind)),
    headersText: draftJSON(m.headers),
    compatText: draftJSON(m.compat)
  }
}

// 后端 provider → 编辑 provider
export const toEditableProvider = (p: PiAgentProvider & { oauth?: string }): EditableProvider => {
  const models = (p.models ?? []).map(toEditableModel)
  return {
    localId: newDraftId(),
    persisted: true,
    id: s(p.id),
    name: s(p.name),
    api: s(p.api),
    baseUrl: s(p.baseUrl),
    apiKey: '',
    oauth: s(p.oauth),
    authHeader: p.authHeader ?? null,
    headersText: draftJSON(p.headers),
    compatText: draftJSON(p.compat),
    modelOverridesText: draftJSON(p.modelOverrides),
    models,
    hasOAuth: p.hasOAuth ?? false,
    apiKeyMasked: s(p.apiKeyMasked),
    apiKeyPresent: p.apiKeyPresent ?? false
  }
}

// 编辑模型 → 后端模型对象
const toModelObj = (m: EditableModel): Record<string, unknown> => {
  const obj: Record<string, unknown> = { id: m.id }
  if (m.name) obj.name = m.name
  if (m.api) obj.api = m.api
  if (m.baseUrl) obj.baseUrl = m.baseUrl
  if (m.reasoning !== null) obj.reasoning = m.reasoning
  if (m.contextWindow !== null) obj.contextWindow = m.contextWindow
  if (m.maxTokens !== null) obj.maxTokens = m.maxTokens
  if (Object.values(m.cost).some(v => v !== null && v !== 0)) obj.cost = m.cost
  if (m.reasoning === true) {
    obj.thinkingLevelMap = Object.fromEntries(
      thinkingLevelsList.flatMap<[string, string | null]>(({ key }) => {
        const { enabled, value } = m.thinkingLevels[key]
        if (!enabled) return [[key, null]]
        const mapped = value.trim()
        if (mapped) return [[key, mapped]]
        // 普通等级留空保留 Pi 默认映射；扩展等级必须显式启用。
        return key === 'xhigh' || key === 'max' ? [[key, key]] : []
      })
    )
  }
  if (m.input.length) obj.input = m.input
  const h = parseJSONObject(m.headersText, 'headers')
  if (Object.keys(h).length) obj.headers = h
  const c = parseJSONObject(m.compatText, 'compat')
  if (Object.keys(c).length) obj.compat = c
  return obj
}

// 编辑 provider → 后端 provider 对象
export const toProviderObj = (p: EditableProvider): Record<string, unknown> => {
  const obj: Record<string, unknown> = {}
  if (p.name) obj.name = p.name
  if (p.api) obj.api = p.api
  if (p.baseUrl) obj.baseUrl = p.baseUrl
  if (p.apiKey) obj.apiKey = p.apiKey
  if (p.oauth) obj.oauth = p.oauth
  if (p.authHeader !== null) obj.authHeader = p.authHeader
  const h = parseJSONObject(p.headersText, 'headers')
  if (Object.keys(h).length) obj.headers = h
  const c = parseJSONObject(p.compatText, 'compat')
  if (Object.keys(c).length) obj.compat = c
  const o = parseJSONObject(p.modelOverridesText, 'modelOverrides')
  if (Object.keys(o).length) obj.modelOverrides = o
  const blankModel = p.models.find(m => !m.id.trim())
  if (blankModel) throw new Error('模型 ID 不能为空；请填写或删除空模型')
  const models = p.models.map(toModelObj)
  if (models.length) obj.models = models
  return obj
}

// 新模型默认仅启用文本输入；开启推理后沿用 Pi 的普通等级规则。
export const newModelDraft = (id: string) => toEditableModel({ id, input: ['text'] })

export function newProviderDraft(): EditableProvider {
  return {
    localId: newDraftId(),
    persisted: false,
    id: '',
    name: '',
    api: '',
    baseUrl: '',
    apiKey: '',
    oauth: '',
    authHeader: null,
    headersText: '',
    compatText: '',
    modelOverridesText: '',
    models: [],
    hasOAuth: false,
    apiKeyMasked: '',
    apiKeyPresent: false
  }
}
