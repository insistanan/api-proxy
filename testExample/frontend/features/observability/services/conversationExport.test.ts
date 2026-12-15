import { afterEach, describe, expect, it, vi } from 'vitest'
import { observabilityApi } from '@/api/observability'
import { exportConversation } from '@/features/observability/services/conversationExport'
import type { SystemLogDetail, SystemLogSummary } from '@/types/logs'

const key = 'messages:example'
const summary = (round: number): SystemLogSummary => ({
  requestId: String(round),
  conversationRound: round,
  conversationId: 'example',
  apiType: 'messages',
  phases: [],
  stream: false,
  truncated: false,
  unixMilli: round,
  timestamp: ''
})

afterEach(() => vi.restoreAllMocks())

describe('导出会话轨迹', () => {
  it('跨页按轮次导出增量输入、流式回复和正文状态，排除请求头', async () => {
    vi.spyOn(observabilityApi, 'getLogConversationRequests').mockImplementation(async ({ before }) =>
      before === 'older' ? { logs: [summary(1), summary(2)] } : { logs: [summary(3), summary(4)], nextCursor: 'older' }
    )
    vi.spyOn(observabilityApi, 'getSystemLog').mockImplementation(async (requestId): Promise<SystemLogDetail> => {
      const round = Number(requestId)
      const entry = { requestId, timestamp: '', headers: '不应导出的请求头' }
      const messages = Array.from({ length: round }, (_, i) => ({ role: 'user', content: String(i + 1) }))
      return {
        requestId,
        summary: summary(round),
        trafficLogs:
          round === 4
            ? [{ ...entry, phase: 'client_request', bodyState: 'expired' }]
            : [
                { ...entry, phase: 'client_request', body: JSON.stringify({ messages }) },
                { ...entry, phase: 'upstream_response', body: '原始响应' },
                { ...entry, phase: 'stream_synth', body: JSON.stringify({ text: '回复' }) }
              ]
      }
    })
    const { blob } = await exportConversation(key, new AbortController().signal, vi.fn())
    const text = await blob.text()
    expect(text).not.toContain('不应导出的请求头')
    const { rounds } = JSON.parse(text)
    expect(rounds.map((r: { summary: SystemLogSummary }) => r.summary.requestId)).toEqual(['1', '2', '3', '4'])
    expect(rounds[2].input.changes.body.messages).toEqual([{ role: 'user', content: '3' }])
    expect(rounds[2].output.body).toEqual({ text: '回复' })
    expect(rounds[3]).toMatchObject({ round: 4, input: { bodyState: 'expired', changes: null }, output: null })
  })

  it('切换会话后丢弃迟到的详情，不再生成下载文件', async () => {
    const controller = new AbortController()
    vi.spyOn(observabilityApi, 'getLogConversationRequests').mockResolvedValue({ logs: [summary(1)] })
    vi.spyOn(observabilityApi, 'getSystemLog').mockImplementation(async requestId => {
      controller.abort()
      return { requestId, summary: summary(1), trafficLogs: [] }
    })
    await expect(exportConversation(key, controller.signal, vi.fn())).rejects.toMatchObject({ name: 'AbortError' })
  })

  it('历史轮次缺失或详情读取失败时拒绝生成不完整文件', async () => {
    vi.spyOn(observabilityApi, 'getLogConversationRequests')
      .mockResolvedValueOnce({ logs: [summary(2)] })
      .mockResolvedValueOnce({ logs: [summary(1)] })
    vi.spyOn(observabilityApi, 'getSystemLog').mockRejectedValue(new Error('读取失败'))
    const run = () => exportConversation(key, new AbortController().signal, vi.fn())
    await expect(run()).rejects.toThrow('会话轮次不完整')
    await expect(run()).rejects.toThrow('读取失败')
  })
})
