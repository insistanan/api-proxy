import { apiRequest } from '@/shared/services/http'
import { buildTestRequest } from '@/features/channels/services/channel-test'
import { applyProbeRequest, type ProbeChallenge } from '@/features/channels/services/channel-probe'
import type { SpecialTestOptions } from '@/features/channels/services/channel-special-test'
import type { ApiTab } from '@/types/channel'
import type { QuickTestInput, QuickTestPlan, QuickTestTask } from '@/types/quick-test'

export function prepareQuickTestInput(api: ApiTab, model: string, message: string, options: SpecialTestOptions & {
  kind: QuickTestInput['kind']; effort: string; probe?: ProbeChallenge; view?: unknown; expected?: unknown
}): QuickTestInput {
  const { body } = buildTestRequest(api, model, message, {}, crypto.randomUUID(), options)
  if (options.probe) applyProbeRequest(api, body, options.probe)
  return { kind: api === 'images' || api === 'embeddings' || api === 'decisions' ? api : options.kind, effort: options.effort, body, view: options.view,
    expected: options.probe?.expected ?? options.expected,
    toolName: options.probe?.kind === 'tools' ? options.probe.tool.name : undefined }
}

function query(protocol: ApiTab, channelId: string, mode: QuickTestPlan['mode']) {
  return new URLSearchParams({ protocol, channelId, mode }).toString()
}
export function startQuickTest(plan: QuickTestPlan, signal: AbortSignal) {
  return apiRequest<QuickTestTask>('/quick-tests', { method: 'POST', body: JSON.stringify(plan), signal })
}
export function latestQuickTest(protocol: ApiTab, channelId: string, mode: QuickTestPlan['mode'], signal: AbortSignal) {
  return apiRequest<{ task: QuickTestTask | null }>(`/quick-tests?${query(protocol, channelId, mode)}`, { signal })
}
export function stopQuickTest(task: QuickTestTask, signal: AbortSignal) {
  const { protocol, channelId, mode } = task.plan
  return apiRequest<QuickTestTask>(`/quick-tests/${task.id}/stop?${query(protocol, channelId, mode)}`, { method: 'POST', signal })
}
