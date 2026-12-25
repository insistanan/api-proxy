import type { ForestCompanion, ForestPoint, ForestScene, ForestTree } from '@/types/forest'
import { TreeIndex } from '@/features/usage-journal/forest/hit-test'
import type { Atlas } from '@/features/usage-journal/forest/render/atlas'
import type { Camera, ViewSize } from '@/features/usage-journal/forest/render/viewport'
import { GroundCache } from '@/features/usage-journal/forest/render/ground'
import { FarCache } from '@/features/usage-journal/forest/render/far-cache'
import { drawTerrain, drawLandmark } from '@/features/usage-journal/forest/render/terrain'
import { drawTree, drawCareMarker } from '@/features/usage-journal/forest/render/tree'
import { drawCompanion, isGroundCompanion } from '@/features/usage-journal/forest/render/companions'
import { drawNight, drawGlow } from '@/features/usage-journal/forest/render/night'

interface RenderOptions {
  dark: boolean
  selected: number
  hover: number
  preview?: ForestTree
  placing?: ForestPoint & { valid: boolean }
  now: number
  reducedMotion: boolean
}
type SceneDrawable =
  | { y: number; id: number; tree: ForestTree }
  | { y: number; id: number; landmark: ForestScene['terrain']['landmarks'][number] }

export class SceneRenderer {
  private ground = new GroundCache()
  private far = new FarCache()
  private companions = new Map<number, ForestCompanion[]>()
  private entrants = new Map<number, number>()
  private frameKey = ''
  private cachedVisible: ForestTree[] = []
  private cachedObjects: SceneDrawable[] = []
  index: TreeIndex
  visible: ForestTree[] = []
  constructor(
    public scene: ForestScene,
    readonly atlas: Atlas
  ) {
    this.index = new TreeIndex(scene.trees)
    this.update(scene, 0, true)
  }
  update(scene: ForestScene, now: number, initial = false) {
    if (!initial) {
      const old = new Set(this.scene.trees.map(tree => tree.id))
      for (const tree of scene.trees) if (!old.has(tree.id)) this.entrants.set(tree.id, now)
    }
    this.scene = scene
    this.index = new TreeIndex(scene.trees)
    this.frameKey = ''
    this.far.clear()
    this.companions.clear()
    const ladybugs = new Set(scene.companions.filter(c => c.type === 'ladybug').map(c => c.round))
    for (const companion of scene.companions) {
      if (companion.type === 'aphids' && ladybugs.has(companion.round)) continue
      const list = this.companions.get(companion.treeId)
      if (list) list.push(companion)
      else this.companions.set(companion.treeId, [companion])
    }
  }
  private objects(trees: ForestTree[]): SceneDrawable[] {
    return [
      ...trees.map(tree => ({ y: tree.y, id: tree.id, tree })),
      ...this.scene.terrain.landmarks.map(landmark => ({ y: landmark.y, id: -1, landmark }))
    ].sort((a, b) => a.y - b.y || a.id - b.id)
  }
  private resolveView(camera: Camera, size: ViewSize, preview?: ForestTree) {
    const key = preview ? '' : `${camera.x},${camera.y},${camera.zoom},${size.width},${size.height}`
    if (key && key === this.frameKey) return { trees: this.cachedVisible, objects: this.cachedObjects }
    const halfWidth = size.width / camera.zoom / 2,
      halfHeight = size.height / camera.zoom / 2
    let trees = this.index.visible(
      camera.x - halfWidth - 90,
      camera.y - halfHeight - 10,
      camera.x + halfWidth + 90,
      camera.y + halfHeight + 150
    )
    if (preview) {
      trees = trees.filter(tree => tree.id !== preview.id)
      trees.push(preview)
    }
    const objects = this.objects(trees)
    if (key) {
      this.frameKey = key
      this.cachedVisible = trees
      this.cachedObjects = objects
    }
    return { trees, objects }
  }
  private paintFar = (ctx: CanvasRenderingContext2D, x: number, y: number) => {
    const trees = this.index.visible(x - 90, y - 10, x + 1024 + 90, y + 1024 + 150)
    this.drawScene(ctx, trees, this.objects(trees), 2, { dark: false, selected: -1, hover: -1 })
  }
  private drawScene(
    ctx: CanvasRenderingContext2D,
    trees: ForestTree[],
    objects: SceneDrawable[],
    lod: number,
    options: Pick<RenderOptions, 'dark' | 'selected' | 'hover'> & { now?: number; entrants?: Map<number, number> }
  ): boolean {
    const { dark, selected, hover, entrants } = options
    const height = this.scene.bounds.treeHeight
    let animating = false
    drawTerrain(ctx, this.atlas, this.scene.terrain, lod)
    for (const tree of trees)
      for (const c of this.companions.get(tree.id) ?? [])
        if (isGroundCompanion(c.type)) drawCompanion(ctx, this.atlas, c, tree, lod, dark, height)
    for (const object of objects) {
      if ('landmark' in object) {
        drawLandmark(ctx, this.atlas, object.landmark.id, object.landmark, lod)
        continue
      }
      const tree = object.tree
      const started = entrants?.get(tree.id)
      const isEntering = started !== undefined && options.now !== undefined
      if (isEntering) {
        ctx.save()
        const progress = Math.max(0, Math.min(1, (options.now! - started) / 420))
        animating = true
        const scale = 0.6 + 0.4 * (1 - (1 - progress) ** 3)
        ctx.globalAlpha = progress
        ctx.translate(tree.x, tree.y)
        ctx.scale(scale, scale)
        ctx.translate(-tree.x, -tree.y)
      }
      drawTree(ctx, this.atlas, tree, lod, tree.id === selected || tree.id === hover, height)
      if (lod === 0) {
        for (const c of this.companions.get(tree.id) ?? [])
          if (!isGroundCompanion(c.type)) drawCompanion(ctx, this.atlas, c, tree, lod, dark, height)
      }
      if (isEntering) ctx.restore()
    }
    return animating
  }
  /** Build far tiles during scene loading; ordinary camera frames reuse them. */
  prepare(camera: Camera, size: ViewSize) {
    if (size.width > 0 && size.height > 0 && camera.zoom < 0.35) this.far.draw(null, camera, size, this.paintFar)
  }
  draw(ctx: CanvasRenderingContext2D, camera: Camera, size: ViewSize, options: RenderOptions): boolean {
    this.ground.draw(ctx, this.atlas, camera, size, options.dark)
    ctx.save()
    ctx.translate(size.width / 2, size.height / 2)
    ctx.scale(camera.zoom, camera.zoom)
    ctx.translate(-camera.x, -camera.y)
    const lod = camera.zoom >= 1.2 ? 0 : camera.zoom >= 0.35 ? 1 : 2
    const view = this.resolveView(camera, size, options.preview)
    const trees = view.trees
    this.visible = trees
    // Expire offscreen entrants too, so they cannot permanently disable the cache.
    for (const [id, started] of this.entrants)
      if (options.reducedMotion || options.now - started >= 420) this.entrants.delete(id)
    let animating = false
    if (lod === 2 && !options.preview && !this.entrants.size) {
      this.far.draw(ctx, camera, size, this.paintFar)
      for (const tree of trees)
        if (tree.id === options.selected || tree.id === options.hover) {
          ctx.strokeStyle = '#577955'
          ctx.lineWidth = 1.5
          ctx.beginPath()
          ctx.ellipse(tree.x, tree.y, 21, 8, 0, 0, Math.PI * 2)
          ctx.stroke()
        }
    } else {
      animating = this.drawScene(ctx, trees, view.objects, lod, {
        dark: options.dark,
        selected: options.selected,
        hover: options.hover,
        now: options.now,
        entrants: this.entrants
      })
    }
    for (const tree of trees)
      if (tree.condition !== 'healthy' && lod < 2)
        drawCareMarker(ctx, this.atlas, tree, camera.zoom, this.scene.bounds.treeHeight)
    if (options.placing) {
      ctx.strokeStyle = options.placing.valid ? '#3d8055' : '#b65245'
      ctx.lineWidth = 2 / camera.zoom
      ctx.beginPath()
      ctx.ellipse(options.placing.x, options.placing.y, 24, 10, 0, 0, Math.PI * 2)
      ctx.stroke()
    }
    ctx.restore()
    if (options.dark) {
      drawNight(ctx, size.width, size.height)
      if (lod === 0) {
        ctx.save()
        ctx.translate(size.width / 2, size.height / 2)
        ctx.scale(camera.zoom, camera.zoom)
        ctx.translate(-camera.x, -camera.y)
        for (const tree of trees)
          if (tree.accessory === 'fireflies' || this.companions.get(tree.id)?.some(c => c.type === 'fireflies'))
            drawGlow(ctx, this.atlas, tree, this.scene.bounds.treeHeight)
        ctx.restore()
      }
    }
    return animating
  }
}
