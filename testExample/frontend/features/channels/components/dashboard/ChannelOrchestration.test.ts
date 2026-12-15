// 执行真实组件 setup，验证稳定渠道身份、激活顺序与部分提交错误。
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createSSRApp, reactive, type Ref, type SetupContext } from 'vue'
import { renderToString } from '@vue/server-renderer'
import { ApiError } from '@/shared/services/http'
import type { Channel, ChannelMetrics } from '@/types'
import { channelsApi } from '@/api/channels'
import ChannelOrchestration from '@/features/channels/components/dashboard/ChannelOrchestration.vue'

const { refreshChannels } = vi.hoisted(() => ({ refreshChannels: vi.fn() }))
vi.mock('vue3-apexcharts', () => ({ default: {} }))
vi.mock('@/shared/stores/auth', () => ({ useAuthStore: () => ({ apiKey: null, clearAuth: vi.fn() }) }))
vi.mock('@/features/channels/stores/channel', () => ({ useChannelStore: () => ({ refreshChannels }) }))
vi.mock('vue-router', () => ({ useRouter: () => ({ push: vi.fn() }) }))

type State = Record<string, unknown>
const value = <T>(state: State, key: string) => (state[key] as Ref<T>).value
const put = <T>(state: State, key: string, next: T) => {
  ;(state[key] as Ref<T>).value = next
}
const run = (state: State) => (state.confirmPromotion as () => Promise<void>)()
const suspended: Channel = {
  id: 'suspended-id',
  name: '暂停渠道',
  serviceType: 'claude',
  baseUrl: 'https://example.com',
  apiKeys: [],
  index: 2,
  status: 'suspended'
}
const setupPromotion = async (dashboardMetrics: ChannelMetrics[] = []) => {
  let state!: State
  const emit = vi.fn()
  const setup = (ChannelOrchestration as unknown as { setup: (props: object, context: SetupContext) => State }).setup
  await renderToString(
    createSSRApp({
      setup(_props, context) {
        state = setup(
          { channels: [], currentChannelIndex: 0, channelType: 'messages', dashboardMetrics },
          { ...context, emit, expose: vi.fn() }
        )
        return () => null
      }
    })
  )
  const promotion = state.promotionEditor as State
  ;(promotion.openPromotionDialog as (_channel: Channel) => void)(suspended)
  return { state: { ...state, ...promotion }, emit }
}

const resume = vi.fn()
const status = vi.fn()
const promote = vi.fn()
const updateChannel = vi.fn()
beforeEach(() => {
  refreshChannels.mockReset().mockResolvedValue(undefined)
  resume.mockReset().mockResolvedValue(undefined)
  status.mockReset().mockResolvedValue(undefined)
  promote.mockReset().mockResolvedValue(undefined)
  updateChannel.mockReset().mockResolvedValue(undefined)
  const factory = channelsApi.channelApi.bind(channelsApi)
  vi.spyOn(channelsApi, 'channelApi').mockImplementation(type => ({
    ...factory(type),
    resumeChannel: resume,
    setStatus: status,
    setPromotion: promote,
    updateChannel
  }))
})
afterEach(() => {
  vi.restoreAllMocks()
})

it('点击爱心只切换指定渠道的保活，写入期间重复点击不重复提交', async () => {
  const { state } = await setupPromotion()
  const toggle = state.toggleKeepalive as (channel: Channel) => Promise<void>
  await Promise.all([toggle(suspended), toggle(suspended)])
  await toggle({ ...suspended, cacheKeepalivePaused: true })
  expect(updateChannel.mock.calls).toEqual([
    [suspended.index, { cacheKeepalivePaused: true }, suspended.id],
    [suspended.index, { cacheKeepalivePaused: false }, suspended.id]
  ])
  expect(status).not.toHaveBeenCalled()
})

describe('手动恢复渠道', () => {
  it('相同指标快照复用引用，实际变化后才向子组件提供新快照', async () => {
    const metric: ChannelMetrics = {
      channelIndex: 2,
      requestCount: 4,
      successCount: 4,
      failureCount: 0,
      successRate: 100,
      errorRate: 0,
      consecutiveFailures: 0,
      latency: 0
    }
    const metrics = reactive([metric])
    const { state } = await setupPromotion(metrics)
    const getMetrics = state.getChannelMetrics as (index: number) => ChannelMetrics | undefined
    const original = getMetrics(2)
    metrics[0] = { ...metric }
    expect(getMetrics(2)).toBe(original)
    metrics[0] = { ...metric, activeConversations: 1 }
    expect(getMetrics(2)).not.toBe(original)
    expect(getMetrics(2)?.activeConversations).toBe(1)
    const grouped = getMetrics(2)
    metrics[0] = { ...metric, activeConversations: 1, activeBranches: 2, unidentifiedBranchConversations: 0 }
    expect(getMetrics(2)).not.toBe(grouped)
    expect(getMetrics(2)?.activeBranches).toBe(2)
    const title = state.channelConcurrencyTitle as (index: number) => string
    expect(title(2)).toContain('1 个会话，2 个活跃分支')
    metrics[0] = { ...metric, activeConversations: 1, activeBranches: 3, unidentifiedBranchConversations: 1 }
    expect(title(2)).toContain('占用 3 个并发')
    expect(title(2)).toContain('缺少分支标识')
    expect(title(2)).toContain('其请求逐个计数')
    metrics[0] = { ...metric, activeConversations: 1 }
    expect(title(2)).toBe('当前服务尚未提供分支并发统计')
  })

  it.each(['open', 'half_open'] as const)('配置为 active、运行时为 %s 时点击徽章直接恢复', async circuitState => {
    const { state, emit } = await setupPromotion([
      {
        channelIndex: 2,
        requestCount: 4,
        successCount: 0,
        failureCount: 4,
        successRate: 0,
        errorRate: 100,
        consecutiveFailures: 4,
        latency: 0,
        circuitState
      }
    ])
    const channel = { ...suspended, status: 'active' as const }
    await (state.toggleChannelPrimaryStatus as (_channel: Channel) => Promise<void>)(channel)
    expect(status).toHaveBeenCalledExactlyOnceWith(2, 'active', suspended.id)
    expect(resume).not.toHaveBeenCalled()
    expect(emit).toHaveBeenCalledWith('refresh')
    expect(channel.status).toBe('active')
  })

  it('恢复失败时显示错误', async () => {
    status.mockRejectedValue(new Error('状态写入失败'))
    const { state, emit } = await setupPromotion()
    await (state.resumeChannel as (_channel: Channel) => Promise<void>)(suspended)
    expect(emit).toHaveBeenCalledWith('error', expect.stringContaining('状态写入失败'))
    expect(emit).not.toHaveBeenCalledWith('refresh')
  })

  it('激活已提交但收尾失败时刷新并提示实际状态', async () => {
    status.mockRejectedValue(new ApiError('目录同步失败', 500, undefined, undefined, true))
    const { state, emit } = await setupPromotion()
    await (state.resumeChannel as (_channel: Channel) => Promise<void>)(suspended)
    expect(emit).toHaveBeenCalledWith('refresh')
    expect(emit).toHaveBeenCalledWith('error', expect.stringContaining('状态已写入'))
  })
})

describe('暂停渠道设置促销', () => {
  it('先提交 active 并由后端恢复熔断，再设置促销；不修改父级原数据', async () => {
    const { state, emit } = await setupPromotion()
    put(state, 'promotionDuration', 3)
    put(state, 'promotionCount', 2)
    await run(state)
    expect(resume).not.toHaveBeenCalled()
    expect(status).toHaveBeenCalledWith(2, 'active', suspended.id)
    expect(promote).toHaveBeenCalledWith(2, 180, 2, suspended.id)
    expect(status.mock.invocationCallOrder[0]).toBeLessThan(promote.mock.invocationCallOrder[0])
    expect(refreshChannels).toHaveBeenCalledWith('messages')
    expect(emit).toHaveBeenCalledWith('success', expect.stringContaining('任一限制达到即结束'))
    expect(suspended.status).toBe('suspended')
  })

  it('双零清除促销时保留暂停状态', async () => {
    const { state } = await setupPromotion()
    put(state, 'promotionDuration', 0)
    put(state, 'promotionCount', 0)
    await run(state)
    expect(resume).not.toHaveBeenCalled()
    expect(status).not.toHaveBeenCalled()
    expect(promote).toHaveBeenCalledWith(2, 0, 0, suspended.id)
  })

  it('恢复状态失败时不设置促销，并保留错误', async () => {
    status.mockRejectedValue(new Error('状态写入失败'))
    const { state } = await setupPromotion()
    await run(state)
    expect(promote).not.toHaveBeenCalled()
    expect(value<string>(state, 'promotionError')).toContain('状态写入失败')
    expect(value<Channel>(state, 'promotionChannel').status).toBe('suspended')
  })

  it('恢复状态已提交但收尾失败时标记 active，刷新并提示促销尚未设置', async () => {
    status.mockRejectedValue(new ApiError('目录同步失败', 500, undefined, undefined, true))
    const { state } = await setupPromotion()
    await run(state)
    expect(promote).not.toHaveBeenCalled()
    expect(value<Channel>(state, 'promotionChannel').status).toBe('active')
    expect(value<string>(state, 'promotionError')).toContain('促销尚未设置')
    expect(refreshChannels).toHaveBeenCalledWith('messages')
  })

  it('恢复成功后促销失败，保留已恢复提示并刷新', async () => {
    promote.mockRejectedValue(new Error('促销写入失败'))
    const { state } = await setupPromotion()
    await run(state)
    expect(value<string>(state, 'promotionError')).toContain('渠道已恢复，但促销设置失败')
    expect(refreshChannels).toHaveBeenCalledWith('messages')
  })

  it('促销已提交但收尾失败时关闭弹窗、提示刷新，避免重复提交', async () => {
    promote.mockRejectedValue(new ApiError('目录同步失败', 500, undefined, undefined, true))
    const { state, emit } = await setupPromotion()
    await run(state)
    expect(value<boolean>(state, 'showPromotionDialog')).toBe(false)
    expect(value<Channel | null>(state, 'promotionChannel')).toBeNull()
    expect(emit).toHaveBeenCalledWith('error', expect.stringContaining('请勿重复提交'))
    expect(refreshChannels).toHaveBeenCalledWith('messages')
  })
})
