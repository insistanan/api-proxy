<template>
  <div ref="host" class="relative h-full overflow-hidden">
    <canvas
      ref="canvas"
      class="block h-full w-full touch-none outline-offset-[-4px]"
      tabindex="0"
      role="img"
      aria-label="连续森林地图。方向键平移，加减键缩放；使用树木列表选择树。换位置时方向键调整落点，Enter 确认，Esc 取消。"
      :class="moving ? 'cursor-crosshair' : 'cursor-grab active:cursor-grabbing'"
      @pointerdown="down"
      @pointermove="move"
      @pointerup="up"
      @pointercancel="cancelPointer"
      @lostpointercapture="lostPointer"
      @keydown="keydown"
      @pointerleave="leave"
    ></canvas>
    <p
      v-if="error"
      class="absolute inset-x-4 top-20 rounded-control bg-popover p-4 text-sm text-destructive"
      role="alert"
    >
      {{ error }}
    </p>
    <div
      class="absolute right-2 top-2 flex max-w-[calc(100%_-_1rem)] flex-wrap items-center justify-end gap-1 rounded-control border border-border bg-popover/95 p-1 shadow-sm"
      :class="selected && !moving ? 'md:right-[352px]' : ''"
      role="group"
      aria-label="地图缩放"
    >
      <UiButton
        variant="text"
        icon
        class="min-h-11 min-w-11"
        :disabled="busy || scale <= minimumZoom"
        aria-label="缩小森林地图"
        @click="zoom(1 / 1.3)"
        >−</UiButton
      >
      <input
        type="range"
        class="h-11 w-14 min-w-0 cursor-pointer accent-primary focus-visible:outline-2 focus-visible:outline-ring sm:w-32"
        :min="0"
        :max="100"
        :step="0.1"
        :value="zoomProgress(scale, minimumZoom)"
        :disabled="busy"
        aria-label="森林缩放比例"
        :aria-valuetext="`${Math.round(scale * 100)}%`"
        @input="slideZoom"
      />
      <UiButton
        variant="text"
        icon
        class="min-h-11 min-w-11"
        :disabled="busy || scale >= maxZoom"
        aria-label="放大森林地图"
        @click="zoom(1.3)"
        >＋</UiButton
      >
      <output class="hidden min-w-10 text-center min-[400px]:block text-xs tabular-nums" aria-label="当前缩放比例"
        >{{ Math.round(scale * 100) }}%</output
      >
      <UiButton variant="text" class="min-h-11 px-2" :disabled="busy" @click="home">归林</UiButton>
    </div>
  </div>
</template>
<script setup lang="ts">
import { onMounted, onUnmounted, ref, watch } from 'vue'
import UiButton from '@/shared/ui/button/Button.vue'
import { useTheme } from '@/shared/theme/useTheme'
import type { ForestPoint, ForestScene, ForestTree } from '@/types/forest'
import { loadAtlas, type Atlas } from '@/features/usage-journal/forest/render/atlas'
import { SceneRenderer } from '@/features/usage-journal/forest/render/scene'
import { treeBounds } from '@/features/usage-journal/forest/render/tree'
import {
  fitCamera,
  flight,
  maxZoom,
  overviewMinimum,
  progressZoom,
  screenToWorld,
  selectionCamera,
  zoomAt,
  zoomProgress,
  type Camera
} from '@/features/usage-journal/forest/render/viewport'
import { sceneBounds } from '@/features/usage-journal/forest/render/framing'
import { hitTree, placementIssue } from '@/features/usage-journal/forest/hit-test'
const props = defineProps<{
  scene: ForestScene
  selected: number
  preview?: ForestTree
  moving?: boolean
  placing?: ForestPoint
  busy?: boolean
}>()
const emit = defineEmits<{ select: [tree?: ForestTree]; place: [point: ForestPoint]; commit: []; cancel: [] }>()
const theme = useTheme()
const host = ref<HTMLElement>(),
  canvas = ref<HTMLCanvasElement>(),
  error = ref(''),
  scale = ref(0.9)
const minimumZoom = ref(0.5)
let camera: Camera = { x: 0, y: 0, zoom: 0.9 }
let autoFrame = true
let pendingFocus: ForestTree | undefined
const size = { width: 0, height: 0 }
let renderer: SceneRenderer | undefined, atlas: Atlas | undefined, observer: ResizeObserver | undefined
let context: CanvasRenderingContext2D | null = null,
  frame = 0,
  hover = 0,
  disposed = false,
  reduced = false
let animation: { from: Camera; to: Camera; started: number } | undefined
let momentum = { x: 0, y: 0 },
  lastFrame = 0
const pointers = new Map<number, ForestPoint>()
let gesture:
  | { origin: ForestPoint; last: ForestPoint; moved: boolean; pinched: boolean; dragTree: boolean; time: number }
  | undefined
let media: MediaQueryList | undefined
let dprMedia: MediaQueryList | undefined
let currentDpr = 1
let cachedPlacingKey = ''
let cachedPlacingValid = true

function syncCanvasSize() {
  currentDpr = Math.min(2, window.devicePixelRatio || 1)
  if (canvas.value && size.width > 0 && size.height > 0) {
    canvas.value.width = Math.round(size.width * currentDpr)
    canvas.value.height = Math.round(size.height * currentDpr)
  }
}
function watchDpr() {
  dprMedia?.removeEventListener('change', onDprChange)
  dprMedia = window.matchMedia(`(resolution: ${window.devicePixelRatio || 1}dppx)`)
  dprMedia.addEventListener('change', onDprChange, { once: true })
}
function onDprChange() {
  syncCanvasSize()
  watchDpr()
  requestDraw()
}
function requestDraw() {
  if (!frame && !disposed) frame = requestAnimationFrame(draw)
}
function draw(now: number) {
  frame = 0
  if (!context || !renderer || !size.width || !size.height) return
  let active = false
  if (animation) {
    const progress = reduced ? 1 : Math.min(1, (now - animation.started) / 360)
    camera = flight(animation.from, animation.to, progress)
    if (progress === 1) animation = undefined
    else active = true
  } else if (Math.hypot(momentum.x, momentum.y) > 0.08 && !reduced) {
    const dt = Math.min(2, Math.max(0.1, (now - lastFrame) / 16.67))
    camera.x -= (momentum.x * dt) / camera.zoom
    camera.y -= (momentum.y * dt) / camera.zoom
    const decay = 0.86 ** dt
    momentum.x *= decay
    momentum.y *= decay
    active = true
  }
  lastFrame = now
  context.setTransform(currentDpr, 0, 0, currentDpr, 0, 0)
  if (scale.value !== camera.zoom) scale.value = camera.zoom
  let placing: (ForestPoint & { valid: boolean }) | undefined
  if (props.placing) {
    const key = `${props.placing.x}:${props.placing.y}:${props.selected}:${props.scene.revision}`
    if (key !== cachedPlacingKey) {
      cachedPlacingKey = key
      cachedPlacingValid = !placementIssue(props.placing, props.selected, props.scene)
    }
    placing = { ...props.placing, valid: cachedPlacingValid }
  }
  try {
    const entering = renderer.draw(context, camera, size, {
      dark: theme.isDark,
      selected: props.selected,
      hover,
      preview: props.preview,
      placing,
      now,
      reducedMotion: reduced
    })
    if (active || entering) requestDraw()
  } catch (cause) {
    error.value = cause instanceof Error ? cause.message : String(cause)
  }
}
function local(event: PointerEvent): ForestPoint {
  const rect = canvas.value!.getBoundingClientRect()
  return { x: event.clientX - rect.left, y: event.clientY - rect.top }
}
function stopAnimation() {
  animation = undefined
  momentum = { x: 0, y: 0 }
}
function target(p: ForestPoint) {
  return atlas && renderer
    ? hitTree(screenToWorld(p, camera, size), renderer.visible, tree =>
        treeBounds(tree, atlas!, props.scene.bounds.treeHeight)
      )
    : undefined
}
function down(event: PointerEvent) {
  if (props.busy || event.button !== 0) return
  stopAnimation()
  canvas.value?.focus({ preventScroll: true })
  canvas.value?.setPointerCapture(event.pointerId)
  const p = local(event)
  pointers.set(event.pointerId, p)
  if (pointers.size === 1)
    gesture = {
      origin: p,
      last: p,
      moved: false,
      pinched: false,
      dragTree: !!props.moving && event.pointerType === 'mouse' && target(p)?.id === props.selected,
      time: performance.now()
    }
  else if (gesture) {
    gesture.pinched = true
    gesture.moved = true
  }
}
function move(event: PointerEvent) {
  if (props.busy) return
  const p = local(event),
    previous = pointers.get(event.pointerId)
  if (!previous || !gesture) {
    const id = target(p)?.id ?? 0
    if (id !== hover) {
      hover = id
      requestDraw()
    }
    return
  }
  const before = [...pointers.values()]
  pointers.set(event.pointerId, p)
  const after = [...pointers.values()]
  if (pointers.size >= 2) {
    autoFrame = false
    const oldCenter = { x: (before[0].x + before[1].x) / 2, y: (before[0].y + before[1].y) / 2 }
    const newCenter = { x: (after[0].x + after[1].x) / 2, y: (after[0].y + after[1].y) / 2 }
    const oldDistance = Math.hypot(before[0].x - before[1].x, before[0].y - before[1].y)
    const distance = Math.hypot(after[0].x - after[1].x, after[0].y - after[1].y)
    camera = zoomAt(
      camera,
      camera.zoom * (oldDistance > 0 ? distance / oldDistance : 1),
      oldCenter,
      size,
      minimumZoom.value
    )
    camera.x -= (newCenter.x - oldCenter.x) / camera.zoom
    camera.y -= (newCenter.y - oldCenter.y) / camera.zoom
  } else {
    if (!gesture.moved && Math.hypot(p.x - gesture.origin.x, p.y - gesture.origin.y) <= 4) return
    gesture.moved = true
    if (props.moving) {
      if (gesture.dragTree) emit('place', screenToWorld(p, camera, size))
    } else {
      autoFrame = false
      camera.x -= (p.x - gesture.last.x) / camera.zoom
      camera.y -= (p.y - gesture.last.y) / camera.zoom
      const dt = Math.max(1, performance.now() - gesture.time)
      momentum = { x: ((p.x - gesture.last.x) / dt) * 16.67, y: ((p.y - gesture.last.y) / dt) * 16.67 }
    }
  }
  gesture.last = p
  gesture.time = performance.now()
  requestDraw()
}
function up(event: PointerEvent) {
  if (props.busy) {
    cancelPointer(event)
    return
  }
  const p = local(event),
    g = gesture
  pointers.delete(event.pointerId)
  if (!g) return
  if (!pointers.size) {
    if (!g.moved && !g.pinched) {
      if (props.moving) emit('place', screenToWorld(p, camera, size))
      else emit('select', target(p))
    } else if (props.moving && g.dragTree && !g.pinched) emit('commit')
    if (g.pinched || props.moving || performance.now() - g.time > 60) momentum = { x: 0, y: 0 }
    gesture = undefined
    requestDraw()
  } else {
    g.last = [...pointers.values()][0]
    g.pinched = true
  }
}
function cancelPointer(event: PointerEvent) {
  pointers.delete(event.pointerId)
  gesture = undefined
  momentum = { x: 0, y: 0 }
}
function lostPointer(event: PointerEvent) {
  if (pointers.has(event.pointerId)) cancelPointer(event)
}
function leave() {
  if (!pointers.size && hover) {
    hover = 0
    requestDraw()
  }
}
function setZoom(value: number) {
  if (props.busy) return
  autoFrame = false
  stopAnimation()
  camera = zoomAt(camera, value, { x: size.width / 2, y: size.height / 2 }, size, minimumZoom.value)
  requestDraw()
}
function zoom(factor: number) {
  setZoom(camera.zoom * factor)
}
function slideZoom(event: Event) {
  setZoom(progressZoom(Number((event.target as HTMLInputElement).value), minimumZoom.value))
}
function updateZoomLimit() {
  if (!atlas || !size.width || !size.height) return
  minimumZoom.value = overviewMinimum(sceneBounds(props.scene, atlas), size)
  if (camera.zoom < minimumZoom.value) {
    stopAnimation()
    camera.zoom = minimumZoom.value
  }
}
function fitView() {
  if (!atlas || !size.width || !size.height) return
  updateZoomLimit()
  camera = fitCamera(sceneBounds(props.scene, atlas), size)
  scale.value = camera.zoom
}
function home() {
  if (props.busy) return
  pendingFocus = undefined
  stopAnimation()
  autoFrame = true
  fitView()
  requestDraw()
}
function flyTo(tree: ForestTree) {
  autoFrame = false
  if (!atlas || !size.width || !size.height) {
    pendingFocus = tree
    return
  }
  pendingFocus = undefined
  const to = selectionCamera(tree, camera, size, size.width < 768)
  stopAnimation()
  if (reduced) camera = to
  else animation = { from: { ...camera }, to, started: performance.now() }
  requestDraw()
}
function keydown(event: KeyboardEvent) {
  if (props.busy) return
  const delta: Record<string, ForestPoint> = {
    ArrowLeft: { x: -1, y: 0 },
    ArrowRight: { x: 1, y: 0 },
    ArrowUp: { x: 0, y: -1 },
    ArrowDown: { x: 0, y: 1 }
  }
  const direction = delta[event.key]
  if (direction) {
    event.preventDefault()
    stopAnimation()
    if (props.moving && props.preview)
      emit('place', {
        x: (props.placing?.x ?? props.preview.x) + (direction.x * 10) / camera.zoom,
        y: (props.placing?.y ?? props.preview.y) + (direction.y * 10) / camera.zoom
      })
    else {
      autoFrame = false
      camera.x += (direction.x * 50) / camera.zoom
      camera.y += (direction.y * 50) / camera.zoom
    }
    requestDraw()
  } else if (event.key === '+' || event.key === '=') {
    event.preventDefault()
    zoom(1.3)
  } else if (event.key === '-') {
    event.preventDefault()
    zoom(1 / 1.3)
  } else if (event.key === 'Escape' && props.moving) {
    event.preventDefault()
    emit('cancel')
  } else if (event.key === 'Enter' && props.moving) {
    event.preventDefault()
    emit('commit')
  }
}
function motionChanged() {
  reduced = !!media?.matches
  if (reduced) {
    momentum = { x: 0, y: 0 }
    requestDraw()
  }
}
watch(
  () => props.busy,
  busy => {
    if (busy) {
      for (const id of pointers.keys()) {
        if (canvas.value?.hasPointerCapture?.(id)) canvas.value.releasePointerCapture(id)
      }
      pointers.clear()
      gesture = undefined
      stopAnimation()
    }
  }
)
watch(
  () => props.scene,
  (scene, previous) => {
    renderer?.update(scene, performance.now())
    updateZoomLimit()
    const changedTier = scene.bounds.layoutTier !== previous.bounds.layoutTier
    if ((autoFrame || changedTier) && !props.selected && !props.moving) {
      stopAnimation()
      autoFrame = true
      fitView()
    } else if (changedTier && props.selected && !props.moving) {
      const selected = scene.trees.find(tree => tree.id === props.selected)
      if (selected) flyTo(selected)
    }
    renderer?.prepare(camera, size)
    requestDraw()
  }
)
watch(() => [props.selected, props.preview, props.placing, props.moving, theme.isDark], requestDraw)
onMounted(async () => {
  context = canvas.value?.getContext('2d') ?? null
  if (!context) {
    error.value = '当前浏览器无法绘制森林，请使用树木列表'
    return
  }
  media = window.matchMedia('(prefers-reduced-motion: reduce)')
  motionChanged()
  media.addEventListener('change', motionChanged)
  watchDpr()
  observer = new ResizeObserver(entries => {
    const { width, height } = entries[0].contentRect
    size.width = width
    size.height = height
    syncCanvasSize()
    updateZoomLimit()
    if (autoFrame) fitView()
    else if (pendingFocus) flyTo(pendingFocus)
    renderer?.prepare(camera, size)
    requestDraw()
  })
  observer.observe(host.value!)
  try {
    atlas = await loadAtlas()
    if (!disposed) {
      renderer = new SceneRenderer(props.scene, atlas)
      if (pendingFocus) flyTo(pendingFocus)
      else if (autoFrame) fitView()
      renderer.prepare(camera, size)
      requestDraw()
    }
  } catch (cause) {
    if (!disposed) error.value = cause instanceof Error ? cause.message : String(cause)
  }
})
onUnmounted(() => {
  disposed = true
  cancelAnimationFrame(frame)
  observer?.disconnect()
  media?.removeEventListener('change', motionChanged)
  dprMedia?.removeEventListener('change', onDprChange)
})
defineExpose({ flyTo, home, focus: () => canvas.value?.focus({ preventScroll: true }) })
</script>
