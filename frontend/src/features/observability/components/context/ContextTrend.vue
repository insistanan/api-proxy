<template>
  <section class="context-trend panel-surface" aria-label="全会话上下文趋势" :aria-busy="loading">
    <div class="trend-heading">
      <div>
        <strong>上下文概览</strong>
        <p v-if="overview">全会话 {{ overview.calls }} 次调用 · {{ overview.knownCalls }} 次有可比较快照</p>
      </div>
      <div class="trend-heading-actions">
        <UiBadge v-if="peakPoint" size="small" variant="tonal" color="secondary"
          >峰值 {{ estimatedLabel(peakPoint.peak?.estimatedTokens || 0) }}</UiBadge
        >
        <slot name="heading-actions" />
      </div>
    </div>
    <UiAlert v-if="error" type="error"
      >{{ error }} <UiButton size="small" variant="text" @click="load">重试</UiButton></UiAlert
    >
    <p v-else-if="!overview" role="status">{{ loading ? '正在读取会话摘要…' : '暂无趋势数据' }}</p>
    <p v-else-if="overview.calls === 0">暂无会话日志，记录可能尚未生成或已清理。</p>
    <template v-if="overview && overview.calls > 0">
      <template v-if="overview.knownCalls">
        <div class="trend-workspace">
          <div class="context-readout">
            <span class="readout-label">{{ snapshotLabel }}</span>
            <template v-if="displayPoint?.peak">
              <div class="readout-value">
                <strong>≈{{ formatNumber(displayPoint.peak.estimatedTokens) }}</strong
                ><span>Token</span>
              </div>
              <p class="readout-meta">
                <span v-if="displayRound">第 {{ displayRound }} 轮 · </span
                >{{ displayPoint.peak.messageCount }} 条已保存消息<span v-if="displayPoint.requestId">
                  · #{{ displayPoint.requestId.slice(0, 8) }}</span
                >
              </p>
              <div class="context-composition" aria-label="已保存内容的估算分布">
                <span
                  v-for="part in displayParts"
                  :key="part.kind"
                  :style="{ flexGrow: part.estimatedTokens, backgroundColor: contextKind(part.kind).color }"
                  :title="`${contextKind(part.kind).label}：${estimatedLabel(part.estimatedTokens)}`"
                ></span>
              </div>
              <dl class="composition-legend">
                <div v-for="part in displayParts" :key="part.kind">
                  <dt>
                    <i :style="{ backgroundColor: contextKind(part.kind).color }"></i>{{ contextKind(part.kind).label }}
                  </dt>
                  <dd>{{ formatNumber(part.estimatedTokens) }}</dd>
                </div>
              </dl>
            </template>
            <p v-else class="readout-empty">所选趋势点没有可比较的上下文快照。</p>
            <p class="readout-footnote">仅估算已保存内容，非模型窗口占用。</p>
          </div>
          <div class="trend-chart">
            <div class="trend-chart-heading">
              <strong>上下文变化</strong
              ><span>{{
                overview.bucketSize > 1
                  ? `按轮次 · 每组最多 ${overview.bucketSize} 轮 · 组内峰值`
                  : '按轮次 · 每轮一次网关调用'
              }}</span>
            </div>
            <apexchart
              type="bar"
              :height="fullscreen ? 320 : 190"
              :options="chartOptions"
              :series="series"
              @data-point-selection="selectPoint"
            />
            <div class="trend-selection">
              <UiSelect v-model="selectedPointIndex" :items="pointItems" label="选择轮次或时段" clearable />
              <UiButton
                size="small"
                variant="tonal"
                color="primary"
                :disabled="!selectedPoint?.requestId"
                @click="selectedPoint?.requestId && emit('locate', selectedPoint.requestId)"
                >定位调用</UiButton
              >
            </div>
            <p
              v-if="selectedDelta != null"
              class="trend-delta"
              :class="selectedDelta > 0 ? 'delta-up' : selectedDelta < 0 ? 'delta-down' : ''"
            >
              较前一快照 {{ selectedDelta > 0 ? '+' : '' }}{{ formatNumber(selectedDelta) }} Token
            </p>
          </div>
        </div>
        <details class="trend-data">
          <summary>查看上下文估算数据</summary>
          <p class="trend-description">
            {{
              overview.bucketSize > 1
                ? `每组最多 ${overview.bucketSize} 次调用，显示组内上下文估算峰值`
                : '按调用顺序展示已保存输入的上下文估算'
            }}。尾部摘要、缺失数据与服务端历史引用不参与比较。
          </p>
          <div class="trend-data__scroll" :class="{ 'trend-data__scroll--fullscreen': fullscreen }">
            <UiTable>
              <thead>
                <tr>
                  <th>轮次</th>
                  <th>开始时间</th>
                  <th>调用 / 有快照</th>
                  <th>峰值估算</th>
                  <th>请求</th>
                </tr>
              </thead>
              <tbody>
                <tr v-for="({ point, rounds }, index) in trendPoints" :key="index">
                  <td>{{ rounds }}</td>
                  <td>{{ formatDateTime(point.firstAt) }}</td>
                  <td>{{ point.calls }} / {{ point.knownCalls }}</td>
                  <td>{{ point.peak ? estimatedLabel(point.peak.estimatedTokens) : '--' }}</td>
                  <td>
                    <UiButton
                      size="x-small"
                      variant="text"
                      color="primary"
                      :disabled="!point.requestId"
                      @click="point.requestId && emit('locate', point.requestId)"
                      >{{ point.requestId?.slice(0, 8) || '--' }}</UiButton
                    >
                  </td>
                </tr>
              </tbody>
            </UiTable>
          </div>
        </details>
      </template>
      <p v-else>历史日志尚未记录可比较的上下文摘要；新调用将在结束后出现在这里。</p>
    </template>
  </section>
</template>

<script setup lang="ts">
import UiButton from '@/shared/ui/button/Button.vue'
import UiTable from '@/shared/ui/data/Table.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiBadge from '@/shared/ui/feedback/Badge.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import { computed, ref, shallowRef, watch } from 'vue'
import { useLatestLoad } from '@/shared/composables/useLatestLoad'
import type { ApexOptions } from 'apexcharts'
import { ApiError } from '@/shared/services/http'
import { observabilityApi } from '@/api/observability'
import type { ContextOverview, ContextTrendPoint } from '@/types/logs'
import { contextKind, estimatedLabel } from '@/features/observability/utils/contextPresentation'
import { formatDateTime } from '@/shared/utils/datetime'
import { formatCompactNumber, formatNumber } from '@/shared/utils/format'
import { defineLazyChart } from '@/shared/utils/lazyChart'
import { useChartColors } from '@/shared/theme'

const apexchart = defineLazyChart(() => import('vue3-apexcharts'))
const props = defineProps<{ groupKey: string; version: string; fullscreen?: boolean }>()
const emit = defineEmits<{ locate: [requestId: string] }>()
const overview = shallowRef<ContextOverview | null>(null)
const loading = ref(false)
const error = ref('')
const selectedPointIndex = ref<number | null>(null)
const chartColors = useChartColors()
const reads = useLatestLoad(loading)
let loadedKey = ''
const peakPoint = computed(() =>
  overview.value?.points.reduce<ContextTrendPoint | undefined>(
    (highest, point) =>
      point.peak && (!highest?.peak || point.peak.estimatedTokens > highest.peak.estimatedTokens) ? point : highest,
    undefined
  )
)
const selectedPoint = computed(() =>
  typeof selectedPointIndex.value === 'number' ? overview.value?.points[selectedPointIndex.value] : undefined
)
const latestPoint = computed(() =>
  overview.value?.points
    .slice()
    .reverse()
    .find(point => point.peak)
)
const displayPoint = computed(() => selectedPoint.value || latestPoint.value)
const trendPoints = computed(() => {
  let last = 0
  return (
    overview.value?.points.map(point => {
      const first = last + 1
      last += point.calls
      return { point, first, rounds: first === last ? String(first) : `${first}–${last}` }
    }) ?? []
  )
})
const displayRound = computed(() => {
  const point = displayPoint.value
  return (
    point?.peakRound ?? (point?.calls === 1 ? trendPoints.value.find(item => item.point === point)?.first : undefined)
  )
})
const displayParts = computed(() =>
  [...(displayPoint.value?.peak?.parts || [])].sort((a, b) => b.estimatedTokens - a.estimatedTokens)
)
const snapshotLabel = computed(() =>
  selectedPoint.value
    ? '所选趋势点快照'
    : (overview.value?.bucketSize || 1) > 1
      ? '最近一组的峰值快照'
      : '最近可比较快照'
)
const selectedDelta = computed(() => {
  const index = selectedPointIndex.value
  if (typeof index !== 'number' || !selectedPoint.value?.peak) return null
  const previous = overview.value?.points
    .slice(0, index)
    .reverse()
    .find(point => point.peak)?.peak
  return previous ? selectedPoint.value.peak.estimatedTokens - previous.estimatedTokens : null
})
const pointItems = computed(() =>
  trendPoints.value.map(({ point, rounds }, index) => ({
    title: `第 ${rounds} 轮 · ${formatDateTime(point.firstAt)} · ${point.peak ? estimatedLabel(point.peak.estimatedTokens) : '无快照'}`,
    value: index
  }))
)
const kinds = computed(() =>
  Array.from(new Set(overview.value?.points.flatMap(point => point.peak?.parts.map(part => part.kind) || []) || []))
)
const series = computed(() =>
  kinds.value.map(kind => ({
    name: contextKind(kind).label,
    data: trendPoints.value.map(({ point, rounds }) => ({
      x: rounds,
      y: point.peak ? point.peak.parts.find(part => part.kind === kind)?.estimatedTokens || 0 : null
    }))
  }))
)
const chartOptions = computed<ApexOptions>(() => {
  const colors = chartColors.value
  return {
    chart: {
      type: 'bar',
      stacked: true,
      background: 'transparent',
      animations: { enabled: false },
      toolbar: { show: false }
    },
    theme: { mode: chartColors.value.isDark ? 'dark' : 'light' },
    colors: kinds.value.map(kind => contextKind(kind).color),
    plotOptions: { bar: { columnWidth: '72%', borderRadius: 2 } },
    dataLabels: { enabled: false },
    grid: { borderColor: colors.grid, strokeDashArray: 3, padding: { left: 10, right: 10 } },
    xaxis: {
      type: 'category',
      tickAmount: trendPoints.value.length > 8 ? 8 : undefined,
      labels: { style: { colors: colors.text, fontSize: '11px' } },
      axisBorder: { show: false },
      axisTicks: { show: false }
    },
    yaxis: {
      min: 0,
      title: { text: '估算 Token', style: { color: colors.text, fontWeight: 400 } },
      labels: { style: { colors: colors.text, fontSize: '11px' }, formatter: formatCompactNumber }
    },
    legend: {
      show: true,
      position: 'top',
      horizontalAlign: 'left',
      fontSize: '11px',
      labels: { colors: colors.text },
      markers: { size: 5, strokeWidth: 0 },
      itemMargin: { horizontal: 8 }
    },
    tooltip: {
      theme: chartColors.value.isDark ? 'dark' : 'light',
      shared: true,
      intersect: false,
      x: { formatter: (value: number | string) => `第 ${value} 轮` },
      y: { formatter: (value: number) => estimatedLabel(Math.round(value)) }
    },
    noData: { text: '暂无可比较快照', style: { color: colors.text } }
  }
})
function selectPoint(_event: unknown, _seriesIndex: number, config: { dataPointIndex?: number }) {
  if (typeof config.dataPointIndex === 'number') selectedPointIndex.value = config.dataPointIndex
}
async function load() {
  if (loadedKey !== props.groupKey) {
    overview.value = null
    loadedKey = props.groupKey
    selectedPointIndex.value = null
  }
  error.value = ''
  return reads.run(
    signal => observabilityApi.getLogContextOverview(props.groupKey, signal),
    result => {
      overview.value = result
    },
    failure => {
      if (failure instanceof ApiError && failure.status === 404)
        overview.value = { calls: 0, knownCalls: 0, bucketSize: 1, points: [] }
      else error.value = failure instanceof Error ? failure.message : '读取上下文趋势失败'
    }
  )
}
watch(
  () => [props.groupKey, props.version],
  () => {
    void load()
  },
  { immediate: true }
)
</script>

<style scoped>
@reference "@/styles/index.css";

.context-trend {
  @apply my-4 p-4 border border-border rounded-card;
  container: context-overview / inline-size;
}
.trend-heading {
  @apply flex flex-wrap items-center justify-between gap-3 pb-3 border-b border-border;
}
.trend-heading strong {
  @apply text-sm font-semibold;
}
.trend-heading p,
.trend-description {
  @apply mt-1 text-muted-foreground text-xs;
}
.trend-heading-actions {
  @apply flex flex-wrap items-center gap-2;
}
.trend-description {
  @apply mb-2 leading-relaxed;
}
.trend-workspace {
  @apply grid [grid-template-columns:minmax(180px,_0.8fr)_minmax(0,_1.6fr)] gap-5 pt-4;
}
.context-readout {
  @apply min-w-0 pr-5 border-r border-border;
}
.readout-label {
  @apply text-xs font-medium text-muted-foreground;
}
.readout-value {
  @apply flex flex-wrap items-baseline gap-2 mt-1 tabular-nums;
}
.readout-value strong {
  @apply text-[28px] leading-tight font-semibold tracking-tight;
}
.readout-value > span {
  @apply text-xs text-muted-foreground;
}
.readout-meta {
  @apply mt-1 text-[11px] text-muted-foreground;
}
.context-composition {
  @apply flex h-2 gap-px overflow-hidden rounded-badge mt-4 mb-3 bg-muted;
}
.context-composition span {
  @apply basis-0;
}
.composition-legend {
  @apply grid gap-1.5 m-0 text-xs;
}
.composition-legend > div {
  @apply flex items-center justify-between gap-3;
}
.composition-legend dt {
  @apply flex items-center gap-1.5 min-w-0 text-muted-foreground;
}
.composition-legend i {
  @apply w-1.5 h-1.5 shrink-0 rounded-badge;
}
.composition-legend dd {
  @apply m-0 tabular-nums;
}
.readout-footnote,
.readout-empty {
  @apply mt-3 text-[11px] leading-relaxed text-muted-foreground;
}
.trend-chart {
  @apply min-w-0;
}
.trend-chart-heading {
  @apply flex flex-wrap items-center justify-between gap-2 text-xs;
}
.trend-chart-heading strong {
  @apply font-medium;
}
.trend-chart-heading span {
  @apply text-muted-foreground;
}
.trend-selection {
  @apply flex items-center gap-2.5 flex-wrap;
}
.trend-selection .ui-field-root {
  @apply [flex:1_1_180px] min-w-0;
}
.trend-delta {
  @apply mt-2 text-xs tabular-nums;
}
.delta-up {
  @apply text-warning;
}
.delta-down {
  @apply text-success;
}
.trend-data {
  @apply mt-3 pt-2 border-t border-border text-muted-foreground text-xs;
}
.trend-data summary {
  @apply [padding:6px_0] cursor-pointer;
}
.trend-data__scroll {
  @apply max-h-65 overflow-auto;
}
.trend-data__scroll--fullscreen {
  @apply max-h-none;
}
@container context-overview (max-width: 620px) {
  .trend-workspace {
    @apply grid-cols-1 gap-4;
  }
  .context-readout {
    @apply border-r-0 border-b pr-0 pb-4;
  }
  .composition-legend {
    @apply grid-cols-2 gap-x-6;
  }
}
@container context-overview (max-width: 340px) {
  .composition-legend {
    @apply grid-cols-1;
  }
}
</style>
