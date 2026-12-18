<template>
  <div class="key-trend-chart-container">
    <!-- Header -->
    <div class="chart-header flex items-center justify-between mb-3 flex-wrap gap-2">
      <div class="flex items-center gap-2">
        <UiToggleGroup v-model="selectedDuration" :disabled="isLoading">
          <UiButton value="1h" size="small">1h</UiButton>
          <UiButton value="6h" size="small">6h</UiButton>
          <UiButton value="24h" size="small">24h</UiButton>
          <UiButton value="today" size="small">今日</UiButton>
        </UiToggleGroup>
        <UiButton
          aria-label="刷新密钥趋势"
          icon
          size="small"
          variant="text"
          :loading="isLoading"
          :disabled="isLoading"
          @click="refreshData()"
        >
          <UiIcon>mdi-refresh</UiIcon>
        </UiButton>
      </div>
      <UiToggleGroup v-model="selectedView" :disabled="isLoading">
        <UiButton value="traffic" size="small"> <UiIcon size="14">mdi-chart-line</UiIcon>流量 </UiButton>
        <UiButton value="tokens" size="small"> <UiIcon size="14">mdi-chart-areaspline</UiIcon>Token I/O </UiButton>
        <UiButton v-if="isConversationProtocol(channelType)" value="cache" size="small">
          <UiIcon size="14">mdi-database</UiIcon>缓存
        </UiButton>
      </UiToggleGroup>
    </div>

    <p v-if="loadError" class="mb-2 text-sm text-destructive" role="status">
      {{ loadError }}{{ historyData ? ' · 保留上次数据' : '' }}
    </p>
    <p v-if="isLoading && hasData" class="text-xs text-muted-foreground" role="status">正在刷新，保留上次数据</p>
    <div v-if="isLoading && !hasData" class="flex justify-center items-center" style="height: 240px">
      <UiSpinner size="28" color="primary" width="3" />
    </div>

    <!-- Empty -->
    <div
      v-else-if="!loadError && !hasData"
      class="flex flex-col justify-center items-center text-muted-foreground"
      style="height: 240px"
    >
      <UiIcon size="44" class="mb-2 text-muted-foreground">mdi-chart-timeline-variant</UiIcon>
      <div class="text-xs">选定时间范围内没有 Key 使用记录</div>
    </div>

    <!-- Chart -->
    <div v-else-if="hasData" class="chart-area">
      <apexchart type="area" height="280" :options="chartOptions" :series="chartSeries" />
      <details class="mt-2 text-sm" @toggle="showData = ($event.target as HTMLDetailsElement).open">
        <summary>查看密钥趋势明细</summary>
        <div v-if="showData" class="max-h-64 overflow-auto" tabindex="0">
          <UiTable>
            <thead>
              <tr>
                <th>时段</th>
                <th>密钥与指标</th>
                <th>{{ selectedView === 'traffic' ? '请求次数' : 'Token' }}</th>
              </tr>
            </thead>
            <tbody v-for="(series, index) in chartSeries" :key="index">
              <tr v-for="point in series.data" :key="point.x">
                <td>{{ formatShortDateTime(point.x) }}</td>
                <td>{{ series.name }}</td>
                <td>{{ formatNumber(point.y) }}</td>
              </tr>
            </tbody>
          </UiTable>
        </div>
      </details>
    </div>
  </div>
</template>

<script setup lang="ts">
import UiTable from '@/shared/ui/data/Table.vue'
import UiButton from '@/shared/ui/button/Button.vue'
import UiToggleGroup from '@/shared/ui/button/ToggleGroup.vue'
import UiSpinner from '@/shared/ui/feedback/Spinner.vue'
import UiIcon from '@/shared/ui/icon/Icon.vue'
import { ref, shallowRef, computed, watch, onMounted, onUnmounted } from 'vue'
import type { ApexOptions, ApexTooltipCustomOpts } from 'apexcharts'
import { channelApiByType } from '@/features/channels/services/channels'
import type { ChannelKeyMetricsHistoryResponse, KeyHistoryDataPoint } from '@/types'
import { isConversationProtocol, type ApiTab } from '@/features/channels/services/channel-api'
import { useAutoRefresh } from '@/shared/composables/useAutoRefresh'
import { useChartPreference, type ChartDuration } from '@/shared/composables/useChartPreference'
import { useToast } from '@/shared/composables/useToast'
import { apiErrorText } from '@/shared/services/http'
import { useChartColors } from '@/shared/theme'
import { formatShortDateTime } from '@/shared/utils/datetime'
import { formatNumber, formatTokenCount } from '@/shared/utils/format'
import { defineLazyChart } from '@/shared/utils/lazyChart'
import { totalInputTokens } from '@/shared/utils/tokens'

const apexchart = defineLazyChart(() => import('vue3-apexcharts'))

const props = defineProps<{
  channelId: number
  channelType: ApiTab
}>()

const trendMetrics = {
  traffic: [{ label: '', value: (point: KeyHistoryDataPoint) => point.requestCount }],
  // 输入曲线使用后端逐条归一后的输入总量：原始 inputTokens 在不同上游口径下
  // 有的含缓存、有的只是未缓存余量，混在同一桶里无法比较；旧记录缺总量时按单条明细回退。
  tokens: [
    {
      label: 'Input',
      value: (point: KeyHistoryDataPoint) =>
        point.totalInputTokens ?? totalInputTokens(point.inputTokens, point.cacheReadTokens, point.cacheCreationTokens)
    },
    { label: 'Output', value: (point: KeyHistoryDataPoint) => point.outputTokens }
  ],
  cache: [
    { label: 'Cache Read', value: (point: KeyHistoryDataPoint) => point.cacheReadTokens },
    { label: 'Cache Write', value: (point: KeyHistoryDataPoint) => point.cacheCreationTokens }
  ]
} as const
type ViewMode = keyof typeof trendMetrics

const chartColors = useChartColors()
const { showToast } = useToast()

const { selectedView, selectedDuration, loadPreferences } = useChartPreference<ViewMode>(
  'keyTrendChart',
  () => props.channelType,
  isConversationProtocol(props.channelType) ? ['traffic', 'tokens', 'cache'] : ['traffic', 'tokens'],
  { view: 'tokens', duration: '1h' }
)

const showData = ref(false)
const loadError = ref('')
const isLoading = ref(false)
const isRefreshing = ref(false)
const historyData = shallowRef<ChannelKeyMetricsHistoryResponse | null>(null)
let refreshRequestId = 0

const { start: startAutoRefresh, stop: stopAutoRefresh } = useAutoRefresh(() => refreshData(true), isRefreshing, 2000)

// 调色板 — 低饱和的十色环，与 Instrument Deck 主题同调；
// 明暗主题共用一套中间明度值，切主题时不需要重算系列色
const keyColors = computed(() => chartColors.value.series)

const FAILURE_RATE_THRESHOLD = 0.1

const AGGREGATION_INTERVALS: Record<ChartDuration, number> = {
  '1h': 60000,
  '6h': 300000,
  '24h': 900000,
  today: 300000
}

const alignToBucket = (timestamp: number, interval: number): number => Math.floor(timestamp / interval) * interval

const hasData = computed(() => {
  if (!historyData.value) return false
  return (
    historyData.value.keys &&
    historyData.value.keys.length > 0 &&
    historyData.value.keys.some(k => k.dataPoints && k.dataPoints.length > 0)
  )
})

// 失败率色带
const timePointFailureRates = computed(() => {
  if (!historyData.value?.keys?.length) return []
  const interval = AGGREGATION_INTERVALS[selectedDuration.value]
  const timeMap = new Map<number, { totalRequests: number; totalFailures: number }>()
  historyData.value.keys.forEach(keyData => {
    keyData.dataPoints?.forEach(dp => {
      const rawTs = new Date(dp.timestamp).getTime()
      const alignedTs = alignToBucket(rawTs, interval)
      const existing = timeMap.get(alignedTs) || { totalRequests: 0, totalFailures: 0 }
      existing.totalRequests += dp.requestCount
      existing.totalFailures += dp.failureCount
      timeMap.set(alignedTs, existing)
    })
  })
  return Array.from(timeMap.entries())
    .map(([timestamp, data]) => ({
      timestamp,
      failureRate: data.totalRequests > 0 ? data.totalFailures / data.totalRequests : 0
    }))
    .sort((a, b) => a.timestamp - b.timestamp)
})

const getFailureOpacity = (failureRate: number): number => {
  const minOpacity = 0.08
  const maxOpacity = 0.65
  const normalizedRate = Math.min((failureRate - FAILURE_RATE_THRESHOLD) / (1 - FAILURE_RATE_THRESHOLD), 1)
  return minOpacity + normalizedRate * (maxOpacity - minOpacity)
}

const failureAnnotations = computed(() => {
  if (selectedView.value !== 'traffic') return []
  const rates = timePointFailureRates.value
  if (rates.length === 0) return []
  const DEFAULT_INTERVAL = AGGREGATION_INTERVALS[selectedDuration.value]
  const MAX_INTERVAL = DEFAULT_INTERVAL * 2
  const annotations: NonNullable<NonNullable<ApexOptions['annotations']>['xaxis']> = []
  rates.forEach((point, index) => {
    if (point.failureRate >= FAILURE_RATE_THRESHOLD) {
      let interval = DEFAULT_INTERVAL
      if (rates.length > 1) {
        if (index > 0) interval = point.timestamp - rates[index - 1].timestamp
        else if (index < rates.length - 1) interval = rates[index + 1].timestamp - point.timestamp
      }
      interval = Math.min(interval, MAX_INTERVAL)
      annotations.push({
        x: point.timestamp - interval / 2,
        x2: point.timestamp + interval / 2,
        fillColor: chartColors.value.danger,
        opacity: getFailureOpacity(point.failureRate),
        label: { text: '' }
      })
    }
  })
  return annotations
})

const getChartColors = (): string[] => {
  const keyCount = historyData.value?.keys?.length || 0
  if (keyCount === 0) return keyColors.value
  return historyData.value!.keys.flatMap((_, i) =>
    trendMetrics[selectedView.value].map(() => keyColors.value[i % keyColors.value.length])
  )
}

const getDashArray = (): number | number[] => {
  const keyCount = historyData.value?.keys?.length || 0
  if (selectedView.value === 'traffic' || keyCount === 0) return 0
  return Array.from({ length: keyCount * 2 }, (_, i) => (i % 2) * 5)
}

const formatChartValue = (val: number, mode: ViewMode, tooltip = false): string => {
  switch (mode) {
    case 'traffic':
      return `${Math.round(val)}${tooltip ? ' 请求' : ''}`
    case 'tokens':
    case 'cache':
      return formatTokenCount(Math.abs(val))
    default:
      return val.toString()
  }
}

// 自定义 tooltip
const escapeHtml = (str: string): string =>
  str.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;').replace(/'/g, '&#39;')

const tooltipKeyStats = (timestamp: number) => {
  const interval = AGGREGATION_INTERVALS[selectedDuration.value]
  const bucket = alignToBucket(timestamp, interval)
  return (historyData.value?.keys ?? []).flatMap((key, index) => {
    const points =
      key.dataPoints?.filter(point => alignToBucket(new Date(point.timestamp).getTime(), interval) === bucket) ?? []
    if (!points.length) return []
    const stats = points.reduce(
      (sum, point) => {
        sum.success += point.successCount
        sum.failure += point.failureCount
        sum.total += point.requestCount
        sum.tokens[0] += trendMetrics.tokens[0].value(point)
        sum.tokens[1] += point.outputTokens
        sum.cache[0] += point.cacheReadTokens
        sum.cache[1] += point.cacheCreationTokens
        return sum
      },
      { success: 0, failure: 0, total: 0, tokens: [0, 0] as [number, number], cache: [0, 0] as [number, number] }
    )
    return [
      {
        ...stats,
        keyMask: escapeHtml(key.keyMask),
        color: keyColors.value[index % keyColors.value.length],
        model: escapeHtml(
          [...new Set(points.flatMap(point => point.model?.split(', ') ?? []))].filter(Boolean).join(', ')
        ),
        cacheHitRate: stats.tokens[0] > 0 ? (stats.cache[0] / stats.tokens[0]) * 100 : undefined
      }
    ]
  })
}

const buildTrafficTooltip = ({ seriesIndex, dataPointIndex, w }: ApexTooltipCustomOpts): string => {
  if (!historyData.value?.keys) return ''
  const timestamp = w.globals.seriesX[seriesIndex][dataPointIndex]
  const timeStr = formatShortDateTime(timestamp)
  const keyStats = tooltipKeyStats(timestamp).filter(stat => stat.total > 0)
  if (keyStats.length === 0) return ''
  const grandTotal = keyStats.reduce((total, stat) => total + stat.total, 0)
  const grandFailure = keyStats.reduce((total, stat) => total + stat.failure, 0)

  const grandFailureRate = grandTotal > 0 ? ((grandFailure / grandTotal) * 100).toFixed(1) : '0'
  const hasFailure = grandFailure > 0

  let html = `<div style="padding: 10px 14px; font-size: 12px; min-width: 220px;">`
  html += `<div style="font-weight: 600; margin-bottom: 8px; color: ${hasFailure ? chartColors.value.danger : 'inherit'}; border-bottom: 1px solid var(--border); padding-bottom: 6px;">${timeStr}</div>`
  keyStats.forEach(stat => {
    const failureRate = stat.total > 0 ? ((stat.failure / stat.total) * 100).toFixed(0) : '0'
    const hasKeyFailure = stat.failure > 0
    html += `<div style="display: flex; align-items: center; margin: 5px 0; gap: 6px;">`
    html += `<span style="width: 8px; height: 8px; border-radius: 50%; background: ${stat.color}; flex-shrink: 0;"></span>`
    html += `<span style="flex: 1; white-space: nowrap; overflow: hidden; text-overflow: ellipsis;">${stat.keyMask}${stat.model ? ` <span style="font-size: 10px; color: var(--muted-foreground);">(${stat.model})</span>` : ''}</span>`
    html += `<span style="font-weight: 600;">${stat.total}</span>`
    if (hasKeyFailure) {
      html += `<span style="color: ${chartColors.value.danger}; font-size: 11px; margin-left: 4px;">${stat.failure}失(${failureRate}%)</span>`
    }
    html += `</div>`
  })
  if (keyStats.length > 1) {
    html += `<div style="border-top: 1px solid var(--border); margin-top: 8px; padding-top: 6px; font-weight: 600; display: flex; justify-content: space-between;">`
    html += `<span>合计: ${grandTotal} 请求</span>`
    if (hasFailure)
      html += `<span style="color: ${chartColors.value.danger};">${grandFailure} 失败 (${grandFailureRate}%)</span>`
    html += `</div>`
  }
  html += `</div>`
  return html
}

const buildDualTooltip = ({ seriesIndex, dataPointIndex, w }: ApexTooltipCustomOpts): string => {
  if (!historyData.value?.keys) return ''
  const timestamp = w.globals.seriesX[seriesIndex][dataPointIndex]
  const timeStr = formatShortDateTime(timestamp)
  const mode = selectedView.value
  const [first, second] = mode === 'tokens' ? trendMetrics.tokens : trendMetrics.cache
  const keyStats = tooltipKeyStats(timestamp)
    .map(stat => {
      const [val1, val2] = mode === 'tokens' ? stat.tokens : stat.cache
      return { ...stat, val1, val2, cacheHitRate: mode === 'cache' ? stat.cacheHitRate : undefined }
    })
    .filter(stat => stat.val1 > 0 || stat.val2 > 0)
  if (keyStats.length === 0) return ''

  let html = `<div style="padding: 10px 14px; font-size: 12px; min-width: 240px;">`
  html += `<div style="font-weight: 600; margin-bottom: 8px; border-bottom: 1px solid var(--border); padding-bottom: 6px;">${timeStr}</div>`
  keyStats.forEach(stat => {
    html += `<div style="margin-bottom: 8px; padding-bottom: 6px; border-bottom: 1px dashed var(--border-soft);">`
    html += `<div style="display: flex; align-items: center; gap: 6px; font-weight: 500; margin-bottom: 3px;">`
    html += `<span style="width: 8px; height: 8px; border-radius: 50%; background: ${stat.color}; flex-shrink: 0;"></span>`
    html += `<span style="flex: 1;">${stat.keyMask}${stat.model ? ` <span style="font-size: 10px; color: var(--muted-foreground); font-weight: normal;">(${stat.model})</span>` : ''}</span>`
    html += `</div>`
    html += `<div style="padding-left: 14px; display: flex; gap: 16px; font-size: 11px; color: var(--muted-foreground);">`
    html += `<span>${first.label}: <b style="color: var(--foreground);">${formatTokenCount(stat.val1)}</b></span>`
    html += `<span>${second.label}: <b style="color: var(--foreground);">${formatTokenCount(stat.val2)}</b></span>`
    html += `</div>`
    if (stat.cacheHitRate !== undefined) {
      const hitColor =
        stat.cacheHitRate >= 50
          ? chartColors.value.jade
          : stat.cacheHitRate >= 20
            ? chartColors.value.indigo
            : chartColors.value.copper
      html += `<div style="padding-left: 14px; font-size: 11px; color: ${hitColor}; margin-top: 2px;">缓存命中率: <b>${stat.cacheHitRate.toFixed(1)}%</b></div>`
    }
    html += `</div>`
  })
  html += `</div>`
  return html
}

const chartOptions = computed<ApexOptions>(() => {
  const mode = selectedView.value
  const tc = chartColors.value
  const valueAxis = () => ({
    labels: { formatter: (val: number) => formatChartValue(val, mode), style: { fontSize: '11px', colors: tc.text } },
    min: 0,
    axisBorder: { show: false },
    axisTicks: { show: false }
  })

  let yaxisConfig: ApexOptions['yaxis']
  if (mode === 'tokens' || mode === 'cache') {
    const keys = historyData.value?.keys
    yaxisConfig = []
    // 没有数据时也保留第一对坐标轴。
    for (let i = 0; i < (keys?.length || 1); i++) {
      const mask = keys?.[i]?.keyMask
      for (const [side, metric] of trendMetrics[mode].entries()) {
        yaxisConfig.push({
          ...valueAxis(),
          seriesName: mask ? `${mask} ${metric.label}` : undefined,
          show: i === 0,
          ...(side === 1 ? { opposite: true } : {})
        })
      }
    }
  } else {
    yaxisConfig = valueAxis()
  }

  return {
    chart: {
      toolbar: { show: false },
      zoom: { enabled: false },
      background: 'transparent',
      fontFamily: 'inherit',
      sparkline: { enabled: false },
      animations: {
        enabled: false
      },
      dropShadow: {
        enabled: true,
        top: 0,
        left: 0,
        blur: 3,
        opacity: 0.08
      }
    },
    theme: { mode: chartColors.value.isDark ? 'dark' : 'light' },
    colors: getChartColors(),
    fill: {
      type: 'gradient',
      gradient: {
        shadeIntensity: 1,
        opacityFrom: 0.35,
        opacityTo: 0.04,
        stops: [0, 85, 100]
      }
    },
    dataLabels: { enabled: false },
    stroke: {
      curve: 'smooth',
      width: 2,
      dashArray: getDashArray(),
      lineCap: 'round'
    },
    grid: {
      borderColor: tc.grid,
      strokeDashArray: 4,
      padding: { left: 8, right: 8 },
      xaxis: { lines: { show: true } },
      yaxis: { lines: { show: true } }
    },
    xaxis: {
      type: 'datetime',
      labels: {
        datetimeUTC: false,
        format: 'HH:mm',
        style: { fontSize: '11px', colors: tc.text, fontFamily: 'inherit' }
      },
      axisBorder: { show: false },
      axisTicks: { show: false },
      crosshairs: {
        show: true,
        width: 1,
        position: 'back',
        stroke: { color: tc.grid, width: 1, dashArray: 3 }
      }
    },
    yaxis: yaxisConfig,
    annotations: { xaxis: failureAnnotations.value },
    tooltip: {
      theme: chartColors.value.isDark ? 'dark' : 'light',
      x: { format: 'MM-dd HH:mm' },
      y: { formatter: (val: number) => formatChartValue(val, mode, true) },
      custom: mode === 'traffic' ? buildTrafficTooltip : buildDualTooltip,
      style: { fontSize: '12px', fontFamily: 'inherit' }
    },
    legend: { show: false },
    markers: { size: 0, hover: { size: 4 } }
  }
})

const chartSeries = computed(() => {
  const keys = historyData.value?.keys
  if (!keys) return []
  const metrics = trendMetrics[selectedView.value]
  return keys.flatMap(key =>
    metrics.map(({ label, value }) => ({
      name: label ? `${key.keyMask} ${label}` : key.keyMask,
      data: key.dataPoints.map(point => ({ x: new Date(point.timestamp).getTime(), y: value(point) }))
    }))
  )
})

const refreshData = async (isAutoRefresh = false) => {
  const requestId = ++refreshRequestId
  isRefreshing.value = true
  if (!isAutoRefresh) isLoading.value = true
  try {
    const newData = await channelApiByType(props.channelType).getChannelKeyMetricsHistory(
      props.channelId,
      selectedDuration.value
    )
    if (requestId !== refreshRequestId) return
    // series 的变化由包装组件更新图表，保留一个绘制入口。
    loadError.value = ''
    historyData.value = newData
  } catch (error) {
    if (requestId !== refreshRequestId) return
    loadError.value = apiErrorText(error, '获取密钥趋势失败')
    // 2 秒自动刷新失败时不弹 toast、不清空图表，避免断连期间持续刷屏；手动刷新才提示。
    if (!isAutoRefresh) {
      showToast(apiErrorText(error, '获取 Key 历史数据失败'), 'error')
      historyData.value = null
    }
  } finally {
    if (requestId === refreshRequestId) {
      isRefreshing.value = false
      if (!isAutoRefresh) isLoading.value = false
    }
  }
}

watch(
  selectedDuration,
  () => {
    refreshData()
  },
  { flush: 'sync' }
)
watch(
  () => props.channelType,
  () => {
    const oldDuration = selectedDuration.value
    const prefs = loadPreferences()
    historyData.value = null
    if (oldDuration === prefs.duration) refreshData()
  }
)

onMounted(() => {
  refreshData()
  startAutoRefresh()
})
onUnmounted(() => {
  ++refreshRequestId
  stopAutoRefresh()
})
defineExpose({ refreshData })
</script>

<style scoped>
@reference "@/styles/index.css";

.key-trend-chart-container {
  @apply [padding:16px_20px] [background:var(--surface)] [border-top:1px_solid_color-mix(in_srgb,_var(--outline)_15%,_transparent)];
}

.chart-header {
  @apply flex-wrap gap-2;
}

.chart-area {
  @apply mt-1;
}
</style>
