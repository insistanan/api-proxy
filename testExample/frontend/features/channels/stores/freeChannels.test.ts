// @vitest-environment jsdom
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { useFreeChannelsStore } from '@/features/channels/stores/freeChannels'

const initial = { kilo: { enabled: true, models: ['a', 'b'] } }
const saved = { kilo: { enabled: true, models: ['b', 'a'], manualOrder: true } }

beforeEach(() => {
  setActivePinia(createPinia())
})
afterEach(() => {
  vi.unstubAllGlobals()
})

describe('免费分组共享模型顺序', () => {
  it('提交完整顺序和编辑前的基线，拿到生效值后才更新共享配置', async () => {
    const fetch = vi.fn().mockResolvedValueOnce(Response.json(initial)).mockResolvedValueOnce(Response.json(saved))
    vi.stubGlobal('fetch', fetch)
    const free = useFreeChannelsStore()
    await free.refresh()
    const pending = free.setModelOrder(['b', 'a'])
    expect(free.config).toEqual(initial)
    await pending
    expect(JSON.parse(fetch.mock.calls[1][1].body)).toEqual({
      modelOrder: { expectedModels: ['a', 'b'], expectedManualOrder: false, models: ['b', 'a'], automatic: false }
    })
    expect(free.config).toEqual(saved)
  })

  it.each([
    [409, { error: '配置版本冲突' }],
    [500, { error: '收尾失败', committed: true }],
    [200, {}]
  ] as const)('保存结果需要核对时先重读，阻止重复写入 %#', async (status, body) => {
    const fetch = vi
      .fn()
      .mockResolvedValueOnce(Response.json(initial))
      .mockResolvedValueOnce(Response.json(body, { status }))
      .mockResolvedValueOnce(Response.json(saved))
    vi.stubGlobal('fetch', fetch)
    const free = useFreeChannelsStore()
    await free.refresh()
    await expect(free.setModelOrder(['b', 'a'])).rejects.toThrow()
    await expect(free.setModelOrder(['b', 'a'])).rejects.toThrow('请先刷新')
    expect(fetch).toHaveBeenCalledTimes(2)
    await free.refresh()
    expect(free.reloadRequired).toBe(false)
    expect(free.config).toEqual(saved)
  })
})
