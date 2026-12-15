import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { createSSRApp, nextTick, type Ref, type SetupContext } from 'vue'
import { renderToString } from '@vue/server-renderer'
import { observabilityApi } from '@/api/observability'
import { useLogsStore } from '@/features/observability/stores/logs'
import type { SystemLogDetail, SystemLogSummary } from '@/types/logs'
import ConversationLogTimeline from '@/features/observability/components/conversation/ConversationLogTimeline.vue'

vi.mock('@/shared/stores/auth', () => ({ useAuthStore: () => ({ apiKey: null, clearAuth: vi.fn() }) }))
type State = Record<string, unknown>
type Props = { groupKey: string; requests: SystemLogSummary[] }
const get = <T>(state: State, key: string) => (state[key] as Ref<T>).value
const summary = (id: string, order = 1): SystemLogSummary => ({
  requestId: id,
  conversationId: 'conversation',
  timestamp: '',
  unixMilli: order,
  startedAt: order,
  apiType: 'messages',
  phases: [],
  stream: false,
  truncated: false,
  status: 'completed'
})
const detail = (id: string, order = 1): SystemLogDetail => ({
  requestId: id,
  summary: summary(id, order),
  trafficLogs: [
    {
      requestId: id,
      timestamp: '',
      phase: 'client_request',
      body: JSON.stringify({
        system: '公共提示',
        messages: Array.from({ length: order }, (_, index) => ({ role: 'user', content: `消息${index + 1}` }))
      })
    }
  ]
})

async function mountSetup(props: Props) {
  let state!: State
  const setup = (ConversationLogTimeline as unknown as { setup: (_props: object, _context: SetupContext) => State })
    .setup
  await renderToString(
    createSSRApp({
      setup(_props, context) {
        state = setup(props, { ...context, expose: vi.fn() })
        return () => null
      }
    })
  )
  await nextTick()
  return state
}

beforeEach(() => setActivePinia(createPinia()))
afterEach(() => vi.restoreAllMocks())

describe('会话时间线按需加载', () => {
  it('并发请求分别计时，结束后使用固定耗时，缺失时间不伪造耗时', async () => {
    const requests = [
      { ...summary('main'), status: 'processing', startedAt: 1000, promptPreview: '检查主线问题' },
      { ...summary('side', 2), status: 'retrying', startedAt: 61000, promptPreview: '检查旁路问题' }
    ]
    vi.spyOn(observabilityApi, 'getSystemLog').mockImplementation(id =>
      Promise.resolve({ ...detail(id), summary: requests.find(item => item.requestId === id)! })
    )
    const state = await mountSetup({ groupKey: 'conversation', requests })
    await (state.loadOpened as () => Promise<void>)()
    const duration = state.requestDuration as (item: SystemLogSummary) => string
    ;(state.now as Ref<number>).value = 66000
    expect(duration(requests[0]!)).toBe('已运行 1分5秒')
    expect(duration(requests[1]!)).toBe('已运行 5秒')
    expect(get<{ summary: SystemLogSummary }[]>(state, 'rows').map(row => row.summary.promptPreview)).toEqual([
      '检查主线问题',
      '检查旁路问题'
    ])
    ;(state.now as Ref<number>).value = 126000
    expect(duration(requests[0]!)).toBe('已运行 2分5秒')
    expect(duration({ ...requests[1]!, status: 'completed', endedAt: 66000, durationMs: 5000 })).toBe('耗时 5秒')
    expect(duration({ ...requests[1]!, status: 'completed', endedAt: 61000, durationMs: 0 })).toBe('耗时 0秒')
    expect(duration({ ...requests[1]!, status: 'cancelled', endedAt: 65000 })).toBe('耗时 4秒')
    expect(duration({ ...requests[1]!, status: 'interrupted' })).toBe('耗时未知')
    expect(duration({ ...requests[1]!, startedAt: undefined })).toBe('耗时未知')
  })

  it('折叠调用的旧详情不能覆盖最新终态和耗时', async () => {
    const requests = [{ ...summary('done'), endedAt: 5001, durationMs: 5000 }, summary('latest', 2)]
    vi.spyOn(observabilityApi, 'getSystemLog').mockImplementation(id =>
      Promise.resolve({ ...detail(id), summary: { ...summary(id), status: 'processing' } })
    )
    const state = await mountSetup({ groupKey: 'conversation', requests })
    await (state.loadOpened as () => Promise<void>)()
    const row = get<{ active: boolean; summary: SystemLogSummary; status: { label: string } }[]>(state, 'rows')[0]!
    expect(row.active).toBe(false)
    expect(row.status.label).toBe('已完成')
    expect((state.requestDuration as (item: SystemLogSummary) => string)(row.summary)).toBe('耗时 5秒')
  })

  it('只加载展开轮次及前序，重复刷新复用正文', async () => {
    const requests = Array.from({ length: 6 }, (_, index) => summary(String(index + 1), index + 1))
    const fetch = vi
      .spyOn(observabilityApi, 'getSystemLog')
      .mockImplementation(id => Promise.resolve(detail(id, Number(id))))
    const state = await mountSetup({ groupKey: 'conversation', requests })
    await (state.loadOpened as () => Promise<void>)()
    expect(fetch.mock.calls.map(([id]) => id).sort()).toEqual(['5', '6'])
    expect(get<unknown[]>(state, 'rows')).toHaveLength(3)
    await (state.loadOpened as () => Promise<void>)()
    expect(fetch).toHaveBeenCalledTimes(2)
    const rows = get<{ delta?: { body: string } }[]>(state, 'rows')
    expect(JSON.parse(rows[2]!.delta!.body).messages).toEqual([{ role: 'user', content: '消息6' }])
  })

  it('加载更早摘要时不下载折叠轮次正文', async () => {
    const requests = Array.from({ length: 6 }, (_, index) => summary(String(index + 1), index + 1))
    const fetch = vi
      .spyOn(observabilityApi, 'getSystemLog')
      .mockImplementation(id => Promise.resolve(detail(id, Number(id))))
    const state = await mountSetup({ groupKey: 'conversation', requests })
    await (state.loadOpened as () => Promise<void>)()
    await (state.loadEarlier as () => Promise<void>)()
    expect(get<unknown[]>(state, 'rows')).toHaveLength(6)
    expect(fetch).toHaveBeenCalledTimes(2)
  })

  it('一轮读取失败不阻断前序加载，重试后清除错误', async () => {
    const fetch = vi
      .spyOn(observabilityApi, 'getSystemLog')
      .mockImplementation(id => (id === 'bad' ? Promise.reject(new Error('读取失败')) : Promise.resolve(detail(id))))
    const state = await mountSetup({ groupKey: 'conversation', requests: [summary('ok'), summary('bad', 2)] })
    await (state.loadOpened as () => Promise<void>)()
    const store = useLogsStore()
    expect(store.detailErrors.bad).toBe('读取失败')
    expect(store.details.ok).toBeDefined()
    fetch.mockImplementation(id => Promise.resolve(detail(id, id === 'bad' ? 2 : 1)))
    await (state.loadOpened as () => Promise<void>)()
    expect(store.detailErrors.bad).toBeUndefined()
    expect(store.details.bad).toBeDefined()
  })
})
