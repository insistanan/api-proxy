import { apiRequest } from '@/shared/services/http'
import type { InsightsSettings, InsightsStatus } from '@/types/insights'

export const insightsSettings = {
  get: (signal?: AbortSignal) => apiRequest<InsightsSettings>('/insights/settings', { signal }),
  save: (settings: InsightsSettings) => apiRequest<InsightsSettings>('/insights/settings', { method: 'PUT', body: JSON.stringify(settings) }),
  status: (signal?: AbortSignal) => apiRequest<InsightsStatus>('/insights/status', { signal }),
  clear: (scope: 'materials' | 'chat', confirmation: string) => apiRequest<void>(`/insights/${scope === 'chat' ? 'chat' : 'materials'}/clear`, { method: 'POST', body: JSON.stringify({ confirm: confirmation }) })
}
