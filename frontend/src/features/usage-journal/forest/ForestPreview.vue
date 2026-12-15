<template>
  <div class="relative h-full w-full">
    <canvas
      ref="canvas"
      width="320"
      height="240"
      class="h-full w-full object-contain"
      role="img"
      :aria-label="label"
    ></canvas>
    <p
      v-if="error"
      class="absolute inset-x-2 bottom-2 rounded-control bg-popover p-2 text-center text-xs text-muted-foreground"
      role="status"
    >
      {{ error }}
    </p>
  </div>
</template>
<script setup lang="ts">
import { onMounted, onUnmounted, ref, watch } from 'vue'
import type { ForestTree, TreeKind, TreeCondition } from '@/types/forest'
import { loadAtlas, drawSprite, sprite, type Atlas } from '@/features/usage-journal/forest/render/atlas'
import { drawTree } from '@/features/usage-journal/forest/render/tree'
import { drawLandmark } from '@/features/usage-journal/forest/render/terrain'
import { useTheme } from '@/shared/theme/useTheme'
import { drawNight } from '@/features/usage-journal/forest/render/night'
const props = withDefaults(
  defineProps<{
    label: string
    kind?: TreeKind
    treeStyle?: number
    accessory?: string
    landscape?: string
    variant?: number
    condition?: TreeCondition
  }>(),
  { kind: 'usage', treeStyle: 0, accessory: '', landscape: '', variant: 0, condition: 'healthy' }
)
const theme = useTheme(),
  canvas = ref<HTMLCanvasElement>(),
  error = ref('')
let atlas: Atlas | undefined,
  active = true
function draw() {
  const el = canvas.value
  const ctx = el?.getContext('2d')
  if (!atlas || !el) return
  if (!ctx) {
    error.value = '当前浏览器无法绘制预览'
    return
  }
  const dpr = Math.min(2, window.devicePixelRatio || 1)
  if (el.width !== 320 * dpr || el.height !== 240 * dpr) {
    el.width = 320 * dpr
    el.height = 240 * dpr
  }
  ctx.setTransform(dpr, 0, 0, dpr, 0, 0)
  ctx.clearRect(0, 0, 320, 240)
  ctx.save()
  try {
    ctx.translate(160, 210)
    if (props.landscape === 'trail') {
      for (let i = 0; i < 5; i++) drawSprite(ctx, atlas, sprite(atlas, 'companion:stones'), (i - 2) * 29, -i * 20, 0.65)
    } else if (props.landscape) drawLandmark(ctx, atlas, props.landscape, { x: 0, y: 0 }, 0)
    else {
      ctx.scale(1.65, 1.65)
      drawTree(
        ctx,
        atlas,
        {
          id: 0,
          kind: props.kind,
          style: props.treeStyle,
          name: '',
          x: 0,
          y: 0,
          variant: props.variant,
          accessory: props.accessory,
          condition: props.condition,
          conditionRevision: 0,
          assetVersion: 2,
          planted: 0
        } satisfies ForestTree,
        0
      )
    }
    ctx.restore()
    if (theme.isDark) {
      ctx.save()
      ctx.globalCompositeOperation = 'source-atop'
      drawNight(ctx, 320, 240)
      ctx.restore()
    }
    error.value = ''
  } catch (cause) {
    ctx.restore()
    error.value = cause instanceof Error ? cause.message : String(cause)
  }
}
watch(
  () => [props.kind, props.treeStyle, props.accessory, props.landscape, props.variant, props.condition, theme.isDark],
  draw
)
onMounted(async () => {
  try {
    atlas = await loadAtlas()
    if (active) draw()
  } catch (cause) {
    if (active) error.value = cause instanceof Error ? cause.message : String(cause)
  }
})
onUnmounted(() => {
  active = false
})
</script>
