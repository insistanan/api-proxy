// @vitest-environment jsdom
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { effectScope, nextTick, reactive, type EffectScope } from 'vue'
import { useChannelPoolLayout } from '@/features/channels/composables/useChannelPoolLayout'
import { channelsApi } from '@/features/channels/services/channels'
import { useChannelStore } from '@/features/channels/stores/channel'
import { ApiError } from '@/shared/services/http'
import { useAuthStore } from '@/shared/stores/auth'
import type { ApiTab, Channel } from '@/types'

vi.mock('vue-router', () => ({
  useRouter: () => ({ currentRoute: { value: { params: {} } } })
}))

let scope: EffectScope
beforeEach(() => {
  setActivePinia(createPinia())
  scope = effectScope()
  vi.useFakeTimers()
})
afterEach(() => {
  scope.stop()
  vi.useRealTimers()
  vi.restoreAllMocks()
})

function channel(id: string, priority: number): Channel {
  return {
    id,
    priority,
    index: priority,
    name: id,
    poolId: 'default',
    serviceType: 'openai',
    baseUrl: 'https://example.com',
    apiKeys: [],
    status: 'active',
    maxConcurrency: 5,
    maxBranchConcurrency: 3
  }
}
function openLayout() {
  const store = useChannelStore()
  for (const kind of ['messages', 'chat'] as const) {
    store.channelPoolsMap[kind] = [{ id: 'default', name: '默认', modelMatcher: '*', priority: 0 }]
  }
  const props = reactive({ channels: [channel('first', 0), channel('second', 1)], channelType: 'messages' as ApiTab })
  const read = vi.spyOn(store, 'refreshChannels').mockImplementation(async () => {
    props.channels = [channel('second', 0), channel('first', 1)]
    await nextTick()
  })
  const pools = vi.spyOn(store, 'refreshChannelPools').mockResolvedValue(undefined)
  const put = vi.spyOn(channelsApi, 'saveChannelPoolLayout').mockResolvedValue(undefined)
  const emit = vi.fn()
  const page = scope.run(() => useChannelPoolLayout(props, emit))!
  page.moveChannel(page.poolViews.value[0], 0, page.poolViews.value[0], '')
  return { page, props, read, pools, put, emit }
}
const order = (page: ReturnType<typeof useChannelPoolLayout>) => page.poolViews.value[0].channels.map(item => item.id)

it.each(['连接中断', '已提交', '修订冲突'])('%s 后重读失败只能重读，不能重发拖拽保存', async outcome => {
  const { page, put, read, pools, emit } = openLayout()
  const failure =
    outcome === '连接中断'
      ? new TypeError('连接中断')
      : outcome === '已提交'
        ? new ApiError('收尾失败', 500, undefined, 'CONFIG_COMMITTED', true)
        : new ApiError('配置已变化', 409)
  put.mockRejectedValueOnce(failure)
  read.mockRejectedValueOnce(new Error('读取失败')).mockRejectedValueOnce(new Error('仍不可读'))
  await page.saveLayout()
  expect(page.poolError.value).toContain('读取失败')
  expect(order(page)).toEqual(['second', 'first'])
  expect(emit).not.toHaveBeenCalledWith('success', expect.anything())
  await page.saveLayout()
  page.scheduleLayoutSave()
  await vi.advanceTimersByTimeAsync(0)
  expect(put).toHaveBeenCalledOnce()
  await page.loadPools()
  expect(page.poolError.value).toContain('仍不可读')
  await page.loadPools()
  expect(page.poolError.value).toBe('')
  expect(read).toHaveBeenCalledTimes(3)
  expect(pools).toHaveBeenCalledOnce()
  expect(put).toHaveBeenCalledOnce()
  expect(order(page)).toEqual(['second', 'first'])
})

it('成功写入后刷新失败保留已提交状态，恢复读取不重新保存', async () => {
  const { page, put, read, emit } = openLayout()
  read.mockRejectedValueOnce(new Error('读取失败'))
  expect(await page.saveLayout()).toBe(true)
  expect(emit).toHaveBeenCalledWith('success', '分组故障转移顺序已保存')
  expect(page.poolError.value).toContain('顺序已写入')
  await page.loadPools()
  expect(page.poolError.value).toBe('')
  expect(put).toHaveBeenCalledOnce()
})

it('跨组事件合并一次写入，明确拒绝后恢复上次生效布局', async () => {
  const { page, put, read } = openLayout()
  put.mockRejectedValueOnce(new ApiError('分组不存在', 400))
  page.scheduleLayoutSave()
  page.scheduleLayoutSave()
  await vi.advanceTimersByTimeAsync(0)
  expect(put).toHaveBeenCalledExactlyOnceWith('messages', [{ poolId: 'default', channelIds: ['second', 'first'] }])
  expect(read).not.toHaveBeenCalled()
  expect(order(page)).toEqual(['first', 'second'])
  expect(page.poolError.value).toBe('')
})

it.each(['离页', '切换登录', '切换协议'])('%s 后旧保存不能刷新、通知或覆盖当前列表', async transition => {
  const { page, put, read, props, emit } = openLayout()
  let finish!: () => void
  put.mockImplementationOnce(
    () =>
      new Promise<void>(resolve => {
        finish = resolve
      })
  )
  const pending = page.saveLayout()
  if (transition === '离页') scope.stop()
  else if (transition === '切换登录') useAuthStore().setApiKey(null)
  else {
    props.channelType = 'chat'
    await nextTick()
    await page.waitForLoad()
    props.channelType = 'messages'
    await nextTick()
    await page.waitForLoad()
  }
  finish()
  expect(await pending).toBe(false)
  expect(read).not.toHaveBeenCalled()
  expect(emit).not.toHaveBeenCalled()
  expect(page.layoutSaving.value).toBe(false)
  if (transition !== '切换协议') expect(page.poolViews.value).toEqual([])
  else expect(order(page)).toEqual(['first', 'second'])
  await vi.advanceTimersByTimeAsync(100)
  expect(put).toHaveBeenCalledOnce()
})

it('切换登录后丢弃迟到的分组读取错误', async () => {
  const { page, pools } = openLayout()
  let fail!: (error: Error) => void
  pools.mockImplementationOnce(
    () =>
      new Promise<void>((_resolve, reject) => {
        fail = reject
      })
  )
  const pending = page.loadPools()
  useAuthStore().setApiKey(null)
  fail(new Error('旧会话读取失败'))
  await pending
  expect(page.poolError.value).toBe('')
  expect(page.loading.value).toBe(false)
  expect(page.poolViews.value).toEqual([])
})
