import type { ForestTree } from '@/types/forest'

export type AnchorName = 'base' | 'crown' | 'fork' | 'trunk' | 'root'
export interface Sprite {
  page: number
  rect: [number, number, number, number]
  anchors: Record<AnchorName, number[]>
  layer: 'front' | 'back'
  variant: number
}
export interface AtlasManifest {
  version: number
  pages: Array<{ file: string; width: number; height: number }>
  sprites: Record<string, Sprite>
}
export interface Atlas {
  manifest: AtlasManifest
  pages: CanvasImageSource[][]
}
const files = import.meta.glob('../assets/*', { eager: true, query: '?url', import: 'default' }) as Record<
  string,
  string
>
let pending: Promise<Atlas> | undefined
export function loadAtlas(): Promise<Atlas> {
  if (pending) return pending
  pending = (async () => {
    const url = files['../assets/atlas.json']
    if (!url) throw new Error('森林素材清单尚未提供')
    const response = await fetch(url)
    if (!response.ok) throw new Error(`森林素材清单读取失败 (${response.status})`)
    const manifest: AtlasManifest = await response.json()
    if (manifest.version !== 2 || !manifest.pages.length || !Object.keys(manifest.sprites).length)
      throw new Error('森林素材清单版本或内容无效')
    const pages = await Promise.all(
      manifest.pages.map(async page => {
        const image = new Image()
        const source = files[`../assets/${page.file}`]
        if (!source) throw new Error(`缺少森林图集 ${page.file}`)
        image.src = source
        await image.decode()
        if (image.naturalWidth !== page.width || image.naturalHeight !== page.height)
          throw new Error(`图集尺寸不符：${page.file}`)
        return [
          image,
          ...[3, 6].map(divisor => {
            const canvas = document.createElement('canvas')
            canvas.width = Math.ceil(page.width / divisor)
            canvas.height = Math.ceil(page.height / divisor)
            const context = canvas.getContext('2d')
            if (!context) throw new Error('浏览器不支持森林绘制')
            context.drawImage(image, 0, 0, canvas.width, canvas.height)
            return canvas
          })
        ]
      })
    )
    return { manifest, pages }
  })().catch(error => {
    pending = undefined
    throw error
  })
  return pending
}
export function sprite(atlas: Atlas, id: string) {
  const value = atlas.manifest.sprites[id]
  if (!value) throw new Error(`图集缺少精灵 ${id}`)
  return value
}
export function treeSprite(atlas: Atlas, tree: ForestTree) {
  return sprite(
    atlas,
    tree.condition === 'destroyed'
      ? `stump:${Math.abs(tree.variant) % 2}`
      : `tree:${tree.kind}:${tree.style}:${tree.kind === 'usage' ? Math.abs(tree.variant) % 2 : 0}`
  )
}
export function drawSprite(
  ctx: CanvasRenderingContext2D,
  atlas: Atlas,
  item: Sprite,
  x: number,
  y: number,
  scale: number,
  lod = 0
) {
  const [sx, sy, width, height] = item.rect
  const [ax, ay] = item.anchors.base
  const page = atlas.manifest.pages[item.page]
  const source = atlas.pages[item.page][lod]
  const sourceWidth = 'naturalWidth' in source ? (source.naturalWidth as number) : (source as HTMLCanvasElement).width
  const ratio = sourceWidth / page.width
  ctx.drawImage(
    source,
    sx * ratio,
    sy * ratio,
    width * ratio,
    height * ratio,
    x - ax * scale,
    y - ay * scale,
    width * scale,
    height * scale
  )
}
