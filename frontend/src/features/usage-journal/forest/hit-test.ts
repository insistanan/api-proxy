import type { ForestExclusion, ForestPoint, ForestScene, ForestTree } from '@/types/forest'

export function segmentDistance(p: ForestPoint, a: ForestPoint, b: ForestPoint) {
  const dx = b.x - a.x,
    dy = b.y - a.y
  const t =
    dx * dx + dy * dy === 0 ? 0 : Math.max(0, Math.min(1, ((p.x - a.x) * dx + (p.y - a.y) * dy) / (dx * dx + dy * dy)))
  return Math.hypot(p.x - a.x - t * dx, p.y - a.y - t * dy)
}
export function inExclusion(p: ForestPoint, zone: ForestExclusion) {
  return (
    (zone.kind === 'circle' ? Math.hypot(p.x - zone.a.x, p.y - zone.a.y) : segmentDistance(p, zone.a, zone.b)) <
    zone.radius
  )
}
export function placementIssue(p: ForestPoint, treeID: number, scene: ForestScene): string {
  if (!Number.isFinite(p.x) || !Number.isFinite(p.y) || Math.hypot(p.x, p.y) > scene.bounds.forestRadius)
    return '超出森林范围'
  if (scene.exclusions.some(zone => inExclusion(p, zone))) return '这里需要留给空地、溪流或池塘'
  if (
    scene.trees.some(tree => tree.id !== treeID && Math.hypot(p.x - tree.x, p.y - tree.y) < scene.bounds.minTreeSpacing)
  )
    return '离另一棵树太近'
  return ''
}
export interface TreeBounds {
  left: number
  right: number
  top: number
  bottom: number
}
export function hitTree(
  p: ForestPoint,
  trees: ForestTree[],
  bounds: (tree: ForestTree) => TreeBounds
): ForestTree | undefined {
  let hit: ForestTree | undefined
  for (const tree of trees) {
    const box = bounds(tree)
    if (
      p.x >= box.left &&
      p.x <= box.right &&
      p.y >= box.top &&
      p.y <= box.bottom &&
      (!hit || tree.y > hit.y || (tree.y === hit.y && tree.id > hit.id))
    )
      hit = tree
  }
  return hit
}

export class TreeIndex {
  private cells = new Map<string, ForestTree[]>()
  constructor(
    trees: ForestTree[],
    readonly cellSize = 160
  ) {
    for (const tree of trees) {
      const key = `${Math.floor(tree.x / cellSize)},${Math.floor(tree.y / cellSize)}`
      const cell = this.cells.get(key)
      if (cell) cell.push(tree)
      else this.cells.set(key, [tree])
    }
  }
  visible(left: number, top: number, right: number, bottom: number): ForestTree[] {
    const result: ForestTree[] = []
    for (let x = Math.floor(left / this.cellSize); x <= Math.floor(right / this.cellSize); x++)
      for (let y = Math.floor(top / this.cellSize); y <= Math.floor(bottom / this.cellSize); y++)
        for (const tree of this.cells.get(`${x},${y}`) ?? [])
          if (tree.x >= left && tree.x <= right && tree.y >= top && tree.y <= bottom) result.push(tree)
    return result
  }
}
