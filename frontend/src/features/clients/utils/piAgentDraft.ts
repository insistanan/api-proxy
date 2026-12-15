import type { PiAgentModel, PiAgentModelCost, PiAgentProvider } from '@/types'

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
  headersText: string
  compatText: string
  modelOverridesText: string
  models: EditableModel[]
}
