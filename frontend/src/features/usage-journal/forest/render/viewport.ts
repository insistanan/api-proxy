import type { ForestPoint } from '@/types/forest'

export interface Camera {
  x: number
  y: number
  zoom: number
}
export interface ViewSize {
  width: number
  height: number
}
export interface ViewBounds {
  left: number
  right: number
  top: number
  bottom: number
}
export const minZoom = 0.05
export const maxZoom = 4
export const clampZoom = (zoom: number, minimum = minZoom) => Math.max(minimum, Math.min(maxZoom, zoom))
// 对数刻度让全景和近景都有足够的拖动精度。
export const zoomProgress = (zoom: number, minimum = minZoom) =>
  (Math.log(clampZoom(zoom, minimum) / minimum) / Math.log(maxZoom / minimum)) * 100
export const progressZoom = (progress: number, minimum = minZoom) =>
  clampZoom(minimum * (maxZoom / minimum) ** (progress / 100), minimum)
export const overviewMinimum = (bounds: ViewBounds, size: ViewSize) => fitCamera(bounds, size).zoom * 0.65
// 全景包含树冠，顶部为缩放工具留空间；少量树不无限放大。
export function fitCamera(bounds: ViewBounds, size: ViewSize): Camera {
  const side = Math.min(40, size.width * 0.06),
    top = 76,
    bottom = 28
  const width = Math.max(1, size.width - side * 2),
    height = Math.max(1, size.height - top - bottom)
  const zoom = Math.min(
    1.4,
    width / Math.max(160, bounds.right - bounds.left),
    height / Math.max(140, bounds.bottom - bounds.top)
  )
  return { x: (bounds.left + bounds.right) / 2, y: (bounds.top + bounds.bottom) / 2 - (top - bottom) / 2 / zoom, zoom }
}
export function forestHeight(count: number): number {
  return Math.round(320 + Math.min(360, Math.sqrt(Math.max(0, count)) * 20))
}
export function worldToScreen(p: ForestPoint, camera: Camera, size: ViewSize): ForestPoint {
  return { x: (p.x - camera.x) * camera.zoom + size.width / 2, y: (p.y - camera.y) * camera.zoom + size.height / 2 }
}
export function screenToWorld(p: ForestPoint, camera: Camera, size: ViewSize): ForestPoint {
  return { x: (p.x - size.width / 2) / camera.zoom + camera.x, y: (p.y - size.height / 2) / camera.zoom + camera.y }
}
export function zoomAt(camera: Camera, zoom: number, p: ForestPoint, size: ViewSize, minimum = minZoom): Camera {
  const before = screenToWorld(p, camera, size)
  const next = { ...camera, zoom: clampZoom(zoom, minimum) }
  const after = screenToWorld(p, next, size)
  return { ...next, x: next.x + before.x - after.x, y: next.y + before.y - after.y }
}
export function flight(from: Camera, to: Camera, progress: number): Camera {
  const t = 1 - (1 - Math.max(0, Math.min(1, progress))) ** 3
  return {
    x: from.x + (to.x - from.x) * t,
    y: from.y + (to.y - from.y) * t,
    zoom: from.zoom + (to.zoom - from.zoom) * t
  }
}
export function selectionCamera(tree: ForestPoint, camera: Camera, size: ViewSize, mobile: boolean): Camera {
  const zoom = Math.max(1.2, camera.zoom)
  return {
    x: tree.x + (mobile ? 0 : Math.min(360, size.width * 0.36) / 2 / zoom),
    y: tree.y - 35 + (mobile ? Math.min(360, size.height * 0.5) / 2 / zoom : 0),
    zoom
  }
}
