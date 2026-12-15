import type { ForestCompanion, ForestTree } from '@/types/forest'
import { drawSprite, sprite, type Atlas, type AnchorName } from '@/features/usage-journal/forest/render/atlas'
import { anchor } from '@/features/usage-journal/forest/render/tree'

const attachment: Record<string, AnchorName> = { bird: 'fork', owl: 'fork', aphids: 'crown', ladybug: 'root' }
export function isGroundCompanion(type: string) {
  return !attachment[type] && type !== 'fireflies'
}
export function drawCompanion(
  ctx: CanvasRenderingContext2D,
  atlas: Atlas,
  c: ForestCompanion,
  tree: ForestTree,
  lod: number,
  dark: boolean,
  height = 108
) {
  if (lod !== 0 && c.type !== 'storm' && c.type !== 'stones') return
  if ((c.type === 'fireflies' && !dark) || (tree.condition === 'destroyed' && !isGroundCompanion(c.type))) return
  const point = anchor(tree, atlas, attachment[c.type] ?? 'root', height)
  const item = sprite(atlas, `companion:${c.type}`)
  const width = c.type === 'ladybug' || c.type === 'aphids' ? 13 : c.type === 'storm' ? 48 : 28
  drawSprite(
    ctx,
    atlas,
    item,
    point.x + (attachment[c.type] ? 7 : -9),
    point.y + (attachment[c.type] ? 1 : 8),
    width / item.rect[2],
    lod
  )
}
