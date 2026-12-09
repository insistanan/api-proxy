<template>
  <div class="key-trend-chart-container">
    <!-- Header -->
    <div class="chart-header flex items-center justify-between mb-3 flex-wrap gap-2">
      <div class="flex items-center gap-2">
        <UiToggleGroup v-model="selectedDuration" mandatory density="compact" variant="outlined" divided :disabled="isLoading" color="primary">
          <UiButton value="1h" size="small">1h</UiButton>
          <UiButton value="6h" size="small">6h</UiButton>
          <UiButton value="24h" size="small">24h</UiButton>
          <UiButton value="today" size="small">今日</UiButton>
        </UiToggleGroup>
        <UiButton icon size="small" variant="text" :loading="isLoading" :disabled="isLoading" @click="refreshData()">
          <UiIcon>mdi-refresh</UiIcon>
        </UiButton>
      </div>
      <UiToggleGroup v-model="selectedView" mandatory density="compact" variant="outlined" divided :disabled="isLoading" color="primary">
        <UiButton value="traffic" size="small">
          <UiIcon start size="14">mdi-chart-line</UiIcon>流量
        </UiButton>
        <UiButton value="tokens" size="small">
          <UiIcon start size="14">mdi-chart-areaspline</UiIcon>Token I/O
        </UiButton>
        <UiButton value="cache" size="small">
          <UiIcon start size="14">mdi-database</UiIcon>缓存
        </UiButton>
      </UiToggleGroup>
    </div>

    <!-- Loading -->
    <div v-if="isLoading" class="flex justify-center items-center" style="height: 240px">
      <UiSpinner indeterminate size="28" color="primary" width="3" />
    </div>

    <!-- Empty -->
    <div v-else-if="!hasData" class="flex flex-col justify-center items-center text-muted-foreground" style="height: 240px">
      <UiIcon size="44" class="mb-2 text-muted-foreground">mdi-chart-timeline-variant</UiIcon>
      <div class="text-xs">选定时间范围内没有 Key 使用记录</div>
    </div>

    <!-- Chart -->
    <div v-else class="chart-area">
      <apexchart type="area" height="280" :options="chartOptions" :series="chartSeries" />
    </div>
  </div>
</template>

<script setup lang="ts">
import UiButton from '@/shared/ui/button/Button.vue'
import UiToggleGroup from '@/shared/ui/button/ToggleGroup.vue'
import UiSpinner from '@/shared/ui/feedback/Spinner.vue'
import UiIcon from '@/shared/ui/icon/Icon.vue'
import { ref, shallowRef, computed, watch, onMounted, onUnmounted } from 'vue'
import VueApexCharts from 'vue3-apexcharts'
import type { ApexOptions } from 'apexcharts'
import { channelApiByType } from '@/features/channels/services/channels'
import type { ChannelKeyMetricsHistoryResponse, KeyHistoryDataPoint } from '@/types'
import type { ApiTab } from '@/features/channels/services/channel-api'
import { useAutoRefresh } from '@/shared/composables/useAutoRefresh'
import { useChartPreference, type ChartDuration } from '@/shared/composables/useChartPreference'
import { useToast } from '@/shared/composables/useToast'
import { useChartColors } from '@/shared/theme'
import { formatShortDateTime } from '@/shared/utils/datetime'
import { formatTokenCount } from '@/shared/utils/format'
import { totalInputTokens } from '@/shared/utils/tokens'

const apexchart = VueApexCharts

const props = defineProps<{
  channelId: number
  channelType: ApiTab
}>()

const trendMetrics = {
  traffic: [{ label: '', value: (point: KeyHistoryDataPoint) => point.requestCount }],
  // 输入曲线使用后端逐条归一后的输入总量：原始 inputTokens 在不同上游口径下
  // 有的含缓存、有的只是未缓存余量，混在同一桶里无法比较；旧记录缺总量时按单条明细回退。
  tokens: [
    { label: 'Input', value: (point: KeyHistoryDataPoint) => point.totalInputTokens ?? totalInputTokens(point.inputTokens, point.cacheReadTokens, point.cacheCreationTokens) },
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
  ['traffic', 'tokens', 'cache'],
  { view: 'tokens', duration: '1h' },
)

const isLoading = ref(false)
const isRefreshing = ref(false)
const historyData = shallowRef<ChannelKeyMetricsHistoryResponse | null>(null)
let refreshRequestId = 0

const { start: startAutoRefresh, stop: stopAutoRefresh } = useAutoRefresh(
  () => refreshData(true), isRefreshing, 2000,
)

// 调色板 — 低饱和的十色环，与 Instrument Deck 主题同调；
// 明暗主题共用一套中间明度值，切主题时不需要重算系列色
const keyColors = computed(() => chartColors.value.series)

const FAILURE_RATE_THRESHOLD = 0.1

const AGGREGATION_INTERVALS: Record<ChartDuration, number> = {
  '1h': 60000, '6h': 300000, '24h': 900000, 'today': 300000
}

const getAggregationInterval = (duration: ChartDuration): number => {
  const interval = AGGREGATION_INTERVALS[duration]
  if (interval === undefined) return 60000
  return interval
}

const alignToBucket = (timestamp: number, interval: number): number =>
  Math.floor(timestamp / interval) * interval

const hasData = computed(() => {
  if (!historyData.value) return false
  return historyData.value.keys &&
    historyData.value.keys.length > 0 &&
    historyData.value.keys.some(k => k.dataPoints && k.dataPoints.length > 0)
})

// 失败率色带
const timePointFailureRates = computed(() => {
  if (!historyData.value?.keys?.length) return []
  const interval = getAggregationInterval(selectedDuration.value)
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
  const minOpacity = 0.08; const maxOpacity = 0.65
  const normalizedRate = Math.min((failureRate - FAILURE_RATE_THRESHOLD) / (1 - FAILURE_RATE_THRESHOLD), 1)
  return minOpacity + normalizedRate * (maxOpacity - minOpacity)
}

const failureAnnotations = computed(() => {
  if (selectedView.value !== 'traffic') return []
  const rates = timePointFailureRates.value
  if (rates.length === 0) return []
  const DEFAULT_INTERVAL = getAggregationInterval(selectedDuration.value)
  const MAX_INTERVAL = DEFAULT_INTERVAL * 2
  const annotations: any[] = []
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
  if (selectedView.value === 'traffic') {
    return historyData.value!.keys.map((_, i) => keyColors.value[i % keyColors.value.length])
  }
  const colors: string[] = []
  for (let i = 0; i < keyCount; i++) {
    const color = keyColors.value[i % keyColors.value.length]
    colors.push(color); colors.push(color)
  }
  return colors
}

const getDashArray = (): number | number[] => {
  if (selectedView.value === 'traffic') return 0
  const keyCount = historyData.value?.keys?.length || 0
  const dashArray: number[] = []
  for (let i = 0; i < keyCount; i++) { dashArray.push(0); dashArray.push(5) }
  return dashArray.length > 0 ? dashArray : 0
}

const formatAxisValue = (val: number, mode: ViewMode): string => {
  switch (mode) {
    case 'traffic': return Math.round(val).toString()
    case 'tokens': case 'cache': return formatTokenCount(Math.abs(val))
    default: return val.toString()
  }
}

const formatTooltipValue = (val: number, mode: ViewMode): string => {
  switch (mode) {
    case 'traffic': return `${Math.round(val)} 请求`
    case 'tokens': case 'cache': return formatTokenCount(Math.abs(val))
    default: return val.toString()
  }
}

// 自定义 tooltip
const escapeHtml = (str: string): string =>
  str.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;').replace(/'/g, '&#39;')

const buildTrafficTooltip = ({ seriesIndex, dataPointIndex, w }: any): string => {
  if (!historyData.value?.keys) return ''
  const timestamp = w.globals.seriesX[seriesIndex][dataPointIndex]
  const timeStr = formatShortDateTime(timestamp)
  const interval = getAggregationInterval(selectedDuration.value)
  const alignedTimestamp = alignToBucket(timestamp, interval)

  const keyStats: { keyMask: string; success: number; failure: number; total: number; color: string; model: string }[] = []
  let grandTotal = 0; let grandFailure = 0

  historyData.value.keys.forEach((keyData, keyIndex) => {
    const matchingPoints = keyData.dataPoints?.filter(p => {
      const dpTimestamp = new Date(p.timestamp).getTime()
      return alignToBucket(dpTimestamp, interval) === alignedTimestamp
    }) || []
    if (matchingPoints.length > 0) {
      const aggregated = matchingPoints.reduce((acc, dp) => {
        acc.success += dp.successCount; acc.failure += dp.failureCount
        acc.total += dp.requestCount
        if (dp.model) acc.models.push(dp.model)
        return acc
      }, { success: 0, failure: 0, total: 0, models: [] as string[] })
      const uniqueModels = Array.from(new Set(aggregated.models.flatMap(m => m.split(', '))).values()).filter(m => !!m)
      const modelStr = escapeHtml(uniqueModels.join(', '))
      if (aggregated.total > 0) {
        keyStats.push({ keyMask: escapeHtml(keyData.keyMask), success: aggregated.success, failure: aggregated.failure, total: aggregated.total, color: keyColors.value[keyIndex % keyColors.value.length], model: modelStr })
        grandTotal += aggregated.total; grandFailure += aggregated.failure
      }
    }
  })
  if (keyStats.length === 0) return ''

  const grandFailureRate = grandTotal > 0 ? (grandFailure / grandTotal * 100).toFixed(1) : '0'
  const hasFailure = grandFailure > 0

  let html = `<div style="padding: 10px 14px; font-size: 12px; min-width: 220px;">`
  html += `<div style="font-weight: 600; margin-bottom: 8px; color: ${hasFailure ? chartColors.value.danger : 'inherit'}; border-bottom: 1px solid var(--border); padding-bottom: 6px;">${timeStr}</div>`
  keyStats.forEach(stat => {
    const failureRate = stat.total > 0 ? (stat.failure / stat.total * 100).toFixed(0) : '0'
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
    if (hasFailure) html += `<span style="color: ${chartColors.value.danger};">${grandFailure} 失败 (${grandFailureRate}%)</span>`
    html += `</div>`
  }
  html += `</div>`
  return html
}

const buildDualTooltip = ({ seriesIndex, dataPointIndex, w }: any): string => {
  if (!historyData.value?.keys) return ''
  const timestamp = w.globals.seriesX[seriesIndex][dataPointIndex]
  const timeStr = formatShortDateTime(timestamp)
  const mode = selectedView.value
  const [first, second] = mode === 'tokens' ? trendMetrics.tokens : trendMetrics.cache
  const interval = getAggregationInterval(selectedDuration.value)
  const alignedTimestamp = alignToBucket(timestamp, interval)

  const keyStats: { keyMask: string; color: string; model: string; val1: number; val2: number; cacheHitRate?: number }[] = []

  historyData.value.keys.forEach((keyData, keyIndex) => {
    const matchingPoints = keyData.dataPoints?.filter(p => {
      const dpTimestamp = new Date(p.timestamp).getTime()
      return alignToBucket(dpTimestamp, interval) === alignedTimestamp
    }) || []
    if (matchingPoints.length > 0) {
      const aggregated = matchingPoints.reduce((acc, dp) => {
        acc.val1 += first.value(dp)
        acc.val2 += second.value(dp)
        if (dp.model) acc.models.push(dp.model)
        return acc
      }, { val1: 0, val2: 0, models: [] as string[] })
      const uniqueModels = Array.from(new Set(aggregated.models.flatMap(m => m.split(', '))).values()).filter(m => !!m)
      const modelStr = escapeHtml(uniqueModels.join(', '))
      let cacheHit: number | undefined
      if (mode === 'cache') {
        // 后端已按单点口径逐条归一，直接累加 totalInputTokens；不能用原始 inputTokens，
        // 否则同桶内的总量式与未缓存式请求会被混在一起算错。旧后端没有该字段时才按单点回退。
        let inputTotal = 0
        let readTotal = 0
        matchingPoints.forEach(p => {
          inputTotal += p.totalInputTokens ?? totalInputTokens(p.inputTokens, p.cacheReadTokens, p.cacheCreationTokens)
          readTotal += p.cacheReadTokens
        })
        cacheHit = inputTotal > 0 ? (readTotal / inputTotal) * 100 : undefined
      }
      if (aggregated.val1 > 0 || aggregated.val2 > 0) {
        keyStats.push({ keyMask: escapeHtml(keyData.keyMask), color: keyColors.value[keyIndex % keyColors.value.length], model: modelStr, val1: aggregated.val1, val2: aggregated.val2, cacheHitRate: cacheHit })
      }
    }
  })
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
      const hitColor = stat.cacheHitRate >= 50 ? chartColors.value.jade : stat.cacheHitRate >= 20 ? chartColors.value.indigo : chartColors.value.copper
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
    labels: { formatter: (val: number) => formatAxisValue(val, mode), style: { fontSize: '11px', colors: tc.text } },
    min: 0, axisBorder: { show: false }, axisTicks: { show: false }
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
          ...valueAxis(), seriesName: mask ? `${mask} ${metric.label}` : undefined,
          show: i === 0, ...(side === 1 ? { opposite: true } : {})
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
        enabled: true, top: 0, left: 0, blur: 3, opacity: 0.08
      }
    },
    theme: { mode: chartColors.value.isDark ? 'dark' : 'light' },
    colors: getChartColors(),
    fill: {
      type: 'gradient',
      gradient: {
        shadeIntensity: 1, opacityFrom: 0.35, opacityTo: 0.04, stops: [0, 85, 100]
      }
    },
    dataLabels: { enabled: false },
    stroke: {
      curve: 'smooth', width: 2,
      dashArray: getDashArray(),
      lineCap: 'round'
    },
    grid: {
      borderColor: tc.grid, strokeDashArray: 4,
      padding: { left: 8, right: 8 },
      xaxis: { lines: { show: true } },
      yaxis: { lines: { show: true } }
    },
    xaxis: {
      type: 'datetime',
      labels: {
        datetimeUTC: false, format: 'HH:mm',
        style: { fontSize: '11px', colors: tc.text, fontFamily: 'inherit' }
      },
      axisBorder: { show: false }, axisTicks: { show: false },
      crosshairs: {
        show: true, width: 1, position: 'back',
        stroke: { color: tc.grid, width: 1, dashArray: 3 }
      }
    },
    yaxis: yaxisConfig,
    annotations: { xaxis: failureAnnotations.value },
    tooltip: {
      theme: chartColors.value.isDark ? 'dark' : 'light',
      x: { format: 'MM-dd HH:mm' },
      y: { formatter: (val: number) => formatTooltipValue(val, mode) },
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
  return keys.flatMap(key => metrics.map(({ label, value }) => ({
    name: label ? `${key.keyMask} ${label}` : key.keyMask,
    data: key.dataPoints.map(point => ({ x: new Date(point.timestamp).getTime(), y: value(point) }))
  })))
})

const refreshData = async (isAutoRefresh = false) => {
  const requestId = ++refreshRequestId
  isRefreshing.value = true
  if (!isAutoRefresh) isLoading.value = true
  try {
    const newData = await channelApiByType(props.channelType).getChannelKeyMetricsHistory(props.channelId, selectedDuration.value)
    if (requestId !== refreshRequestId) return
    // series 的变化由包装组件更新图表，保留一个绘制入口。
    historyData.value = newData
  } catch (error) {
    if (requestId !== refreshRequestId) return
    console.error('Failed to fetch key metrics history:', error)
    // 2 秒自动刷新失败时不弹 toast、不清空图表，避免断连期间持续刷屏；手动刷新才提示。
    if (!isAutoRefresh) {
      showToast(error instanceof Error ? error.message : '获取 Key 历史数据失败', 'error')
      historyData.value = null
    }
  } finally {
    if (requestId === refreshRequestId) {
      isRefreshing.value = false
      if (!isAutoRefresh) isLoading.value = false
    }
  }
}

watch(selectedDuration, () => {
  refreshData()
}, { flush: 'sync' })
watch(() => props.channelType, () => {
  const oldDuration = selectedDuration.value
  const prefs = loadPreferences()
  historyData.value = null
  if (oldDuration === prefs.duration) refreshData()
})

onMounted(() => { refreshData(); startAutoRefresh() })
onUnmounted(() => { ++refreshRequestId; stopAutoRefresh() })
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
