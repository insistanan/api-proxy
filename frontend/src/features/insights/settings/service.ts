import { apiRequest, apiJSON } from '@/shared/services/http'
import type { InsightsSettings, InsightsStatus } from '@/types/insights'

export const insightsSettings = {
  get: (signal?: AbortSignal) => apiRequest<InsightsSettings>('/insights/settings', { signal }),
  save: (settings: InsightsSettings) => apiJSON<InsightsSettings>('/insights/settings', 'PUT', settings),
  status: (signal?: AbortSignal) => apiRequest<InsightsStatus>('/insights/status', { signal }),
  clear: (scope: 'materials' | 'chat', confirmation: string) =>
    apiJSON<void>(`/insights/${scope === 'chat' ? 'chat' : 'materials'}/clear`, 'POST', { confirm: confirmation })
}
