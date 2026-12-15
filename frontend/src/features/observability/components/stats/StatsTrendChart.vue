<template>
  <section class="trend-panel" :aria-busy="loading" aria-label="调用趋势">
    <div class="trend-panel__header">
      <div>
        <h3>{{ currentMode.label }}</h3>
        <p>
          {{ formatStatNumber(activeBuckets) }} 个活跃时段 · 尝试峰值 {{ formatStatNumber(peakRequests) }} 次 · Token
          峰值 {{ formatStatNumber(peakTokens) }}
        </p>
      </div>
      <UiToggleGroup :model-value="mode" aria-label="趋势指标" @update:model-value="emit('update:mode', $event)">
        <UiButton v-for="item in modes" :key="item.value" :value="item.value" size="small">{{
          item.shortLabel
        }}</UiButton>
      </UiToggleGroup>
    </div>
    <div class="trend-controls">
      <UiToggleGroup v-model="view" aria-label="趋势视图">
        <UiButton value="chart" size="small">趋势图</UiButton>
        <UiButton value="table" size="small">数据明细 · {{ points.length }}</UiButton>
      </UiToggleGroup>
      <template v-if="view === 'table'">
        <UiSwitch v-model="hideEmpty" label="隐藏空时段" />
        <UiSelect v-model="pageSize" :items="pageSizeItems" label="每页" class="trend-page-size" />
      </template>
    </div>
    <p v-if="loading && hasData" role="status" class="text-xs text-muted-foreground">正在刷新，显示上次统计</p>
    <UiProgress :active="loading" :indeterminate="loading" color="primary" height="2" />
    <div v-if="!hasData && !loading" class="trend-empty">
      <EmptyState
        variant="inline"
        icon="mdi-chart-timeline-variant"
        title="当前范围没有调用数据"
        description="可以扩大时间范围、清除筛选，或检查调用日志保留策略。"
      />
    </div>
    <template v-else>
      <div
        v-if="view === 'chart'"
        @pointerdown.capture="beginPointer"
        @pointerup.capture="endPointer"
        @pointercancel="cancelPointer"
      >
        <apexchart
          :type="chartType"
          :height="height"
          :options="chartOptions"
          :series="series"
          @data-point-selection="handleBarSelect"
          @marker-click="handleMarkerSelect"
        />
      </div>
      <div v-else class="trend-data">
        <div class="trend-data__scroll">
          <UiTable>
            <thead>
              <tr>
                <th>时段起点</th>
                <th>尝试</th>
                <th>成功</th>
                <th>成功率</th>
                <th>失败/中止</th>
                <th>重试</th>
                <th>输入总量（含缓存）</th>
                <th>输出 Token</th>
                <th>缓存读取</th>
                <th>缓存创建</th>
                <th>平均耗时</th>
                <th>平均首字</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="{ point, index } in tableRows" :key="point.timestamp">
                <td>
                  <UiButton
                    size="x-small"
                    variant="text"
                    color="primary"
                    :disabled="loading || !point.requestCount"
                    @click="emit('pointSelect', index)"
                    >{{ formatShortDateTime(point.timestamp) }}</UiButton
                  >
                </td>
                <td>{{ formatStatNumber(point.requestCount) }}</td>
                <td>{{ formatStatNumber(point.successCount) }}</td>
                <td>{{ point.requestCount ? formatStatPercent(point.successRate) : '--' }}</td>
                <td :class="{ 'text-destructive': point.failureCount > 0 }">
                  {{ formatStatNumber(point.failureCount) }}
                </td>
                <td>{{ formatStatNumber(point.retriedCount) }}</td>
                <td>{{ formatStatNumber(point.inputTokens) }}</td>
                <td>{{ formatStatNumber(point.outputTokens) }}</td>
                <td>{{ formatStatNumber(point.cacheReadTokens) }}</td>
                <td>{{ formatStatNumber(point.cacheCreationTokens) }}</td>
                <td>{{ formatStatMs(point.avgDurationMs) }}</td>
                <td>{{ formatStatMs(point.avgFirstTokenMs) }}</td>
              </tr>
            </tbody>
          </UiTable>
        </div>
        <UiPagination
          v-if="pageCount > 1"
          :model-value="currentPage"
          :length="pageCount"
          aria-label="趋势明细分页"
          @update:model-value="page = $event"
        />
      </div>
    </template>
  </section>
</template>

<script setup lang="ts">
import UiButton from '@/shared/ui/button/Button.vue'
import UiToggleGroup from '@/shared/ui/button/ToggleGroup.vue'
import UiTable from '@/shared/ui/data/Table.vue'
import UiProgress from '@/shared/ui/feedback/Progress.vue'
import UiSwitch from '@/shared/ui/check/Switch.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import UiPagination from '@/shared/ui/data/Pagination.vue'
import { computed, ref, watch } from 'vue'
import type { ApexOptions } from 'apexcharts'
import type { RequestStatsPoint } from '@/types/metrics'
import { defineLazyChart } from '@/shared/utils/lazyChart'
import { useChartColors } from '@/shared/theme'
import { formatCompactNumber } from '@/shared/utils/format'
import { formatStatMs, formatStatNumber, formatStatPercent } from '@/features/observability/utils/statsFormat'
import { formatShortDateTime } from '@/shared/utils/datetime'
import EmptyState from '@/shared/components/feedback/EmptyState.vue'

export type StatsTrendMode = 'traffic' | 'tokens' | 'cache' | 'latency' | 'errors' | 'rates'

const apexchart = defineLazyChart(() => import('vue3-apexcharts'))
const props = withDefaults(
  defineProps<{
    points: RequestStatsPoint[]
    mode: StatsTrendMode
    loading?: boolean
    from?: string
    to?: string
    compact?: boolean
  }>(),
  { loading: false, compact: false }
)
const emit = defineEmits<{ 'update:mode': [value: StatsTrendMode]; pointSelect: [index: number] }>()

const modes: Array<{ value: StatsTrendMode; label: string; shortLabel: string }> = [
  { value: 'traffic', label: '请求与成功趋势', shortLabel: '请求' },
  { value: 'tokens', label: 'Token 输入与输出', shortLabel: 'Token' },
  { value: 'cache', label: '缓存读取与创建', shortLabel: '缓存' },
  { value: 'latency', label: '耗时与首字趋势', shortLabel: '耗时' },
  { value: 'errors', label: '失败与重试趋势', shortLabel: '异常' },
  { value: 'rates', label: '成功率、重试率与缓存命中率', shortLabel: '比率' }
]
const view = ref('chart')
const hideEmpty = ref(false)
const page = ref(1)
const pageSize = ref(25)
const pageSizeItems = [25, 50, 100, 200].map(value => ({ title: `${value} 行`, value }))
const indexedPoints = computed(() =>
  props.points.map((point, index) => ({ point, index, timestamp: new Date(point.timestamp).getTime() }))
)
const filteredPoints = computed(() =>
  hideEmpty.value ? indexedPoints.value.filter(({ point }) => point.requestCount > 0) : indexedPoints.value
)
const pageCount = computed(() => Math.max(1, Math.ceil(filteredPoints.value.length / pageSize.value)))
const currentPage = computed(() => Math.min(page.value, pageCount.value))
const tableRows = computed(() =>
  filteredPoints.value.slice((currentPage.value - 1) * pageSize.value, currentPage.value * pageSize.value)
)
watch([hideEmpty, pageSize], () => {
  page.value = 1
})
const activeBuckets = computed(() => props.points.filter(point => point.requestCount > 0).length)
const peakRequests = computed(() => Math.max(0, ...props.points.map(point => point.requestCount)))
const peakTokens = computed(() => Math.max(0, ...props.points.map(point => point.inputTokens + point.outputTokens)))
const currentMode = computed(() => modes.find(item => item.value === props.mode) || modes[0]!)
const chartType = computed(() =>
  props.mode === 'errors' ? 'bar' : props.mode === 'latency' || props.mode === 'rates' ? 'line' : 'area'
)
const height = computed(() => (props.compact ? 220 : 320))
const hasData = computed(() =>
  props.points.some(point => point.requestCount > 0 || point.inputTokens > 0 || point.outputTokens > 0)
)
const chartColors = useChartColors()

const series = computed(() => {
  const data = (pick: (point: RequestStatsPoint) => number | null) =>
    indexedPoints.value.map(({ point, timestamp }) => ({ x: timestamp, y: pick(point) }))
  switch (props.mode) {
    case 'traffic':
      return [
        { name: '上游尝试', data: data(point => point.requestCount) },
        { name: '成功', data: data(point => point.successCount) },
        { name: '失败/中止', data: data(point => point.failureCount) }
      ]
    case 'tokens':
      return [
        { name: '输入总量（含缓存）', data: data(point => point.inputTokens) },
        { name: '输出 Token', data: data(point => point.outputTokens) }
      ]
    case 'cache':
      return [
        { name: '缓存读取', data: data(point => point.cacheReadTokens) },
        { name: '缓存创建', data: data(point => point.cacheCreationTokens) }
      ]
    case 'latency':
      return [
        { name: '平均总耗时', data: data(point => (point.avgDurationMs > 0 ? Math.round(point.avgDurationMs) : null)) },
        {
          name: '平均首字耗时',
          data: data(point => (point.avgFirstTokenMs > 0 ? Math.round(point.avgFirstTokenMs) : null))
        }
      ]
    case 'errors':
      return [
        { name: '失败/中止', data: data(point => point.failureCount) },
        { name: '重试', data: data(point => point.retriedCount) }
      ]
    case 'rates':
      return [
        { name: '成功率', data: data(point => (point.requestCount ? point.successRate : null)) },
        {
          name: '重试率',
          data: data(point => (point.requestCount ? (point.retriedCount / point.requestCount) * 100 : null))
        },
        { name: '缓存命中率', data: data(point => (point.requestCount ? point.cacheHitRate : null)) }
      ]
    default:
      return []
  }
})
const colors = computed(() => {
  switch (props.mode) {
    case 'traffic':
      return [chartColors.value.indigo, chartColors.value.jade, chartColors.value.danger]
    case 'tokens':
      return [chartColors.value.violet, chartColors.value.copper]
    case 'cache':
      return [chartColors.value.teal, chartColors.value.copper]
    case 'latency':
      return [chartColors.value.rose, chartColors.value.blue]
    case 'errors':
      return [chartColors.value.danger, chartColors.value.ochre]
    case 'rates':
      return [chartColors.value.jade, chartColors.value.ochre, chartColors.value.teal]
    default:
      return []
  }
})
const longRange = computed(() =>
  props.from && props.to ? new Date(props.to).getTime() - new Date(props.from).getTime() > 36 * 3600000 : false
)
const chartOptions = computed<ApexOptions>(() => {
  const colorsForTheme = chartColors.value
  const latency = props.mode === 'latency'
  const rates = props.mode === 'rates'
  return {
    chart: {
      background: 'transparent',
      foreColor: colorsForTheme.text,
      fontFamily: 'inherit',
      animations: { enabled: false },
      toolbar: {
        show: true,
        tools: { download: false, selection: false, zoom: true, zoomin: true, zoomout: true, pan: false, reset: true }
      },
      zoom: { enabled: true, type: 'x', autoScaleYaxis: true }
    },
    theme: { mode: chartColors.value.isDark ? 'dark' : 'light' },
    colors: colors.value,
    dataLabels: { enabled: false },
    markers: { size: 0, hover: { size: 5 } },
    stroke: { curve: 'straight', width: props.mode === 'errors' ? 0 : 2, dashArray: 0 },
    fill: {
      type: chartType.value === 'area' ? 'gradient' : 'solid',
      gradient: { opacityFrom: 0.28, opacityTo: 0.03, stops: [0, 95, 100] }
    },
    plotOptions: { bar: { columnWidth: '55%', borderRadius: 3 } },
    grid: { borderColor: colorsForTheme.grid, strokeDashArray: 3, padding: { top: 18, left: 12, right: 12 } },
    xaxis: {
      type: 'datetime',
      labels: {
        datetimeUTC: false,
        format: longRange.value ? 'MM/dd HH:mm' : 'HH:mm',
        style: { colors: colorsForTheme.text, fontSize: '11px' }
      },
      axisBorder: { show: false },
      axisTicks: { show: false },
      tooltip: { enabled: false }
    },
    yaxis: {
      min: 0,
      max: rates ? 100 : undefined,
      labels: {
        formatter: (value: number) =>
          latency ? formatStatMs(value) : rates ? formatStatPercent(value) : formatCompactNumber(value),
        style: { colors: colorsForTheme.text, fontSize: '11px' }
      },
      title: {
        text: latency ? '耗时' : rates ? '%' : props.mode === 'traffic' || props.mode === 'errors' ? '次' : 'Token',
        style: { color: colorsForTheme.text, fontWeight: 400 }
      }
    },
    legend: {
      show: true,
      position: 'bottom',
      horizontalAlign: 'center',
      fontSize: '12px',
      labels: { colors: colorsForTheme.text },
      markers: { size: 5, strokeWidth: 0, shape: 'circle' },
      itemMargin: { horizontal: 8 }
    },
    tooltip: {
      theme: chartColors.value.isDark ? 'dark' : 'light',
      shared: true,
      intersect: false,
      x: { format: 'yyyy-MM-dd HH:mm' },
      y: {
        formatter: (value: number) =>
          latency
            ? formatStatMs(value)
            : rates
              ? formatStatPercent(value)
              : `${formatStatNumber(value)}${props.mode === 'traffic' || props.mode === 'errors' ? ' 次' : ' Token'}`
      }
    },
    noData: { text: '暂无数据', style: { color: colorsForTheme.text } }
  }
})
type PointSelection = { dataPointIndex?: number }
let pointerStart: { x: number; y: number } | undefined
let dragged = false
function beginPointer(event: PointerEvent) {
  pointerStart = { x: event.clientX, y: event.clientY }
  dragged = false
}
function endPointer(event: PointerEvent) {
  if (pointerStart)
    dragged = Math.abs(event.clientX - pointerStart.x) > 5 || Math.abs(event.clientY - pointerStart.y) > 5
  pointerStart = undefined
}
function cancelPointer() {
  dragged = true
  pointerStart = undefined
}
function handlePointSelect(config: PointSelection) {
  const index = config?.dataPointIndex
  if (
    !props.loading &&
    !dragged &&
    typeof index === 'number' &&
    Number.isInteger(index) &&
    index >= 0 &&
    props.points[index]?.requestCount
  )
    emit('pointSelect', index)
}
function handleBarSelect(_event: unknown, _context: unknown, config: PointSelection) {
  if (props.mode === 'errors') handlePointSelect(config)
}
function handleMarkerSelect(_event: unknown, _context: unknown, config: PointSelection) {
  if (props.mode !== 'errors') handlePointSelect(config)
}
</script>

<style scoped>
@reference "@/styles/index.css";

.trend-panel {
  @apply relative min-w-0 [padding:18px_20px_12px] [border:1px_solid_color-mix(in_srgb,_var(--outline)_18%,_transparent)] rounded-card bg-card;
}
.trend-panel__header {
  @apply flex flex-wrap items-start justify-between gap-x-4 gap-y-2 mb-3;
}
h3 {
  @apply m-0 [font-size:15px] [font-weight:650];
}
p {
  @apply [margin:5px_0_0] text-muted-foreground [font-size:12px];
}
.trend-empty {
  @apply min-h-65 grid [place-items:center];
}
.trend-controls {
  @apply flex flex-wrap items-end gap-3 mb-3;
}
.trend-page-size {
  @apply w-24;
}
.trend-panel :deep(.apexcharts-toolbar > div[class$='-icon'] svg) {
  fill: var(--chart-text);
}
.trend-panel :deep(.apexcharts-toolbar > div:is(:hover, .apexcharts-selected) svg) {
  fill: var(--primary);
}
.trend-data {
  @apply mt-1 text-muted-foreground [font-size:12px];
}
.trend-data__scroll {
  @apply min-w-0;
}
.trend-data :deep(.ui-table) {
  @apply max-h-100 overflow-auto;
}
.trend-data :deep(th) {
  @apply sticky top-0 z-10 bg-card whitespace-nowrap;
}
.trend-data :deep(td) {
  @apply whitespace-nowrap tabular-nums;
}
.trend-data :deep(th:nth-child(n + 2)),
.trend-data :deep(td:nth-child(n + 2)) {
  @apply text-end;
}
@media (max-width: 600px) {
  .trend-panel {
    @apply [padding:14px_10px_10px];
  }
}
</style>
