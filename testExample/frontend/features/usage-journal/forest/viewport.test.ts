import { describe, expect, it } from 'vitest'
import {
  fitCamera,
  overviewMinimum,
  flight,
  forestHeight,
  minZoom,
  progressZoom,
  screenToWorld,
  worldToScreen,
  zoomAt,
  zoomProgress,
  selectionCamera
} from '@/features/usage-journal/forest/render/viewport'
import { sceneBounds } from '@/features/usage-journal/forest/render/framing'
import { treeBounds } from '@/features/usage-journal/forest/render/tree'
import manifest from '@/features/usage-journal/forest/assets/atlas.json'
import type { Atlas } from '@/features/usage-journal/forest/render/atlas'
import { hitTree, placementIssue, TreeIndex } from '@/features/usage-journal/forest/hit-test'
import type { ForestScene, ForestTree } from '@/types/forest'
const tree = (id: number, x: number, y: number): ForestTree => ({
  id,
  x,
  y,
  kind: 'usage',
  style: 0,
  name: '',
  variant: 0,
  accessory: '',
  planted: 0,
  condition: 'healthy',
  conditionRevision: 0,
  assetVersion: 2
})
describe('连续森林相机与空间行为', () => {
  it('指针缩放固定指向的世界位置，转换可逆，缩放受限', () => {
    const camera = { x: 70, y: -200, zoom: 0.9 },
      size = { width: 900, height: 600 },
      pointer = { x: 210, y: 92 }
    const before = screenToWorld(pointer, camera, size)
    for (const zoom of [0.01, 0.5, 3, 99]) {
      const next = zoomAt(camera, zoom, pointer, size)
      const after = screenToWorld(pointer, next, size)
      expect(after.x).toBeCloseTo(before.x)
      expect(after.y).toBeCloseTo(before.y)
      expect(worldToScreen(before, next, size)).toEqual({ x: expect.closeTo(pointer.x), y: expect.closeTo(pointer.y) })
      expect(next.zoom).toBeGreaterThanOrEqual(minZoom)
      expect(next.zoom).toBeLessThanOrEqual(4)
    }
  })
  it.each([1, 12, 252, 2000])('全景适配 %i 棵树，桌面和窄屏不裁切树冠并避开顶部工具', count => {
    const atlas = { manifest, pages: [] } as unknown as Atlas
    const trees = Array.from({ length: count }, (_, i) =>
      tree(i + 1, 600 + Math.cos(i * 2.4) * Math.sqrt(i) * 32, -400 + Math.sin(i * 2.4) * Math.sqrt(i) * 32)
    )
    const scene = {
      bounds: { treeHeight: 108 },
      trees,
      terrain: { trail: [], streamVisible: false, pondVisible: false, landmarks: [] }
    } as unknown as ForestScene
    const bounds = sceneBounds(scene, atlas)
    for (const size of [
      { width: 1400, height: forestHeight(count) },
      { width: 360, height: 400 }
    ]) {
      const camera = fitCamera(bounds, size)
      expect(camera.zoom).toBeLessThanOrEqual(1.4)
      for (const item of trees) {
        const box = treeBounds(item, atlas)
        const top = worldToScreen({ x: box.left, y: box.top }, camera, size)
        const bottom = worldToScreen({ x: box.right, y: box.bottom }, camera, size)
        expect(top.x).toBeGreaterThanOrEqual(20)
        expect(top.y).toBeGreaterThanOrEqual(75.99)
        expect(bottom.x).toBeLessThanOrEqual(size.width - 20)
        expect(bottom.y).toBeLessThanOrEqual(size.height - 27.99)
      }
    }
  })
  it('只取可见地形的范围，空森林与单树有适度画布高度，缩放条可精确往返', () => {
    const atlas = { manifest, pages: [] } as unknown as Atlas
    const scene = {
      trees: [],
      terrain: {
        trail: [],
        stream: [
          { x: 400, y: 200 },
          { x: 600, y: 300 }
        ],
        streamWidth: 18,
        streamVisible: false,
        pondVisible: false,
        pond: { x: 900, y: 200 },
        pondRx: 65,
        pondRy: 42,
        landmarks: []
      }
    } as unknown as ForestScene
    expect(sceneBounds(scene, atlas)).toEqual({ left: -140, right: 140, top: -100, bottom: 100 })
    scene.terrain.streamVisible = true
    expect(sceneBounds(scene, atlas).right).toBe(621)
    scene.terrain.pondVisible = true
    expect(sceneBounds(scene, atlas).right).toBe(977)
    expect(forestHeight(0)).toBe(320)
    expect(forestHeight(1)).toBeLessThan(forestHeight(252))
    expect(forestHeight(100000)).toBe(680)
    for (const zoom of [0.05, 0.2, 1, 1.4, 4]) expect(progressZoom(zoomProgress(zoom))).toBeCloseTo(zoom)
  })
  it.each([200, 2000, 40000])('缩放下限跟随 %i 宽的林区，超大森林仍完整取景', width => {
    const bounds = { left: -width / 2, right: width / 2, top: -width / 3, bottom: width / 3 }
    const size = { width: 360, height: 500 },
      fit = fitCamera(bounds, size)
    const minimum = overviewMinimum(bounds, size)
    expect(minimum).toBeCloseTo(fit.zoom * 0.65)
    expect(progressZoom(0, minimum)).toBeCloseTo(minimum)
    expect(progressZoom(100, minimum)).toBeCloseTo(4)
    const next = zoomAt(fit, 0.000001, { x: 180, y: 250 }, size, minimum)
    expect(next.zoom).toBeCloseTo(minimum)
    const edge = worldToScreen({ x: bounds.right, y: bounds.bottom }, fit, size)
    expect(edge.x).toBeLessThanOrEqual(340)
    expect(edge.y).toBeLessThanOrEqual(472)
  })
  it('密度档位改变树冠范围与全景取景，点击范围使用相同比例', () => {
    const atlas = { manifest, pages: [] } as unknown as Atlas,
      item = tree(1, 0, 0)
    const sparse = treeBounds(item, atlas, 116),
      dense = treeBounds(item, atlas, 74)
    expect(Math.abs(dense.top / sparse.top)).toBeCloseTo(74 / 116)
    expect(hitTree({ x: 0, y: sparse.top + 1 }, [item], t => treeBounds(t, atlas, 74))).toBeUndefined()
    const scene = {
      bounds: { treeHeight: 74 },
      trees: [item],
      terrain: { trail: [], landmarks: [] }
    } as unknown as ForestScene
    expect(sceneBounds(scene, atlas)).toEqual(dense)
  })
  it('飞行精确到达终点，树木避开右侧栏与底部抽屉', () => {
    const from = { x: 0, y: 0, zoom: 0.4 },
      target = { x: 200, y: 300 },
      size = { width: 1000, height: 680 }
    const desktop = selectionCamera(target, from, size, false),
      mobile = selectionCamera(target, from, size, true)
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
    expect(
      new TreeIndex(trees)
        .visible(-160, -160, 160, 100)
        .map(t => t.id)
        .sort()
    ).toEqual([1, 2, 3])
  })
  it('落点以圆形半径、最小间距和圆/胶囊排斥区校验，自身不占位', () => {
    const scene = {
      bounds: { forestRadius: 240, minTreeSpacing: 40 },
      trees: [tree(1, 130, 0), tree(2, 190, 0)],
      exclusions: [
        { kind: 'circle', a: { x: 0, y: 0 }, b: { x: 0, y: 0 }, radius: 120 },
        { kind: 'capsule', a: { x: 130, y: 100 }, b: { x: 200, y: 100 }, radius: 12 }
      ]
    } as ForestScene
    expect(placementIssue({ x: 130, y: 0 }, 1, scene)).toBe('')
    expect(placementIssue({ x: 150, y: 0 }, 1, scene)).toBe('')
    expect(placementIssue({ x: 151, y: 0 }, 1, scene)).toContain('太近')
    for (const p of [
      { x: 0, y: 0 },
      { x: 160, y: 100 },
      { x: 125, y: 100 }
    ])
      expect(placementIssue(p, 1, scene)).toContain('留给')
    for (const p of [
      { x: 200, y: 200 },
      { x: NaN, y: 0 }
    ])
      expect(placementIssue(p, 1, scene)).toContain('范围')
  })
})
