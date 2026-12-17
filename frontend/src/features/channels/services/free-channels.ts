import { apiRequest, apiJSON } from '@/shared/services/http'

export const FREE_POOL_ID = 'builtin-free'

export interface FreeChannelsConfig {
  kilo: {
    enabled: boolean
    maxBranchConcurrency?: number
    models: string[]
    manualOrder?: boolean
    syncedAt?: string
  }
}

export const freeChannelsApi = {
  get: () => apiRequest<FreeChannelsConfig>('/free-channels'),
  setBranchConcurrency: (maxBranchConcurrency: number) =>
    apiJSON<FreeChannelsConfig>('/free-channels/kilo', 'PUT', { maxBranchConcurrency }),
  setEnabled: (enabled: boolean) => apiJSON<FreeChannelsConfig>('/free-channels/kilo', 'PUT', { enabled }),
  setModelOrder: (current: FreeChannelsConfig['kilo'], models: string[], automatic: boolean) =>
    apiJSON<FreeChannelsConfig>('/free-channels/kilo', 'PUT', {
      modelOrder: { expectedModels: current.models, expectedManualOrder: !!current.manualOrder, models, automatic }
    }),
  syncModels: () => apiRequest<FreeChannelsConfig>('/free-channels/kilo/models/sync', { method: 'POST' })
}
