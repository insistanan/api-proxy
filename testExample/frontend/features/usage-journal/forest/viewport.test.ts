import { describe, expect, it } from 'vitest'
import { flight, screenToWorld, worldToScreen, zoomAt, selectionCamera } from '@/features/usage-journal/forest/render/viewport'
import { hitTree, placementIssue, TreeIndex } from '@/features/usage-journal/forest/hit-test'
import type { ForestScene, ForestTree } from '@/types/forest'
const tree = (id: number, x: number, y: number): ForestTree => ({ id, x, y, kind: 'usage', style: 0, name: '', variant: 0, accessory: '', planted: 0, condition: 'healthy', conditionRevision: 0, assetVersion: 2 })
describe('连续森林相机与空间行为', () => {
  it('指针缩放固定指向的世界位置，转换可逆，缩放受限', () => {
    const camera = { x: 70, y: -200, zoom: .9 }, size = { width: 900, height: 600 }, pointer = { x: 210, y: 92 }
    const before = screenToWorld(pointer, camera, size)
    for (const zoom of [.01, .5, 3, 99]) {
      const next = zoomAt(camera, zoom, pointer, size)
      const after = screenToWorld(pointer, next, size)
      expect(after.x).toBeCloseTo(before.x); expect(after.y).toBeCloseTo(before.y)
      expect(worldToScreen(before, next, size)).toEqual({ x: expect.closeTo(pointer.x), y: expect.closeTo(pointer.y) })
      expect(next.zoom).toBeGreaterThanOrEqual(.2); expect(next.zoom).toBeLessThanOrEqual(4)
    }
  })
  it('飞行精确到达终点，树木避开右侧栏与底部抽屉', () => {
    const from = { x: 0, y: 0, zoom: .4 }, target = { x: 200, y: 300 }, size = { width: 1000, height: 680 }
    const desktop = selectionCamera(target, from, size, false), mobile = selectionCamera(target, from, size, true)
    expect(flight(from, desktop, 1)).toEqual(desktop)
    expect(flight(from, desktop, 0)).toEqual(from)
    expect(worldToScreen(target, desktop, size).x).toBeLessThan((size.width - 340) / 2 + 1)
    expect(worldToScreen(target, mobile, size).y).toBeLessThan(size.height / 2)
  })
  it('重叠树命中前景，基线相同时取较大 id', () => {
    const trees = [tree(4, 0, 10), tree(2, 0, 30), tree(3, 0, 30)]
    expect(hitTree({ x: 0, y: 0 }, trees, () => ({ left: -10, right: 10, top: -10, bottom: 10 }))?.id).toBe(3)
    expect(hitTree({ x: 50, y: 50 }, trees, () => ({ left: -10, right: 10, top: -10, bottom: 10 }))).toBeUndefined()
  })
  it('格子查询跨负坐标和边界且不漏树', () => {
    const trees = [tree(1, -160, -160), tree(2, -1, 0), tree(3, 160, 100), tree(4, 500, 500)]
    expect(new TreeIndex(trees).visible(-160, -160, 160, 100).map(t => t.id).sort()).toEqual([1, 2, 3])
  })
  it('落点以圆形半径、最小间距和圆/胶囊排斥区校验，自身不占位', () => {
    const scene = { bounds: { forestRadius: 240, minTreeSpacing: 40 }, trees: [tree(1, 130, 0), tree(2, 190, 0)], exclusions: [{ kind: 'circle', a: { x: 0, y: 0 }, b: { x: 0, y: 0 }, radius: 120 }, { kind: 'capsule', a: { x: 130, y: 100 }, b: { x: 200, y: 100 }, radius: 12 }] } as ForestScene
    expect(placementIssue({ x: 130, y: 0 }, 1, scene)).toBe('')
    expect(placementIssue({ x: 150, y: 0 }, 1, scene)).toBe('')
    expect(placementIssue({ x: 151, y: 0 }, 1, scene)).toContain('太近')
    for (const p of [{ x: 0, y: 0 }, { x: 160, y: 100 }, { x: 125, y: 100 }]) expect(placementIssue(p, 1, scene)).toContain('留给')
    for (const p of [{ x: 200, y: 200 }, { x: NaN, y: 0 }]) expect(placementIssue(p, 1, scene)).toContain('范围')
  })
})
