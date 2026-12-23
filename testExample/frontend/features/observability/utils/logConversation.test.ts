import { describe, expect, it } from 'vitest'
import { traceContent } from '@/features/observability/utils/logConversation'
import type { TrafficLog } from '@/types/logs'

function event(phase: string, attemptId?: string): TrafficLog {
  return { requestId: 'request', timestamp: '2026-01-01T00:00:00Z', phase, attemptId }
}

describe('上游尝试关联', () => {
  it('不会把早一次尝试的流式内容显示在后一次响应中', () => {
    const synth = event('stream_synth', 'first')
    const response = event('upstream_response', 'second')
    const { attempts, output } = traceContent([event('upstream_request', 'first'), synth, response])
    expect(attempts).toHaveLength(2)
    expect(attempts[0].synth).toBe(synth)
    expect(attempts[1].synth).toBeUndefined()
    expect(output).toBe(response)
  })

  it('没有尝试 ID 时独立保留每条记录，不猜测配对', () => {
    const request = event('upstream_request')
    const response = event('upstream_response')
    const { attempts } = traceContent([request, response])
    expect(attempts).toHaveLength(2)
    expect(attempts[0].request).toBe(request)
    expect(attempts[0].response).toBeUndefined()
    expect(attempts[1].response).toBe(response)
    expect(attempts[1].attemptId).toBeUndefined()
  })
})
