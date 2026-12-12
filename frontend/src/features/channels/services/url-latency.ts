import { apiRequest } from '@/shared/services/http'
import type { ChannelFormState } from '@/features/channels/composables/useChannelEditor'

export interface URLProbeResult {
  latencyMs: number
  statusCode: number
  protocol?: string
  reachable: boolean
  error?: string
}

export function probeURL(baseUrl: string, form: ChannelFormState, signal: AbortSignal): Promise<URLProbeResult> {
  return apiRequest('/upstream/latency', {
    method: 'POST', signal,
    body: JSON.stringify({
      baseUrl, proxyMode: form.proxyMode, proxyUrl: form.proxyUrl,
      insecureSkipVerify: form.insecureSkipVerify, httpVersion: form.httpVersion
    })
  })
}

// 禁用项保持原位；失败项排在可达项后面，同延迟保持原先顺序。
export function sortURLsByLatency(urls: string[], disabled: string[], results: Record<string, URLProbeResult>): string[] {
  const enabled = urls.filter(url => !disabled.includes(url.trim())).sort((left, right) => {
    const a = results[left.trim()]
    const b = results[right.trim()]
    if (Boolean(a?.reachable) !== Boolean(b?.reachable)) return a?.reachable ? -1 : 1
    return a?.reachable && b?.reachable ? a.latencyMs - b.latencyMs : 0
  })
  let index = 0
  return urls.map(url => disabled.includes(url.trim()) ? url : enabled[index++])
}
