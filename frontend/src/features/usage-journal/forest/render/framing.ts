import type { ForestScene } from '@/types/forest'
import type { Atlas } from '@/features/usage-journal/forest/render/atlas'
import { treeBounds } from '@/features/usage-journal/forest/render/tree'
import { landmarkBounds } from '@/features/usage-journal/forest/render/terrain'
import type { ViewBounds } from '@/features/usage-journal/forest/render/viewport'

export function sceneBounds(scene: ForestScene, atlas: Atlas): ViewBounds {
  let bounds: ViewBounds | undefined
  const include = (box: ViewBounds) => {
    bounds = bounds
      ? {
          left: Math.min(bounds.left, box.left),
          right: Math.max(bounds.right, box.right),
          top: Math.min(bounds.top, box.top),
          bottom: Math.max(bounds.bottom, box.bottom)
        }
      : { ...box }
  }
  for (const tree of scene.trees) include(treeBounds(tree, atlas, scene.bounds.treeHeight))
  const terrain = scene.terrain
  for (const point of terrain.trail)
    include({ left: point.x - 8, right: point.x + 8, top: point.y - 8, bottom: point.y + 8 })
  if (terrain.streamVisible) {
    const bank = terrain.streamWidth / 2 + 12
    for (const point of terrain.stream)
      include({ left: point.x - bank, right: point.x + bank, top: point.y - bank, bottom: point.y + bank })
  }
  if (terrain.pondVisible)
    include({
      left: terrain.pond.x - terrain.pondRx - 12,
      right: terrain.pond.x + terrain.pondRx + 12,
      top: terrain.pond.y - terrain.pondRy - 12,
      bottom: terrain.pond.y + terrain.pondRy + 12
    })
  for (const landmark of terrain.landmarks) include(landmarkBounds(atlas, landmark.id, landmark))
  // 空森林仍保留一片可浏览的草地。
  return bounds ?? { left: -140, right: 140, top: -100, bottom: 100 }
}
