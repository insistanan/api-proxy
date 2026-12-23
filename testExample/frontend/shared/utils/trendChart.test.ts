import { expect, it } from 'vitest'
import { singleTimeRange, zoomRange } from '@/shared/utils/trendChart'

it('放大保留中心，缩小到边缘时保留窗口宽度', () => {
  const full = { min: 100, max: 200 }
  expect(zoomRange(full, full, 0.5)).toEqual({ min: 125, max: 175 })
  expect(zoomRange(full, { min: 170, max: 200 }, 2)).toEqual({ min: 140, max: 200 })
  expect(zoomRange(full, { min: 100, max: 165 }, 2)).toEqual(full)
})

it('同一时间下的多条曲线按分桶时长展示，多个时间点沿用数据范围', () => {
  const time = Date.UTC(2026, 0, 1)
  const series = [
    { name: '输入', data: [{ x: time, y: 23 }] },
    { name: '输出', data: [{ x: time, y: 3 }] }
  ]
  expect(singleTimeRange(series, 300000)).toEqual({ min: time - 300000, max: time + 300000 })
  series[1].data[0].x += 60000
  expect(singleTimeRange(series, 300000)).toBeUndefined()
})
