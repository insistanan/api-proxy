import { apiJSON, apiRequest } from './http'
import type { AIChannelOption } from '@/types/settings'
import type { AISearchItem } from '@/types/ai'

export interface VectorSource {
  channel: string
  name: string
  requested?: string
  model: string
  dimensions: number
  revision: string
}
export interface Preferences {
  source: VectorSource | null
  disabled: boolean
  protocol: string
  channelId: string
  model: string
  revision: number
}
export interface SearchLibrary {
  settings: Preferences
  active: string
  warning: string
  source: VectorSource | null
  models: Array<{
    id: string
    description: string
    language: string
    size: number
    installed: boolean
    partial: boolean
    dimensions: number
    revision: string
  }>
  channels: Array<{ id: string; name: string; models: string[]; dimensions: number }>
  indexes: Array<{
    key: string
    source: VectorSource
    updated: number
    count: number
    bytes: number
    dimensions: number
  }>
  counts: Record<string, number>
  modelRoot: string
  job: { id: string; running: boolean; stage: string; error: string; current: number; total: number; model?: string }
}

export const searchLibrary = {
  status: () => apiRequest<SearchLibrary>('/ai/library'),
  storage: (signal: AbortSignal) => apiRequest<{ runtimeBytes: number }>('/ai/library?storage=1', { signal }),
  channels: () => apiRequest<AIChannelOption[]>('/ai/channels'),
  refresh: (scope: string, items: AISearchItem[], signal: AbortSignal) =>
    apiJSON('/ai/refresh', 'POST', { scope, items: scope === 'MCP' ? items : undefined }, { signal }),
  action: (action: string, settings: Preferences, id: string, mirror: boolean) =>
    apiJSON<SearchLibrary['job']>('/ai/library', 'POST', { action, settings, id, mirror })
}
