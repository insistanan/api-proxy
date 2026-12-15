import type { ForestTree } from '@/types/forest'
import { anchor } from '@/features/usage-journal/forest/render/tree'
import type { Atlas } from '@/features/usage-journal/forest/render/atlas'

export function drawNight(ctx: CanvasRenderingContext2D, width: number, height: number) {
  ctx.fillStyle = 'rgba(22,35,57,.22)'
  ctx.fillRect(0, 0, width, height)
}
export function drawGlow(ctx: CanvasRenderingContext2D, atlas: Atlas, tree: ForestTree, height = 108) {
  if (tree.condition === 'destroyed') return
  const point = anchor(tree, atlas, 'crown', height)
  ctx.save()
  ctx.globalCompositeOperation = 'lighter'
  const glow = ctx.createRadialGradient(point.x, point.y, 1, point.x, point.y, 34)
  glow.addColorStop(0, 'rgba(241,216,142,.16)')
  glow.addColorStop(1, 'rgba(241,216,142,0)')
  ctx.fillStyle = glow
  ctx.fillRect(point.x - 34, point.y - 34, 68, 68)
  ctx.restore()
}
