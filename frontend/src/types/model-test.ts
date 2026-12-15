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
  kind:
    | 'vision'
    | 'tools'
    | 'thinking'
    | 'message'
    | 'speed'
    | 'reasoning'
    | 'images'
    | 'embeddings'
    | 'decisions'
    | 'fingerprint'
  status: 'passed' | 'failed' | 'unverified' | 'error' | 'cancelled' | 'running'
  telemetry?: TestTelemetry
  analysis?: {
    decision: string
    used_outputs: number
    prediction_name: string
    probability_status: string
    results: Array<{
      model: string
      display_name: string
      family_name: string
      score: number
      probability: number | null
    }>
    evidence: { reason: string; method?: string }
  }
  detail?: string
  taskId?: string
  source?: string
  testedAt: number
}
