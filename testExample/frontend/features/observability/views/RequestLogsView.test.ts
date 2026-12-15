import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createSSRApp, type Ref, type SetupContext } from 'vue'
import { renderToString } from '@vue/server-renderer'
import { createPinia, setActivePinia } from 'pinia'
import { observabilityApi } from '@/api/observability'
import RequestLogsView from '@/features/observability/views/RequestLogsView.vue'
import type { RequestLogEntry } from '@/types/logs'
import type { RequestStatsDrill } from '@/types/metrics'

const replace = vi.hoisted(() => vi.fn())
vi.mock('vue-router', () => ({ useRoute: () => ({ query: {} }), useRouter: () => ({ replace }) }))
vi.mock('@/shared/stores/auth', () => ({ useAuthStore: () => ({ apiKey: null, clearAuth: vi.fn() }) }))
type State = Record<string, unknown>
const attempt: RequestLogEntry = {
  requestId: 'request',
  attemptId: 'try-1',
  timestamp: '',
  status: 'completed',
  apiType: 'responses',
  channelIndex: 0,
  success: true,
  durationMs: 1,
  baseUrl: '',
  keyMask: '',
  retried: false,
  stream: false
}
async function setupView() {
  let state!: State
  const setup = (RequestLogsView as unknown as { setup: (props: object, context: SetupContext) => State }).setup
  await renderToString(
    createSSRApp({
      setup(props, context) {
        state = setup(props, { ...context, expose: vi.fn() })
        return () => null
      }
    })
  )
  return state
}
beforeEach(() => {
  setActivePinia(createPinia())
  replace.mockClear()
})
afterEach(() => vi.restoreAllMocks())

describe('模型调用逐次尝试', () => {
  it.each([
    {
      name: '优先采用后端输入总量，即使缓存读取少于未缓存输入',
      usage: { inputTokens: 35000, inputTotalTokens: 64000, cacheReadTokens: 29000, outputTokens: 209 },
      pair: '6.4万 / 209',
      percent: 'I 99.7% / O 0.3%',
      hit: '45.3%'
    },
    {
      name: '含缓存创建时仍以完整输入总量为分母',
      usage: {
        inputTokens: 6000,
        inputTotalTokens: 49000,
        cacheReadTokens: 29000,
        cacheCreationTokens: 14000,
        outputTokens: 209
      },
      pair: '4.9万 / 209',
      percent: 'I 99.6% / O 0.4%',
      hit: '59.2%'
    },
    {
      name: '旧记录的未缓存式输入逐条补回缓存',
      usage: { inputTokens: 6000, cacheReadTokens: 29000, outputTokens: 209 },
      pair: '3.5万 / 209',
      percent: 'I 99.4% / O 0.6%',
      hit: '82.9%'
    },
    {
      name: '旧记录的总量式输入不会重复加缓存',
      usage: { inputTokens: 35000, cacheReadTokens: 29000, outputTokens: 209 },
      pair: '3.5万 / 209',
      percent: 'I 99.4% / O 0.6%',
      hit: '82.9%'
    },
    {
      name: '明确的零输入总量不能回落到原始字段',
      usage: { inputTokens: 6000, inputTotalTokens: 0, cacheReadTokens: 29000, outputTokens: 209 },
      pair: '0 / 209',
      percent: 'I 0.0% / O 100.0%',
      hit: '--'
    }
  ])('Token I/O 与命中率口径一致：$name', async scenario => {
    const state = await setupView()
    ;(state.requestLogs as Ref<RequestLogEntry[]>).value = [{ ...attempt, ...scenario.usage }]
    const html = await renderToString(createSSRApp({ ...RequestLogsView, setup: () => state }))
    const text = html.replace(/<[^>]*>/g, ' ').replace(/\s+/g, ' ')
    expect(text).toContain(scenario.pair)
    expect(text).toContain(scenario.percent)
    expect(text).toContain(`命中 ${scenario.hit}`)
  })

  it('未记录 token 用量时保留未知状态', async () => {
    const state = await setupView()
    expect((state.logInputTotalTokens as (log: RequestLogEntry) => number | undefined)(attempt)).toBeUndefined()
    expect((state.formatCacheHitRate as (log: RequestLogEntry) => string)(attempt)).toBe('--')
  })

  it('直接按逐次尝试加载，流量详情在当前页打开并保留当前调用的版本', async () => {
    const fetch = vi.spyOn(observabilityApi, 'getRequestLogs').mockResolvedValue({ logs: [attempt], limit: 50 })
    const state = await setupView()
    await (state.loadLogs as () => Promise<void>)()
    expect(fetch).toHaveBeenCalledWith(expect.objectContaining({ limit: 50 }), expect.any(AbortSignal))
    expect((state.requestLogs as Ref<RequestLogEntry[]>).value).toEqual([attempt])
    ;(state.openCallDetail as (id: string) => void)('request')
    expect((state.callDetailOpen as Ref<boolean>).value).toBe(true)
    expect((state.callDetailId as Ref<string>).value).toBe('request')
    expect((state.callDetailVersion as Ref<string>).value).toContain('try-1')
    expect(replace).not.toHaveBeenCalled()
  })

  it('统计下钻沿用同一组筛选和毫秒边界，清除后恢复全部调用', async () => {
    const fetch = vi.spyOn(observabilityApi, 'getRequestLogs').mockResolvedValue({ logs: [], limit: 50 })
    const state = await setupView()
    const load = state.loadLogs as () => Promise<void>
    const drill: RequestStatsDrill = {
      type: 'llmgate',
      channel: '复核',
      model: 'review',
      status: 'failed',
      errorType: 'network',
      upstream: 'review-upstream',
      keyMask: '***',
      from: '2026-11-01T01:02:03.456Z',
      to: '2026-11-01T02:03:04.567Z'
    }
    vi.useFakeTimers()
    try {
      ;(state.applyStatsDrill as (value: RequestStatsDrill) => void)(drill)
      await load()
      expect(fetch).toHaveBeenLastCalledWith(expect.objectContaining(drill), expect.any(AbortSignal))
      ;(state.clearFilters as () => void)()
      await load()
      expect(fetch).toHaveBeenLastCalledWith(
        expect.objectContaining({
          type: '',
          channel: '',
          model: '',
          status: '',
          errorType: '',
          upstream: '',
          keyMask: '',
          from: '',
          to: ''
        }),
        expect.any(AbortSignal)
      )
    } finally {
      vi.clearAllTimers()
      vi.useRealTimers()
    }
  })

  it('读取失败保留已加载尝试并明确显示错误', async () => {
    const fetch = vi.spyOn(observabilityApi, 'getRequestLogs').mockResolvedValue({ logs: [attempt], limit: 50 })
    const state = await setupView()
    const load = state.loadLogs as () => Promise<void>
    await load()
    fetch.mockRejectedValue(new Error('读取日志失败'))
    await load()
    expect((state.requestLogs as Ref<RequestLogEntry[]>).value).toEqual([attempt])
    expect((state.error as Ref<string>).value).toContain('读取日志失败')
    expect((state.loading as Ref<boolean>).value).toBe(false)
  })
})
