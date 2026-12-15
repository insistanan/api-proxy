// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, disposePinia, setActivePinia } from 'pinia'
import { apiRequest } from '@/shared/services/http'
import { forestApi, useForest } from '@/features/usage-journal/forest/store'
import type { ForestScene, ForestWorld } from '@/types/forest'
vi.mock('@/shared/services/http', async importOriginal => ({
  ...(await importOriginal<object>()),
  apiRequest: vi.fn()
}))
let pinia: ReturnType<typeof createPinia>
beforeEach(() => {
  pinia = createPinia()
  setActivePinia(pinia)
  vi.clearAllMocks()
})
afterEach(() => {
  disposePinia(pinia)
  vi.restoreAllMocks()
})
const scene = (revision: number) => ({ revision, trees: [] }) as unknown as ForestScene
describe('森林场景同步', () => {
  it('相同 revision 不再拉取，变化时携带 since，204 保留已加载场景', async () => {
    const store = useForest(),
      read = vi.spyOn(forestApi, 'scene')
    read.mockResolvedValueOnce(scene(1)).mockResolvedValueOnce(null).mockResolvedValueOnce(scene(2))
    store.world = { revision: 1 } as ForestWorld
    await store.loadScene()
    await store.loadScene()
    expect(read).toHaveBeenCalledTimes(1)
    store.world = { revision: 2 } as ForestWorld
    await store.loadScene()
    expect(read).toHaveBeenLastCalledWith(1)
    expect(store.scene?.revision).toBe(1)
    await store.loadScene()
    expect(store.scene?.revision).toBe(2)
    read.mockResolvedValueOnce(scene(2))
    await store.loadScene(true)
    expect(read).toHaveBeenLastCalledWith(undefined)
  })
  it('乱序返回、实例清理和认证重置后的旧请求都不能回填', async () => {
    const store = useForest(),
      read = vi.spyOn(forestApi, 'scene')
    let old!: (value: ForestScene) => void
    read
      .mockReturnValueOnce(
        new Promise(resolve => {
          old = resolve
        })
      )
      .mockResolvedValueOnce(scene(2))
    const first = store.loadScene()
    await store.loadScene()
    old(scene(1))
    await first
    expect(store.scene?.revision).toBe(2)
    read.mockReturnValueOnce(
      new Promise(resolve => {
        old = resolve
      })
    )
    const clearing = store.loadScene(true)
    store.clearScene()
    old(scene(3))
    await clearing
    expect(store.scene).toBeUndefined()
    read.mockReturnValueOnce(
      new Promise(resolve => {
        old = resolve
      })
    )
    const resetting = store.loadScene(true)
    store.reset()
    old(scene(4))
    await resetting
    expect(store.scene).toBeUndefined()
  })
  it('场景读取失败保留旧场景并向调用方返回错误', async () => {
    const store = useForest(),
      read = vi.spyOn(forestApi, 'scene')
    read.mockResolvedValueOnce(scene(1))
    await store.loadScene()
    read.mockRejectedValueOnce(new Error('网络失败'))
    await expect(store.loadScene(true)).rejects.toThrow('网络失败')
    expect(store.scene?.revision).toBe(1)
  })
  it('自动休息使用计时 revision，旧响应不覆盖更新的计时', async () => {
    const store = useForest()
    store.timer = { revision: 7, serverNow: 10 } as ForestWorld['timer']
    const command = vi
      .spyOn(forestApi, 'autoBreak')
      .mockResolvedValue({ revision: 8, serverNow: 20 } as ForestWorld['timer'])
    await store.autoBreak('snooze')
    expect(command).toHaveBeenCalledWith('snooze', 7)
    expect(store.timer.revision).toBe(8)
    vi.mocked(apiRequest).mockResolvedValueOnce({ revision: 6, serverNow: 30 })
    await store.refreshTimer()
    expect(store.timer.revision).toBe(8)
  })
})
