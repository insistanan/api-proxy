import type { ForestPoint, ForestTree } from '@/types/forest'
import type { TreeBounds } from '@/features/usage-journal/forest/hit-test'
import {
  drawSprite,
  sprite,
  treeSprite,
  type AnchorName,
  type Atlas
} from '@/features/usage-journal/forest/render/atlas'

export function treeScale(tree: ForestTree, atlas: Atlas, height = 108) {
  const item = treeSprite(atlas, tree)
  return (
    (tree.condition === 'destroyed' ? (height * 24) / 108 : height * (0.93 + Math.abs(tree.variant % 15) / 100)) /
    item.rect[3]
  )
}
export function anchor(tree: ForestTree, atlas: Atlas, name: AnchorName, height = 108): ForestPoint {
  const item = treeSprite(atlas, tree),
    scale = treeScale(tree, atlas, height)
  const a = item.anchors[name],
    base = item.anchors.base
  const x = (a[0] - base[0]) * scale,
    y = (a[1] - base[1]) * scale
  const angle = tree.condition === 'damaged' ? -0.045 : 0
  return {
    x: tree.x + x * Math.cos(angle) - y * Math.sin(angle),
    y: tree.y + x * Math.sin(angle) + y * Math.cos(angle)
  }
}
export function treeBounds(tree: ForestTree, atlas: Atlas, height = 108): TreeBounds {
  const item = treeSprite(atlas, tree),
    scale = treeScale(tree, atlas, height)
  return {
    left: tree.x - item.anchors.base[0] * scale,
    right: tree.x + (item.rect[2] - item.anchors.base[0]) * scale,
    top: tree.y - item.anchors.base[1] * scale,
    bottom: tree.y + 5
  }
}
export function drawAccessory(
  ctx: CanvasRenderingContext2D,
  atlas: Atlas,
  tree: ForestTree,
  layer: 'back' | 'front',
  lod: number,
  height = 108
) {
  if (!tree.accessory || tree.condition === 'destroyed' || lod !== 0) return
  const point = anchor(tree, atlas, tree.accessory === 'ribbon' ? 'trunk' : 'crown', height)
  const item = sprite(atlas, `accessory:${tree.accessory}:${layer}`)
  const treeItem = treeSprite(atlas, tree)
  const width =
    tree.accessory === 'ribbon'
      ? Math.max(9, treeItem.anchors.trunk[2] * treeScale(tree, atlas, height) * 2.5)
      : treeItem.anchors.crown[2] * treeScale(tree, atlas, height) * 2
  ctx.save()
  ctx.translate(point.x, point.y)
  if (tree.condition === 'damaged') ctx.rotate(-0.045)
  drawSprite(ctx, atlas, item, 0, ((item.rect[3] / item.rect[2]) * width) / 2, width / item.rect[2])
  ctx.restore()
}
export function drawTree(
  ctx: CanvasRenderingContext2D,
  atlas: Atlas,
  tree: ForestTree,
  lod: number,
  selected = false,
  height = 108
) {
  ctx.save()
  if (lod < 2) {
    ctx.fillStyle = 'rgba(32,49,34,.18)'
    ctx.beginPath()
    ctx.ellipse(tree.x + 3, tree.y + 1, tree.condition === 'destroyed' ? 9 : 17, 5, -0.15, 0, Math.PI * 2)
    ctx.fill()
  }
  if (selected) {
    ctx.strokeStyle = '#577955'
    ctx.lineWidth = 1.5
    ctx.beginPath()
    ctx.ellipse(tree.x, tree.y, 21, 8, 0, 0, Math.PI * 2)
    ctx.stroke()
  }
  drawAccessory(ctx, atlas, tree, 'back', lod, height)
  ctx.save()
  if (tree.condition === 'damaged') {
    ctx.filter = 'saturate(.25) sepia(.35)'
    ctx.translate(tree.x, tree.y)
    ctx.rotate(-0.045)
    ctx.translate(-tree.x, -tree.y)
  }
  drawSprite(ctx, atlas, treeSprite(atlas, tree), tree.x, tree.y, treeScale(tree, atlas, height), lod)
  ctx.restore()
  drawAccessory(ctx, atlas, tree, 'front', lod, height)
  ctx.restore()
}
export function drawCareMarker(
  ctx: CanvasRenderingContext2D,
  atlas: Atlas,
  tree: ForestTree,
  zoom: number,
  height = 108
) {
  const bounds = treeBounds(tree, atlas, height)
  const radius = 5 / Math.max(0.7, zoom)
  ctx.fillStyle = tree.condition === 'destroyed' ? '#825a3b' : '#aa7c36'
  ctx.beginPath()
  ctx.arc(tree.x, bounds.top - radius * 2, radius, 0, Math.PI * 2)
  ctx.fill()
  ctx.strokeStyle = '#fff7df'
  ctx.lineWidth = 1 / zoom
  ctx.beginPath()
  ctx.moveTo(tree.x, bounds.top - radius * 2.6)
  ctx.lineTo(tree.x, bounds.top - radius * 1.8)
  ctx.stroke()
  ctx.fillStyle = '#fff7df'
  ctx.fillRect(tree.x - 0.5 / zoom, bounds.top - radius * 1.5, 1 / zoom, 1 / zoom)
}
