// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createApp, h, nextTick, reactive } from 'vue'
import type { Channel } from '@/types'
import ChannelConcurrency from '@/features/channels/components/dashboard/ChannelConcurrency.vue'

vi.mock('@/features/channels/stores/freeChannels', () => ({ useFreeChannelsStore: () => ({}) }))
vi.mock('@/shared/stores/auth', () => ({ useAuthStore: () => ({ apiKey: null, clearAuth: vi.fn() }) }))

const cleanups: Array<() => void> = []
beforeEach(() => {
  vi.useFakeTimers()
  vi.setSystemTime(new Date('2026-12-09T03:00:00Z'))
  vi.spyOn(document, 'hidden', 'get').mockReturnValue(false)
})
afterEach(() => {
  cleanups.splice(0).forEach(cleanup => cleanup())
  vi.restoreAllMocks()
  vi.useRealTimers()
})

function mountCooldown(duration?: number) {
  const shared = reactive([
    {
      baseUrl: 'https://example.com',
      protocol: 'responses',
      keyIndex: 0,
      running: 0,
      limit: 9,
      queued: 0,
      cooldownUntil: duration === undefined ? undefined : Date.now() + duration
    }
  ])
  const channel: Channel = {
    id: 'channel',
    index: 0,
    name: '测试',
    serviceType: 'responses',
    baseUrl: 'https://example.com',
    apiKeys: [],
    maxConcurrency: 9
  }
  const root = document.createElement('div')
  const app = createApp({
    render: () => h(ChannelConcurrency, { channel, kind: 'responses', title: '分支统计', active: 0, shared })
  })
  app.mount(root)
  let mounted = true
  const unmount = () => {
    if (mounted) {
      app.unmount()
      mounted = false
    }
  }
  cleanups.push(unmount)
  return { root, shared, unmount }
}

describe('上游 429 冷却展示', () => {
  it('没有新快照也会在冷却到期时消失', async () => {
    const { root } = mountCooldown(1500)
    expect(root.textContent).toContain('冷却')
    await vi.advanceTimersByTimeAsync(1500)
    expect(root.textContent).not.toContain('冷却')
    expect(vi.getTimerCount()).toBe(0)
  })

  it('显示向上取整的剩余秒数，并解释未满并发仍需冷却', async () => {
    const { root } = mountCooldown(2500)
    expect(root.textContent).toContain('上游 429 冷却 3s')
    expect(root.textContent).toContain('上游 0/9')
    const badge = root.querySelector('span[title]')
    expect(badge?.getAttribute('title')).toContain('本地共享并发')
    expect(badge?.getAttribute('title')).toContain('并发未满也需等待')
    await vi.advanceTimersByTimeAsync(1000)
    expect(root.textContent).toContain('上游 429 冷却 2s')
  })

  it('新快照延长或取消冷却时立即更新，空闲时不计时', async () => {
    const { root, shared } = mountCooldown()
    expect(vi.getTimerCount()).toBe(0)
    shared[0].cooldownUntil = Date.now() + 1000
    await nextTick()
    expect(root.textContent).toContain('上游 429 冷却 1s')
    shared[0].cooldownUntil = Date.now() + 3000
    await nextTick()
    await vi.advanceTimersByTimeAsync(1000)
    expect(root.textContent).toContain('上游 429 冷却 2s')
    shared[0].cooldownUntil = undefined
    await nextTick()
    expect(root.textContent).not.toContain('冷却')
    expect(vi.getTimerCount()).toBe(0)
  })

  it('页面隐藏时停止计时，恢复可见立即校正过期状态', async () => {
    const { root } = mountCooldown(2500)
    vi.spyOn(document, 'hidden', 'get').mockReturnValue(true)
    document.dispatchEvent(new Event('visibilitychange'))
    expect(vi.getTimerCount()).toBe(0)
    await vi.advanceTimersByTimeAsync(3000)
    vi.spyOn(document, 'hidden', 'get').mockReturnValue(false)
    document.dispatchEvent(new Event('visibilitychange'))
    await nextTick()
    expect(root.textContent).not.toContain('冷却')
    expect(vi.getTimerCount()).toBe(0)
  })

  it('卸载时清除计时器及可见性监听', () => {
    const removeListener = vi.spyOn(document, 'removeEventListener')
    const { unmount } = mountCooldown(5000)
    expect(vi.getTimerCount()).toBe(1)
    unmount()
    expect(vi.getTimerCount()).toBe(0)
    expect(removeListener).toHaveBeenCalledWith('visibilitychange', expect.any(Function))
    document.dispatchEvent(new Event('visibilitychange'))
    expect(vi.getTimerCount()).toBe(0)
  })
})
