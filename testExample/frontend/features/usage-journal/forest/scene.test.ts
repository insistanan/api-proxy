// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { SceneRenderer } from '@/features/usage-journal/forest/render/scene'
import type { Atlas } from '@/features/usage-journal/forest/render/atlas'
import type { ForestScene, ForestTree } from '@/types/forest'

const { drawTree, drawCompanion } = vi.hoisted(() => ({ drawTree: vi.fn(), drawCompanion: vi.fn() }))
vi.mock('@/features/usage-journal/forest/render/tree', () => ({ drawTree, drawCareMarker: vi.fn() }))
vi.mock('@/features/usage-journal/forest/render/companions', () => ({ drawCompanion, isGroundCompanion: () => true }))
vi.mock('@/features/usage-journal/forest/render/ground', () => ({
  GroundCache: class {
    draw() {}
  }
}))
vi.mock('@/features/usage-journal/forest/render/terrain', () => ({ drawTerrain: vi.fn(), drawLandmark: vi.fn() }))
const context = () =>
  ({
    save: vi.fn(),
    restore: vi.fn(),
    scale: vi.fn(),
    translate: vi.fn(),
    drawImage: vi.fn()
  }) as unknown as CanvasRenderingContext2D
const tree = (id: number, x = 200): ForestTree => ({
  id,
  kind: 'usage',
  style: 0,
  name: '',
  x,
  y: 200,
  variant: 0,
  planted: 0,
  condition: 'healthy',
  conditionRevision: 0,
  assetVersion: 2,
  accessory: ''
})
const scene = (trees: ForestTree[]): ForestScene =>
  ({
    revision: 1,
    trees,
    companions: [],
    bounds: { forestRadius: 1200, minTreeSpacing: 40 },
    exclusions: [],
    terrain: { landmarks: [] }
  }) as unknown as ForestScene
const camera = { x: 0, y: 0, zoom: 0.2 },
  size = { width: 600, height: 400 }
const options = { dark: false, selected: 0, hover: 0, now: 0, reducedMotion: false }
afterEach(() => {
  vi.restoreAllMocks()
  vi.clearAllMocks()
})

describe('森林场景缓存与入场生命周期', () => {
  it('平移复用远景，场景更新后使用新树状态与伴生物', () => {
    vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockImplementation(() => context() as never)
    const renderer = new SceneRenderer(scene([tree(1)]), {} as Atlas)
    renderer.prepare(camera, size)
    drawTree.mockClear()
    renderer.draw(context(), camera, size, options)
    renderer.draw(context(), { ...camera, x: 10 }, size, options)
    expect(drawTree).not.toHaveBeenCalled()
    const updated = scene([{ ...tree(1), condition: 'destroyed' }])
    updated.companions = [{ id: 'stones:0', treeId: 1, type: 'stones', round: 0, at: 0 }]
    renderer.update(updated, 0)
    renderer.draw(context(), camera, size, options)
    expect(drawTree.mock.calls.some(call => call[2].id === 1 && call[2].condition === 'destroyed')).toBe(true)
    expect(drawCompanion.mock.calls.some(call => call[2].type === 'stones')).toBe(true)
  })
  it('入场期间和编辑预览绕过远景缓存，保留实时状态和纵向遮挡次序', () => {
    vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockImplementation(() => context() as never)
    const original = tree(1),
      added = { ...tree(2), y: 100 }
    const renderer = new SceneRenderer(scene([original]), {} as Atlas)
    renderer.update(scene([original, added]), 100)
    expect(renderer.draw(context(), camera, size, { ...options, now: 200 })).toBe(true)
    expect(drawTree.mock.calls.map(call => call[2].id)).toEqual([2, 1])
    drawTree.mockClear()
    const preview = { ...original, x: 300, y: 50 }
    renderer.draw(context(), camera, size, { ...options, preview, now: 600 })
    expect(drawTree.mock.calls.map(call => call[2])).toEqual([preview, added])
    drawTree.mockClear()
    renderer.draw(context(), camera, size, { ...options, now: 700 })
    drawTree.mockClear()
    renderer.draw(context(), camera, size, { ...options, now: 800 })
    expect(drawTree).not.toHaveBeenCalled()
  })
  it.each([false, true])('屏外入场最终结束，减少动态效果=%s，不会一直禁用缓存', reducedMotion => {
    vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockImplementation(() => context() as never)
    const renderer = new SceneRenderer(scene([tree(1)]), {} as Atlas)
    renderer.update(scene([tree(1), tree(2, 100000)]), 0)
    renderer.draw(context(), camera, size, { ...options, reducedMotion, now: 500 })
    drawTree.mockClear()
    expect(renderer.draw(context(), camera, size, { ...options, reducedMotion, now: 600 })).toBe(false)
    expect(drawTree).not.toHaveBeenCalled()
  })
})
