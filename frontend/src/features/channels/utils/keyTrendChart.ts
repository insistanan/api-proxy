// 密钥趋势图的聚合桶、失败率色带与 tooltip 生成：纯函数，不持有组件状态。
import { formatShortDateTime } from '@/shared/utils/datetime'
import { formatTokenCount } from '@/shared/utils/format'
import { resolveInputTotalTokens } from '@/shared/utils/tokens'
import type { ChartDuration } from '@/shared/composables/useChartPreference'
import type { TrendBand } from '@/shared/utils/trendChart'
import type { ChannelKeyMetricsHistoryResponse, KeyHistoryDataPoint } from '@/types'

export const AGGREGATION_INTERVALS: Record<ChartDuration, number> = {
  '1h': 60000,
  '6h': 300000,
  '24h': 900000,
  today: 300000
}

const alignToBucket = (timestamp: number, interval: number): number => Math.floor(timestamp / interval) * interval

export const trendMetrics = {
  traffic: [{ label: '', value: (point: KeyHistoryDataPoint) => point.requestCount }],
  // 输入曲线使用后端逐条归一后的输入总量：原始 inputTokens 在不同上游口径下
  // 有的含缓存、有的只是未缓存余量，混在同一桶里无法比较；旧记录缺总量时按单条明细回退。
  tokens: [
    {
      label: 'Input',
      value: (point: KeyHistoryDataPoint) => resolveInputTotalTokens(point) ?? 0
    },
    { label: 'Output', value: (point: KeyHistoryDataPoint) => point.outputTokens }
  ],
  cache: [
    { label: 'Cache Read', value: (point: KeyHistoryDataPoint) => point.cacheReadTokens },
    { label: 'Cache Write', value: (point: KeyHistoryDataPoint) => point.cacheCreationTokens }
  ]
} as const
export type ViewMode = keyof typeof trendMetrics

export interface KeyColors {
  danger: string
  jade: string
  indigo: string
  copper: string
}

const FAILURE_RATE_THRESHOLD = 0.1

function failureOpacity(failureRate: number): number {
  const minOpacity = 0.08
  const maxOpacity = 0.65
  const normalizedRate = Math.min((failureRate - FAILURE_RATE_THRESHOLD) / (1 - FAILURE_RATE_THRESHOLD), 1)
  return minOpacity + normalizedRate * (maxOpacity - minOpacity)
}

export function failureBands(
  history: ChannelKeyMetricsHistoryResponse | null,
  duration: ChartDuration,
  danger: string
): TrendBand[] {
  if (!history?.keys?.length) return []
  const interval = AGGREGATION_INTERVALS[duration]
  const timeMap = new Map<number, { totalRequests: number; totalFailures: number }>()
  history.keys.forEach(keyData => {
    keyData.dataPoints?.forEach(dp => {
      const aligned = alignToBucket(new Date(dp.timestamp).getTime(), interval)
      const existing = timeMap.get(aligned) || { totalRequests: 0, totalFailures: 0 }
      existing.totalRequests += dp.requestCount
      existing.totalFailures += dp.failureCount
      timeMap.set(aligned, existing)
    })
  })
  const rates = Array.from(timeMap.entries())
    .map(([timestamp, data]) => ({
      timestamp,
      failureRate: data.totalRequests > 0 ? data.totalFailures / data.totalRequests : 0
    }))
    .sort((a, b) => a.timestamp - b.timestamp)
  const bands: TrendBand[] = []
  rates.forEach((point, index) => {
    if (point.failureRate < FAILURE_RATE_THRESHOLD) return
    let width = interval
    if (rates.length > 1) {
      if (index > 0) width = point.timestamp - rates[index - 1].timestamp
      else if (index < rates.length - 1) width = rates[index + 1].timestamp - point.timestamp
    }
    width = Math.min(width, interval * 2)
    bands.push({
      x: point.timestamp - width / 2,
      x2: point.timestamp + width / 2,
      fillColor: danger,
      opacity: failureOpacity(point.failureRate)
    })
  })
  return bands
}

export function formatChartValue(value: number, mode: ViewMode, tooltip = false): string {
  switch (mode) {
    case 'traffic':
      return `${Math.round(value)}${tooltip ? ' 请求' : ''}`
    case 'tokens':
    case 'cache':
      return formatTokenCount(Math.abs(value))
    default:
      return value.toString()
  }
}

const escapeHtml = (str: string): string =>
  str.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;').replace(/'/g, '&#39;')

interface KeyBucketStats {
  success: number
  failure: number
  total: number
  tokens: [number, number]
  cache: [number, number]
  keyMask: string
  color: string
  model: string
  cacheHitRate: number | undefined
}

function keyStatsAt(
  history: ChannelKeyMetricsHistoryResponse,
  timestamp: number,
  duration: ChartDuration,
  seriesColors: string[]
): KeyBucketStats[] {
  const interval = AGGREGATION_INTERVALS[duration]
  const bucket = alignToBucket(timestamp, interval)
  return history.keys.flatMap((key, index) => {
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
        color: seriesColors[index % seriesColors.length],
        model: escapeHtml(
          [...new Set(points.flatMap(point => point.model?.split(', ') ?? []))].filter(Boolean).join(', ')
        ),
        cacheHitRate: stats.tokens[0] > 0 ? (stats.cache[0] / stats.tokens[0]) * 100 : undefined
      }
    ]
  })
}

export function trafficTooltip(
  history: ChannelKeyMetricsHistoryResponse,
  timestamp: number,
  duration: ChartDuration,
  seriesColors: string[],
  danger: string
): string {
  const keyStats = keyStatsAt(history, timestamp, duration, seriesColors).filter(stat => stat.total > 0)
  if (keyStats.length === 0) return ''
  const grandTotal = keyStats.reduce((total, stat) => total + stat.total, 0)
  const grandFailure = keyStats.reduce((total, stat) => total + stat.failure, 0)
  const grandFailureRate = grandTotal > 0 ? ((grandFailure / grandTotal) * 100).toFixed(1) : '0'
  const hasFailure = grandFailure > 0
  let html = `<div style="padding: 10px 14px; font-size: 12px; min-width: 220px;">`
  html += `<div style="font-weight: 600; margin-bottom: 8px; color: ${hasFailure ? danger : 'inherit'}; border-bottom: 1px solid var(--border); padding-bottom: 6px;">${formatShortDateTime(timestamp)}</div>`
  keyStats.forEach(stat => {
    const failureRate = stat.total > 0 ? ((stat.failure / stat.total) * 100).toFixed(0) : '0'
    html += `<div style="display: flex; align-items: center; margin: 5px 0; gap: 6px;">`
    html += `<span style="width: 8px; height: 8px; border-radius: 50%; background: ${stat.color}; flex-shrink: 0;"></span>`
    html += `<span style="flex: 1; white-space: nowrap; overflow: hidden; text-overflow: ellipsis;">${stat.keyMask}${stat.model ? ` <span style="font-size: 10px; color: var(--muted-foreground);">(${stat.model})</span>` : ''}</span>`
    html += `<span style="font-weight: 600;">${stat.total}</span>`
    if (stat.failure > 0) {
      html += `<span style="color: ${danger}; font-size: 11px; margin-left: 4px;">${stat.failure}失(${failureRate}%)</span>`
    }
    html += `</div>`
  })
  if (keyStats.length > 1) {
    html += `<div style="border-top: 1px solid var(--border); margin-top: 8px; padding-top: 6px; font-weight: 600; display: flex; justify-content: space-between;">`
    html += `<span>合计: ${grandTotal} 请求</span>`
    if (hasFailure) html += `<span style="color: ${danger};">${grandFailure} 失败 (${grandFailureRate}%)</span>`
    html += `</div>`
  }
  html += `</div>`
  return html
}

export function dualTooltip(
  history: ChannelKeyMetricsHistoryResponse,
  timestamp: number,
  duration: ChartDuration,
  mode: Exclude<ViewMode, 'traffic'>,
  seriesColors: string[],
  colors: KeyColors
): string {
  const [first, second] = mode === 'tokens' ? trendMetrics.tokens : trendMetrics.cache
  const keyStats = keyStatsAt(history, timestamp, duration, seriesColors)
    .map(stat => {
      const [val1, val2] = mode === 'tokens' ? stat.tokens : stat.cache
      return { ...stat, val1, val2, cacheHitRate: mode === 'cache' ? stat.cacheHitRate : undefined }
    })
    .filter(stat => stat.val1 > 0 || stat.val2 > 0)
  if (keyStats.length === 0) return ''
  let html = `<div style="padding: 10px 14px; font-size: 12px; min-width: 240px;">`
  html += `<div style="font-weight: 600; margin-bottom: 8px; border-bottom: 1px solid var(--border); padding-bottom: 6px;">${formatShortDateTime(timestamp)}</div>`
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
      const hitColor = stat.cacheHitRate >= 50 ? colors.jade : stat.cacheHitRate >= 20 ? colors.indigo : colors.copper
      html += `<div style="padding-left: 14px; font-size: 11px; color: ${hitColor}; margin-top: 2px;">缓存命中率: <b>${stat.cacheHitRate.toFixed(1)}%</b></div>`
    }
    html += `</div>`
  })
  html += `</div>`
  return html
}
