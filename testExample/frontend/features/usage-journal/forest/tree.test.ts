import { afterEach, describe, expect, it, vi } from 'vitest'
import manifest from '@/features/usage-journal/forest/assets/atlas.json'
import { anchor, drawTree } from '@/features/usage-journal/forest/render/tree'
import { drawSprite, treeSprite, type Atlas } from '@/features/usage-journal/forest/render/atlas'
import type { ForestTree } from '@/types/forest'
vi.mock('@/features/usage-journal/forest/render/atlas', async importOriginal => ({
  ...(await importOriginal<typeof import('@/features/usage-journal/forest/render/atlas')>()),
  drawSprite: vi.fn()
}))
const atlas = { manifest, pages: [] } as unknown as Atlas
const tree: ForestTree = {
  id: 1,
  x: 20,
  y: 40,
  kind: 'usage',
  style: 0,
  name: '',
  accessory: 'ribbon',
  variant: 0,
  planted: 0,
  condition: 'healthy',
  conditionRevision: 0,
  assetVersion: 2
}
const context = () =>
  ({
    save: vi.fn(),
    restore: vi.fn(),
    translate: vi.fn(),
    rotate: vi.fn(),
    beginPath: vi.fn(),
    ellipse: vi.fn(),
    fill: vi.fn()
  }) as unknown as CanvasRenderingContext2D
afterEach(() => vi.clearAllMocks())
describe('真实树素材状态与饰品遮挡', () => {
  it('近景先画后层、再画树、最后画前层，中远景隐藏饰品', () => {
    drawTree(context(), atlas, tree, 0)
    expect(vi.mocked(drawSprite).mock.calls.map(call => call[2])).toEqual([
      manifest.sprites['accessory:ribbon:back'],
      treeSprite(atlas, tree),
      manifest.sprites['accessory:ribbon:front']
    ])
    for (const lod of [1, 2]) {
      vi.mocked(drawSprite).mockClear()
      drawTree(context(), atlas, tree, lod)
      expect(drawSprite).toHaveBeenCalledOnce()
      expect(vi.mocked(drawSprite).mock.calls[0][2]).toBe(treeSprite(atlas, tree))
    }
  })
  it('受损时挂点和饰品跟随树干倾斜，残桩选择独立素材且没有饰品', () => {
    const healthy = anchor(tree, atlas, 'trunk'),
      damaged = { ...tree, condition: 'damaged' as const }
    const point = anchor(damaged, atlas, 'trunk'),
      dx = healthy.x - tree.x,
      dy = healthy.y - tree.y
    expect(point.x).toBeCloseTo(tree.x + dx * Math.cos(-0.045) - dy * Math.sin(-0.045))
    expect(point.y).toBeCloseTo(tree.y + dx * Math.sin(-0.045) + dy * Math.cos(-0.045))
    const ctx = context()
    drawTree(ctx, atlas, damaged, 0)
    expect(ctx.rotate).toHaveBeenCalledWith(-0.045)
    vi.mocked(drawSprite).mockClear()
    const destroyed = { ...tree, condition: 'destroyed' as const, variant: 1 }
    drawTree(context(), atlas, destroyed, 0)
    expect(drawSprite).toHaveBeenCalledOnce()
    expect(vi.mocked(drawSprite).mock.calls[0][2]).toBe(manifest.sprites['stump:1'])
  })
})
