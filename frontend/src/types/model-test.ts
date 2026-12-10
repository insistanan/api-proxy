import type { ApiTab } from '@/types/channel'

export interface TestTelemetry {
  ttftMs: number | null
  totalMs: number
  outputTokens: number | null
  tokensPerSecond: number | null
  reasoningTokens: number | null
}

export interface ModelTestRecord {
  protocol: ApiTab
  channelId: string
  model: string
  effort: string
  kind: 'vision' | 'tools' | 'thinking' | 'message' | 'speed' | 'reasoning' | 'images' | 'embeddings' | 'decisions'
  status: 'passed' | 'failed' | 'unverified' | 'error' | 'cancelled'
  telemetry?: TestTelemetry
  testedAt: number
}
