<template>
  <div class="relative min-w-0">
    <div v-if="options.zoom" class="flex justify-end gap-1">
      <UiButton
        size="x-small"
        variant="text"
        aria-label="框选缩放"
        :aria-pressed="selecting"
        @click="selecting = !selecting"
        >框选</UiButton
      >
      <UiButton size="x-small" variant="text" aria-label="放大" @click="zoom(0.5)">＋</UiButton>
      <UiButton size="x-small" variant="text" aria-label="缩小" @click="zoom(2)">－</UiButton>
      <UiButton size="x-small" variant="text" @click="setRange(undefined)">重置</UiButton>
    </div>
    <div class="relative" :style="{ height: `${height}px` }">
      <canvas
        ref="canvas"
        role="img"
        :aria-label="series.map(line => line.name).join('、') || options.empty"
        :class="{ 'cursor-crosshair touch-pan-y': options.zoom && selecting }"
        @pointerdown="begin"
        @pointermove="move"
        @pointerup="finish"
        @pointercancel="cancel"
      ></canvas>
      <div v-if="!hasPoints" class="absolute inset-0 grid place-items-center text-xs text-muted-foreground">
        {{ options.empty }}
      </div>
      <div v-if="selection" class="pointer-events-none absolute bg-primary/15" :style="selection"></div>
      <div
        ref="tooltip"
        class="trend-tip pointer-events-none absolute z-10 rounded-card bg-card text-foreground shadow-lg border border-border"
        hidden
      ></div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import {
  BarController,
  BarElement,
  CategoryScale,
  Chart,
  Filler,
  Legend,
  LinearScale,
  LineController,
  LineElement,
  PointElement,
  Tooltip,
  type ChartDataset,
  type ChartOptions,
  type TooltipModel,
  type ScriptableContext
} from 'chart.js'
import UiButton from '@/shared/ui/button/Button.vue'
import { formatClockTime, formatShortDateTime, toDateTimeLocal } from '@/shared/utils/datetime'
import {
  singleTimeRange,
  zoomRange,
  type TrendOptions,
  type TrendRange,
  type TrendSeries
} from '@/shared/utils/trendChart'

Chart.register(
  LineController,
  BarController,
  LineElement,
  PointElement,
  BarElement,
  LinearScale,
  CategoryScale,
  Filler,
  Tooltip,
  Legend
)

type Kind = 'line' | 'bar'
type Points = TrendSeries['data']
const props = defineProps<{ type: Kind | 'area'; height: number; series: TrendSeries[]; options: TrendOptions }>()
const emit = defineEmits<{ pointSelect: [index: number] }>()
const canvas = ref<HTMLCanvasElement>()
const tooltip = ref<HTMLDivElement>()
const selecting = ref(true)
const selection = ref<{ left: string; top: string; width: string; height: string }>()
const hasPoints = computed(() => props.series.some(series => series.data.some(point => point.y !== null)))
let chart: Chart<Kind, Points> | undefined
let activeType: Kind | undefined
let range: TrendRange | undefined
let start: number | undefined
let dragged = false

function setRange(next: TrendRange | undefined) {
  range = next
  render()
}
function zoom(factor: number) {
  const points = props.series[0]?.data
  if (!chart || !points || points.length < 2) return
  const full = { min: Number(points[0].x), max: Number(points[points.length - 1].x) }
  if (full.max > full.min) setRange(zoomRange(full, range ?? full, factor))
}
function begin(event: PointerEvent) {
  dragged = false
  if (!props.options.zoom || !selecting.value || !chart || event.button !== 0) return
  const { left, right, top, bottom } = chart.chartArea
  if (event.offsetX < left || event.offsetX > right || event.offsetY < top || event.offsetY > bottom) return
  start = event.offsetX
  canvas.value?.setPointerCapture(event.pointerId)
}
function move(event: PointerEvent) {
  if (start === undefined || !chart) return
  const { left, right, top, bottom } = chart.chartArea
  const x = Math.min(right, Math.max(left, event.offsetX))
  if (Math.abs(x - start) > 5) dragged = true
  selection.value = {
    left: `${Math.min(start, x)}px`,
    width: `${Math.abs(x - start)}px`,
    top: `${top}px`,
    height: `${bottom - top}px`
  }
}
function cancel() {
  start = undefined
  selection.value = undefined
}
function finish(event: PointerEvent) {
  if (!chart || start === undefined) return
  const { left, right } = chart.chartArea
  const x = Math.min(right, Math.max(left, event.offsetX))
  if (Math.abs(x - start) > 5) {
    dragged = true
    const min = chart.scales.x.getValueForPixel(Math.min(x, start))
    const max = chart.scales.x.getValueForPixel(Math.max(x, start))
    if (min !== undefined && max !== undefined && max > min) setRange({ min, max })
  }
  cancel()
}

function showTooltip(model: TooltipModel<Kind>) {
  const el = tooltip.value
  if (!el) return
  const time = model.dataPoints?.[0]?.parsed.x
  const html = model.opacity && time != null ? props.options.tooltip?.(time) : ''
  el.hidden = !html
  if (!html) return
  // 调用方对模型名、密钥掩码等外部文本逐项转义。
  el.innerHTML = html
  const width = el.parentElement!.clientWidth
  const left = model.caretX + el.offsetWidth + 12 <= width ? model.caretX + 12 : model.caretX - el.offsetWidth - 12
  el.style.left = `${Math.max(0, left)}px`
  el.style.top = `${Math.max(0, Math.min(model.caretY - el.offsetHeight / 2, props.height - el.offsetHeight))}px`
}

function drawCrosshair({ ctx, chartArea, tooltip }: Chart<Kind>) {
  if (!props.options.tooltip || !tooltip?.opacity) return
  const x = tooltip.dataPoints[0]?.element.x
  if (x === undefined) return
  ctx.save()
  ctx.strokeStyle = props.options.theme.grid
  ctx.setLineDash([3, 3])
  ctx.beginPath()
  ctx.moveTo(x, chartArea.top)
  ctx.lineTo(x, chartArea.bottom)
  ctx.stroke()
  ctx.restore()
}

function drawBands({ ctx, chartArea, scales }: Chart<Kind>) {
  if (!props.options.bands?.length) return
  const { top, left, width, height } = chartArea
  ctx.save()
  ctx.beginPath()
  ctx.rect(left, top, width, height)
  ctx.clip()
  for (const band of props.options.bands) {
    const x = scales.x.getPixelForValue(band.x)
    ctx.fillStyle = band.fillColor
    ctx.globalAlpha = band.opacity
    ctx.fillRect(x, top, scales.x.getPixelForValue(band.x2) - x, height)
  }
  ctx.restore()
}

function datasets(): ChartDataset<Kind, Points>[] {
  const options = props.options
  return props.series.map(({ name, data }, index): ChartDataset<Kind, Points> => {
    const color = options.colors[index]
    const base = { label: name, data: data.map(({ x, y }) => ({ x, y })), borderColor: color, backgroundColor: color }
    if (props.type === 'bar')
      return {
        ...base,
        type: 'bar',
        borderWidth: 0,
        borderRadius: 2,
        barPercentage: options.columnWidth ?? 0.55,
        categoryPercentage: 1
      }
    const secondary = options.dual && index % 2 === 1
    // Chart.js 对每个点求值，同一条曲线只在尺寸改变时重建渐变。
    let gradient: ReturnType<CanvasRenderingContext2D['createLinearGradient']> | undefined
    let gradientArea: { top: number; bottom: number } | undefined
    return {
      ...base,
      type: 'line',
      yAxisID: secondary ? 'secondary' : 'y',
      borderDash: secondary ? [5, 5] : [],
      fill: props.type === 'area',
      borderWidth: 2,
      tension: options.smooth ? 0.35 : 0,
      pointRadius: data.length === 1 ? 3 : 0,
      pointHoverRadius: 5,
      pointHitRadius: 6,
      backgroundColor: ({ chart }: ScriptableContext<'line'>) => {
        const area = chart.chartArea
        if (!area || props.type !== 'area' || color.startsWith('var(')) return color
        if (gradient && gradientArea?.top === area.top && gradientArea.bottom === area.bottom) return gradient
        gradientArea = area
        gradient = chart.ctx.createLinearGradient(0, area.top, 0, area.bottom)
        gradient.addColorStop(0, `color-mix(in srgb, ${color} ${options.smooth ? 35 : 28}%, transparent)`)
        gradient.addColorStop(1, `color-mix(in srgb, ${color} 3%, transparent)`)
        return gradient
      }
    }
  })
}

function chartOptions(): ChartOptions<Kind> {
  const o = props.options
  const { text, grid, tooltipBg, tooltipBorder } = o.theme
  const domain =
    range ?? (o.category || o.minTime !== undefined ? undefined : singleTimeRange(props.series, o.interval ?? 60000))
  const axis = {
    min: 0,
    max: o.max,
    stacked: !!o.stacked,
    border: { display: false, dash: [3, 3] },
    grid: { color: grid },
    ticks: { color: text, font: { size: 11 }, callback: (v: number | string) => o.axisLabel(Number(v)) }
  }
  return {
    responsive: true,
    maintainAspectRatio: false,
    animation: false,
    color: text,
    interaction: { mode: o.tooltip ? 'nearest' : 'index', axis: 'x', intersect: false },
    onClick(event, _active, instance) {
      if (dragged || !event.native) return
      const hit = instance.getElementsAtEventForMode(event.native, 'nearest', { intersect: true }, false)[0]
      if (hit) emit('pointSelect', hit.index)
    },
    scales: {
      x: {
        type: o.category ? 'category' : 'linear',
        stacked: !!o.stacked,
        offset: !!o.category || (props.type === 'bar' && o.minTime === undefined),
        min: domain?.min ?? o.minTime,
        max: domain?.max ?? o.maxTime,
        border: { display: false, dash: [3, 3] },
        grid: { color: grid, display: !!o.smooth },
        ticks: {
          color: text,
          font: { size: 11 },
          maxRotation: 0,
          maxTicksLimit: 8,
          callback(value) {
            if (o.category) return this.getLabelForValue(Number(value))
            return o.longRange ? formatShortDateTime(Number(value)) : formatClockTime(Number(value))
          }
        }
      },
      y: { ...axis, title: { display: !!o.title, text: o.title ?? '', color: text } },
      ...(o.dual
        ? {
            secondary: {
              ...axis,
              type: 'linear' as const,
              axis: 'y' as const,
              position: 'right' as const,
              grid: { display: false }
            }
          }
        : {})
    },
    plugins: {
      legend: {
        display: !!o.legend,
        position: o.legend ?? 'top',
        align: o.legendAlign ?? 'center',
        labels: { color: text, usePointStyle: true, pointStyle: 'circle', boxHeight: 7, font: { size: 11 } }
      },
      tooltip: {
        enabled: !o.tooltip,
        backgroundColor: tooltipBg,
        bodyColor: text,
        titleColor: text,
        borderColor: tooltipBorder,
        borderWidth: 1,
        external: o.tooltip ? ({ tooltip }) => showTooltip(tooltip) : undefined,
        callbacks: {
          title(items) {
            const first = items[0]
            if (!first) return ''
            if (o.category) return `第 ${first.label} 轮`
            const time = first.parsed.x
            if (time === null) return ''
            return o.zoom ? toDateTimeLocal(time).replace('T', ' ') : formatShortDateTime(time)
          },
          label(item) {
            const value = item.parsed.y
            return `${item.dataset.label}：${value === null ? '—' : o.valueLabel(value)}`
          }
        }
      }
    }
  }
}

function render() {
  if (!canvas.value) return
  if (tooltip.value) tooltip.value.hidden = true
  const type = props.type === 'bar' ? 'bar' : 'line'
  const data = {
    labels: props.options.category ? props.series[0]?.data.map(p => String(p.x)) : [],
    datasets: datasets()
  }
  if (chart && activeType === type) {
    chart.data = data
    chart.options = chartOptions()
    chart.update('none')
    return
  }
  chart?.destroy()
  activeType = type
  chart = new Chart<Kind, Points>(canvas.value, {
    type,
    data,
    options: chartOptions(),
    plugins: [{ id: 'trend-overlays', beforeDatasetsDraw: drawBands, afterDatasetsDraw: drawCrosshair }]
  })
}
onMounted(render)
watch(
  () => [props.series, props.type, props.options],
  () => {
    if (range) {
      const points = props.series[0]?.data
      if (!points?.length || Number(points[0].x) > range.max || Number(points[points.length - 1].x) < range.min)
        range = undefined
    }
    render()
  },
  { flush: 'post' }
)
onBeforeUnmount(() => chart?.destroy())
</script>

<style scoped>
.trend-tip {
  max-width: 100%;
  overflow-wrap: anywhere;
}
</style>
