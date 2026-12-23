// @vitest-environment jsdom
import { expect, it } from 'vitest'
import { computeLogStats } from '@/features/channels/composables/useChannelLogs'
import type { ChannelLogEntry } from '@/types'

it('时间无效的日志只进入摘要，同一分钟的请求按输入总量和有效耗时聚合', () => {
  const record: ChannelLogEntry = {
    requestId: 'r',
    attemptId: 'a',
    timestamp: '2026-01-01T00:00:01Z',
    status: 'ok',
    success: true,
    durationMs: 12,
    apiType: 'messages',
    channelIndex: 0,
    baseUrl: '',
    keyMask: '',
    retried: false,
    stream: false,
    inputTotalTokens: 9
  }
  const { summary, buckets } = computeLogStats([
    record,
    { ...record, timestamp: '2026-01-01T00:00:59Z', durationMs: 0, success: false },
    { ...record, timestamp: 'invalid', retried: true }
  ])
  expect(summary).toEqual({ success: 2, unfinished: 1, retried: 1, p95: 12 })
  expect(buckets).toHaveLength(1)
  expect(buckets[0]).toMatchObject({
    success: 1,
    unfinished: 1,
    inputTotalTokens: 18,
    durationMs: 12,
    durationCount: 1
  })
})
