import type { ApiTab } from '@/types/channel'
import type { ModelTestRecord, TestTelemetry } from '@/types/model-test'

export interface QuickTestInput {
  kind: ModelTestRecord['kind']
  effort: string
  body: Record<string, unknown>
  expected?: unknown
  toolName?: string
  view?: unknown
}
export interface QuickTestPlan {
  protocol: ApiTab
  channelId: string
  model: string
  mode: 'message' | 'capabilities' | 'reasoning'
  inputs: QuickTestInput[]
}
export interface QuickTestResult {
  kind: ModelTestRecord['kind']
  status: ModelTestRecord['status'] | 'running'
  detail: string
  text: string
  thinking?: string
  calls?: Array<{ name: string; arguments: string }>
  raw?: unknown
  telemetry?: TestTelemetry
}
export interface QuickTestTask {
  id: string
  status: 'running' | 'completed' | 'failed' | 'cancelled' | 'interrupted'
  plan: QuickTestPlan
  results: QuickTestResult[]
  error?: string
  createdAt: number
  updatedAt: number
}
