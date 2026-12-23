import type { TimeWindowStats } from '@/types/channel'
import type { ActivitySegment } from '@/types/metrics'

export const SEARCH_OPERATIONS = ['search', 'read'] as const
export const SEARCH_PROVIDERS = ['deepseek', 'exa', 'tavily', 'brave', 'searxng', 'custom'] as const
export type SearchOperation = (typeof SEARCH_OPERATIONS)[number]
export type SearchProvider = (typeof SEARCH_PROVIDERS)[number]

export interface SearchChannel {
  id: string
  name: string
  provider: SearchProvider
  enabled: boolean
  url: string
  proxyMode?: 'inherit' | 'direct' | 'custom'
  proxyUrl?: string
  auth: 'bearer' | 'header' | 'query' | 'none'
  authName: string
  key: string
  priority: number
  tags: string[]
  instructions: string
  note: string
  capabilities: SearchOperation[]
  template: string
  maxConcurrent: number
}

export interface SearchDefaults {
  defaultSearchId: string
  defaultReadId: string
  maxResults: number
  maxChars: number
  timeoutSeconds: number
}

export interface SearchHit {
  title: string
  url: string
  snippet?: string
  publishedAt?: string
  score?: number
}

export interface SearchDocument {
  title?: string
  url: string
  content: string
  format: string
  truncated: boolean
  publishedAt?: string
}

export interface SearchTestResult {
  requestId: string
  durationMs: number
  results?: SearchHit[]
  document?: SearchDocument
  mode?: 'raw'
  raw?: unknown
  truncated?: boolean
}

export interface SearchConfig extends SearchDefaults {
  revision: string
  channels: SearchChannel[]
}

export interface SearchChannelActivity {
  channelId: string
  running: number
  limit: number
  queued: number
  cooldownUntil?: number
  segments?: Pick<ActivitySegment, 'requestCount' | 'successCount' | 'failureCount'>[]
  rpm?: number
  timeWindows?: {
    '15m': TimeWindowStats
    '1h': TimeWindowStats
    '6h': TimeWindowStats
    '24h': TimeWindowStats
  }
  avgDurationMs?: number
  lastUsedAt?: string
}

export interface SearchActivityResponse {
  channels: Record<string, SearchChannelActivity>
}
