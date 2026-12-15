// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { FarCache } from '@/features/usage-journal/forest/render/far-cache'

const size = { width: 100, height: 100 }
const camera = (tile: number) => ({ x: tile * 1024 + 512, y: 512, zoom: 0.2 })
afterEach(() => vi.restoreAllMocks())

describe('远景缓存容量与失效', () => {
  it('反复平移复用分块，容量达到 64 后淘汰最久未使用块，clear 强制重建', () => {
    vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue({ scale: vi.fn(), translate: vi.fn() } as never)
    const cache = new FarCache(),
      paint = vi.fn()
    cache.draw(null, camera(0), size, paint)
    cache.draw(null, camera(0), size, paint)
    expect(paint).toHaveBeenCalledTimes(1)
    for (let i = 1; i < 64; i++) cache.draw(null, camera(i), size, paint)
    cache.draw(null, camera(0), size, paint)
    expect(paint).toHaveBeenCalledTimes(64)
    cache.draw(null, camera(64), size, paint)
    cache.draw(null, camera(0), size, paint)
    expect(paint).toHaveBeenCalledTimes(65)
    cache.draw(null, camera(1), size, paint)
    expect(paint).toHaveBeenCalledTimes(66)
    cache.clear()
    cache.draw(null, camera(0), size, paint)
    expect(paint).toHaveBeenCalledTimes(67)
  })
  it('无法创建分块绘制上下文时暴露错误，不缓存空白画面', () => {
    vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue(null)
    expect(() => new FarCache().draw(null, camera(0), size, vi.fn())).toThrow('浏览器无法缓存森林远景')
  })
})
