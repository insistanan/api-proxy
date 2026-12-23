import type { useChartColors } from '@/shared/theme'

export interface TrendSeries {
  name: string
  data: { x: number | string; y: number | null }[]
}

export interface TrendBand {
  x: number
  x2: number
  fillColor: string
  opacity: number
}

export interface TrendOptions {
  theme: ReturnType<typeof useChartColors>['value']
  colors: string[]
  axisLabel: (value: number) => string
  valueLabel: (value: number) => string
  title?: string
  legend?: 'top' | 'bottom'
  legendAlign?: 'start' | 'center' | 'end'
  stacked?: boolean
  max?: number
  minTime?: number
  maxTime?: number
  interval?: number
  longRange?: boolean
  category?: boolean
  columnWidth?: number
  zoom?: boolean
  smooth?: boolean
  dual?: boolean
  bands?: TrendBand[]
  tooltip?: (time: number) => string
  empty: string
}

export interface TrendRange {
  min: number
  max: number
}

// 限制在原始时间范围内，边缘放大时保持窗口宽度。
export function zoomRange(full: TrendRange, current: TrendRange, factor: number): TrendRange {
  const width = Math.min(full.max - full.min, Math.max(1, (current.max - current.min) * factor))
  const min = Math.max(full.min, Math.min(full.max - width, (current.max + current.min - width) / 2))
  return { min, max: min + width }
}

// 时间戳在数值轴上只有一个取值时，用实际桶宽留白，避免自动按 Unix 时间戳的百分比扩展。
export function singleTimeRange(series: TrendSeries[], interval: number): TrendRange | undefined {
  let time: number | undefined
  for (const line of series) {
    for (const { x } of line.data) {
      if (typeof x !== 'number' || (time !== undefined && time !== x)) return
      time = x
    }
  }
  if (time !== undefined) return { min: time - interval, max: time + interval }
}
