import type { ForestPoint } from '@/types/forest'

export interface Camera { x: number; y: number; zoom: number }
export interface ViewSize { width: number; height: number }
export const minZoom = 0.2
export const maxZoom = 4
export const clampZoom = (zoom: number) => Math.max(minZoom, Math.min(maxZoom, zoom))
export function worldToScreen(p: ForestPoint, camera: Camera, size: ViewSize): ForestPoint {
  return { x: (p.x - camera.x) * camera.zoom + size.width / 2, y: (p.y - camera.y) * camera.zoom + size.height / 2 }
}
export function screenToWorld(p: ForestPoint, camera: Camera, size: ViewSize): ForestPoint {
  return { x: (p.x - size.width / 2) / camera.zoom + camera.x, y: (p.y - size.height / 2) / camera.zoom + camera.y }
}
export function zoomAt(camera: Camera, zoom: number, p: ForestPoint, size: ViewSize): Camera {
  const before = screenToWorld(p, camera, size)
  const next = { ...camera, zoom: clampZoom(zoom) }
  const after = screenToWorld(p, next, size)
  return { ...next, x: next.x + before.x - after.x, y: next.y + before.y - after.y }
}
export function flight(from: Camera, to: Camera, progress: number): Camera {
  const t = 1 - (1 - Math.max(0, Math.min(1, progress))) ** 3
  return { x: from.x + (to.x - from.x) * t, y: from.y + (to.y - from.y) * t, zoom: from.zoom + (to.zoom - from.zoom) * t }
}
export function selectionCamera(tree: ForestPoint, camera: Camera, size: ViewSize, mobile: boolean): Camera {
  const zoom = Math.max(1.2, camera.zoom)
  return { x: tree.x + (mobile ? 0 : Math.min(360, size.width * .36) / 2 / zoom), y: tree.y - 35 + (mobile ? Math.min(360, size.height * .5) / 2 / zoom : 0), zoom }
}
