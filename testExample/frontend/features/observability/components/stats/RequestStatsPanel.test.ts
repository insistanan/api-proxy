// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createApp, nextTick, type App, type Ref, type SetupContext } from 'vue'
import { createPinia } from 'pinia'
import { observabilityApi } from '@/api/observability'
import { useAuthStore } from '@/shared/stores/auth'
import RequestStatsPanel from '@/features/observability/components/stats/RequestStatsPanel.vue'
import type { RequestStatsResponse } from '@/types/metrics'

type State = Record<string, unknown>
const apps: App[] = []
const response = (from = '2026-11-30T00:00:00Z'): RequestStatsResponse => ({
  from,
  to: '2026-11-30T01:00:00Z',
  interval: '1m0s',
  retentionDays: 30,
  summary: {
    totalRequests: 0,
    totalCalls: 0,
    totalSuccess: 0,
    totalFailure: 0,
    totalRetried: 0,
    retryRate: 0,
    totalInputTokens: 0,
    totalOutputTokens: 0,
    totalCacheCreationTokens: 0,
    totalCacheReadTokens: 0,
    avgSuccessRate: 0,
    cacheHitRate: 0,
    avgDurationMs: 0,
    p50DurationMs: 0,
    p95DurationMs: 0,
    maxDurationMs: 0,
    avgFirstTokenMs: 0,
    p50FirstTokenMs: 0,
    p95FirstTokenMs: 0,
    avgTps: 0,
    durationSamples: 0,
    firstTokenSamples: 0,
    duration: '24h'
  },
  dataPoints: [],
  channels: [],
  models: [],
  errors: [],
  protocols: [],
  statuses: [],
  upstreams: [],
  keys: [],
  facets: { channels: [], models: [] }
})

function setupPanel() {
  let state!: State
  const setup = (RequestStatsPanel as unknown as { setup: (props: object, context: SetupContext) => State }).setup
  // 保留真实挂载与 watch 生命周期，只跳过模板和图表的 DOM 实现。
  const app = createApp({
    setup(_props, context) {
      state = setup(
        { apiType: '', compact: false, showTitle: true, showProtocol: true, defaultDuration: '24h' },
        { ...context, expose: vi.fn() }
      )
      return () => null
    }
  })
  const pinia = createPinia()
  app.use(pinia)
  app.mount(document.createElement('div'))
  apps.push(app)
  return { state, auth: useAuthStore(pinia) }
}

beforeEach(() => {
  vi.useFakeTimers()
  localStorage.clear()
})
afterEach(() => {
  apps.splice(0).forEach(app => app.unmount())
  vi.clearAllTimers()
  vi.useRealTimers()
  vi.restoreAllMocks()
})

describe('统计查询调度', () => {
  it('只加载一次初始结果，排序不请求，连动筛选合并为一次查询', async () => {
    const fetch = vi.spyOn(observabilityApi, 'getRequestStats').mockResolvedValue(response())
    const { state } = setupPanel()
    await nextTick()
    expect(fetch).toHaveBeenCalledTimes(1)
    ;(state.dimensionSort as Ref<string>).value = 'tokens'
    await nextTick()
    expect(fetch).toHaveBeenCalledTimes(1)
    const dimensions = state.dimensions as { channel: string; model: string }
    dimensions.channel = '渠道 A'
    dimensions.model = '模型 A'
    await nextTick()
    dimensions.model = '模型 B'
    await nextTick()
    await vi.advanceTimersByTimeAsync(200)
    expect(fetch).toHaveBeenCalledTimes(2)
    expect(fetch).toHaveBeenLastCalledWith(
      expect.objectContaining({ channel: '渠道 A', model: '模型 B' }),
      expect.any(AbortSignal)
    )
  })

  it('筛选改变立即取消旧请求，旧结果不能覆盖新结果', async () => {
    let finishOld!: (value: RequestStatsResponse) => void
    const fetch = vi
      .spyOn(observabilityApi, 'getRequestStats')
      .mockImplementationOnce(
        () =>
          new Promise(resolve => {
            finishOld = resolve
          })
      )
      .mockResolvedValue(response('2026-11-29T00:00:00Z'))
    const { state } = setupPanel()
    const signal = fetch.mock.calls[0]![1]!
    ;(state.dimensions as { channel: string }).channel = '新渠道'
    await nextTick()
    expect(signal.aborted).toBe(true)
    await vi.advanceTimersByTimeAsync(200)
    finishOld(response())
    await nextTick()
    const loaded = state.loaded as Ref<{ result: RequestStatsResponse }>
    expect(loaded.value.result.from).toBe('2026-11-29T00:00:00Z')
  })

  it('刷新沿用已应用范围，自定义时间草稿不触发请求或改变范围', async () => {
    const fetch = vi.spyOn(observabilityApi, 'getRequestStats').mockResolvedValue(response())
    const { state } = setupPanel()
    await nextTick()
    ;(state.selectedDuration as Ref<string>).value = 'custom'
    ;(state.fromTime as Ref<string>).value = '2026-11-29T10:00'
    ;(state.toTime as Ref<string>).value = '2026-11-29T11:00'
    await nextTick()
    expect(fetch).toHaveBeenCalledTimes(1)
    ;(state.applyCustomRange as () => void)()
    await nextTick()
    await vi.advanceTimersByTimeAsync(200)
    const applied = fetch.mock.calls[fetch.mock.calls.length - 1]![0]!
    expect(applied.from).toBe(new Date('2026-11-29T10:00').toISOString())
    expect(applied.to).toBe(new Date('2026-11-29T11:00').toISOString())
    ;(state.fromTime as Ref<string>).value = '2026-11-01T10:00'
    await (state.refreshData as (silent: boolean) => Promise<void>)(true)
    expect(fetch.mock.calls[fetch.mock.calls.length - 1]![0]).toEqual(applied)
  })

  it('认证代次变化后清除统计并拒绝迟到回填', async () => {
    let finish!: (value: RequestStatsResponse) => void
    vi.spyOn(observabilityApi, 'getRequestStats').mockImplementation(
      () =>
        new Promise(resolve => {
          finish = resolve
        })
    )
    const { state, auth } = setupPanel()
    auth.setApiKey('new-session')
    finish(response())
    await nextTick()
    expect((state.loaded as Ref<unknown>).value).toBeNull()
    expect((state.loading as Ref<boolean>).value).toBe(false)
  })
})
