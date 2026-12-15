// 渠道日志趋势：输入曲线使用逐条归一后的输入总量，不能用原始 inputTokens 直接加总。
import { beforeEach, describe, expect, it } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import type { ChannelLogEntry } from '@/types'
import { useChannelLogs } from '@/features/channels/composables/useChannelLogs'

const entry = (patch: Partial<ChannelLogEntry>): ChannelLogEntry => ({
  requestId: 'req',
  attemptId: `attempt-${Math.random()}`,
  timestamp: '2026-12-06T10:00:10Z',
  status: 'completed',
  success: true,
  durationMs: 100,
  apiType: 'Messages',
  channelIndex: 0,
  baseUrl: 'https://example.com',
  keyMask: 'sk-***',
  retried: false,
  stream: false,
  ...patch
})

const seriesValues = (viewer: ReturnType<typeof useChannelLogs>, index: number): number[] =>
  (viewer.logTrendSeries.value[index]?.data ?? []).map(point => Number(point.y))

beforeEach(() => {
  setActivePinia(createPinia())
})

describe('渠道日志趋势输入口径', () => {
  it('优先使用后端归一总量，同一分钟内按条累加', () => {
    const viewer = useChannelLogs({ channelType: 'messages' })
    viewer.channelLogs.value = [
      entry({ inputTokens: 400, inputTotalTokens: 1000, cacheReadTokens: 600, outputTokens: 50 }),
      entry({ inputTokens: 2459, cacheReadTokens: 73238, outputTokens: 30 }),
      entry({ timestamp: '2026-12-06T10:01:10Z', inputTokens: 10, outputTokens: 5 })
    ]
    viewer.trendMode.value = 'tokens'

    // 第二条没有总量字段：按单条缓存明细回退为 2459 + 73238。
    expect(seriesValues(viewer, 0)).toEqual([1000 + 2459 + 73238, 10])
    expect(seriesValues(viewer, 1)).toEqual([80, 5])
  })

  it('只按总量式记录时不做二次相加', () => {
    const viewer = useChannelLogs({ channelType: 'messages' })
    viewer.channelLogs.value = [
      entry({ inputTokens: 18747, inputTotalTokens: 115883, cacheReadTokens: 93693, cacheCreationTokens: 3443 })
    ]
    viewer.trendMode.value = 'tokens'
    expect(seriesValues(viewer, 0)).toEqual([115883])
  })
})
