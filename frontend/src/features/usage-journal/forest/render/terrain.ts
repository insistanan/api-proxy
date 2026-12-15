import type { ForestPoint, ForestTerrain } from '@/types/forest'
import { drawSprite, sprite, type Atlas } from '@/features/usage-journal/forest/render/atlas'

export function drawTerrain(ctx: CanvasRenderingContext2D, atlas: Atlas, terrain: ForestTerrain, lod: number) {
  ctx.save()
  if (terrain.trail.length > 1) {
    const stone = sprite(atlas, 'companion:stones')
    for (let i = 1; i < terrain.trail.length; i++) {
      const a = terrain.trail[i - 1],
        b = terrain.trail[i],
        count = Math.ceil(Math.hypot(b.x - a.x, b.y - a.y) / 16)
      for (let j = 0; j < count; j++)
        drawSprite(ctx, atlas, stone, a.x + ((b.x - a.x) * j) / count, a.y + ((b.y - a.y) * j) / count, 0.17, lod)
    }
  }
  if (terrain.streamVisible) {
    const line = (color: string, width: number) => {
      ctx.strokeStyle = color
      ctx.lineWidth = width
      ctx.lineCap = 'round'
      ctx.lineJoin = 'round'
      ctx.beginPath()
      terrain.stream.forEach((p: ForestPoint, i: number) => (i ? ctx.lineTo(p.x, p.y) : ctx.moveTo(p.x, p.y)))
      ctx.stroke()
    }
    line('#aab59a', terrain.streamWidth + 10)
    line('#88a9a2', terrain.streamWidth)
    line('#b9cdc0', terrain.streamWidth * 0.3)
    terrain.stream.forEach((p, i) => {
      if (i % 2 === 0) drawSprite(ctx, atlas, sprite(atlas, 'ground:bank'), p.x + 13, p.y + 12, 0.25, lod)
    })
  }
  if (terrain.pondVisible) {
    ctx.fillStyle = '#a4b595'
    ctx.beginPath()
    ctx.ellipse(terrain.pond.x, terrain.pond.y, terrain.pondRx + 5, terrain.pondRy + 5, 0, 0, Math.PI * 2)
    ctx.fill()
    const water = ctx.createRadialGradient(
      terrain.pond.x - 10,
      terrain.pond.y - 12,
      3,
      terrain.pond.x,
      terrain.pond.y,
      terrain.pondRx
    )
    water.addColorStop(0, '#b4cbc1')
    water.addColorStop(1, '#799e99')
    ctx.fillStyle = water
    ctx.beginPath()
    ctx.ellipse(terrain.pond.x, terrain.pond.y, terrain.pondRx, terrain.pondRy, 0, 0, Math.PI * 2)
    ctx.fill()
    drawSprite(
      ctx,
      atlas,
      sprite(atlas, 'ground:bank'),
      terrain.pond.x - terrain.pondRx * 0.7,
      terrain.pond.y + terrain.pondRy,
      0.55,
      lod
    )
  }
  ctx.restore()
}
export function landmarkBounds(atlas: Atlas, id: string, p: ForestPoint) {
  const item = sprite(atlas, `landmark:${id}`),
    scale = (id === 'watchtower' ? 110 : 64) / item.rect[3]
  return {
    left: p.x - item.anchors.base[0] * scale,
    right: p.x + (item.rect[2] - item.anchors.base[0]) * scale,
    top: p.y - item.anchors.base[1] * scale,
    bottom: p.y + (item.rect[3] - item.anchors.base[1]) * scale
  }
}
export function drawLandmark(ctx: CanvasRenderingContext2D, atlas: Atlas, id: string, p: ForestPoint, lod: number) {
  const item = sprite(atlas, `landmark:${id}`)
  drawSprite(ctx, atlas, item, p.x, p.y, (id === 'watchtower' ? 110 : 64) / item.rect[3], lod)
}
