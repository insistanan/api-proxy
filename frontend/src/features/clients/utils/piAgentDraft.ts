// pi-agent 配置页的编辑草稿类型；由视图与拆分子组件共享。

export interface EditableModel {
  localId: string
  id: string
  name: string
  api: string
  baseUrl: string
  reasoning: boolean | null
  contextWindow: number | null
  maxTokens: number | null
  costInput: number | null
  costOutput: number | null
  costCacheRead: number | null
  costCacheWrite: number | null
  tlEnabled: Record<string, boolean>
  tlValue: Record<string, string>
  inputTextEnabled: boolean
  inputImage: boolean
  headersText: string
  compatText: string
}

export interface EditableProvider {
  localId: string
  persisted: boolean
  id: string
  name: string
  api: string
  baseUrl: string
  apiKey: string
  authHeader: boolean | null
  headersText: string
  compatText: string
  modelOverridesText: string
  models: EditableModel[]
  hasOAuth: boolean
  apiKeyMasked: string
  apiKeyPresent: boolean
}

export interface ModelSettingsDraft {
  defaultProvider: string
  defaultModel: string
  defaultThinkingLevel: string
  enabledModels: string[]
}
