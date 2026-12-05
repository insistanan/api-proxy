import { describe, expect, it } from 'vitest'
import {
  formatClockTime,
  formatDateTime,
  formatDateTimeOr,
  formatRelativeTime,
  formatShortDateTime
} from '@/shared/utils/datetime'

describe('formatDateTimeOr', () => {
  it.each([undefined, null, '', 0])('空值 %s 返回默认占位符', value => {
    expect(formatDateTimeOr(value)).toBe('--')
    expect(formatDateTimeOr(value, '尚未查询')).toBe('尚未查询')
  })

  it('无法解析的时间保留原值便于排查', () => {
    expect(formatDateTimeOr('invalid-date')).toBe('invalid-date')
    expect(formatDateTimeOr(Number.NaN)).toBe('NaN')
  })

  it('有效时间按默认或自定义格式输出', () => {
    const sample = new Date(2026, 10, 14, 15, 30, 5)
    expect(formatDateTimeOr(sample)).toBe(formatDateTime(sample))
    expect(formatDateTimeOr(sample.getTime())).toBe(formatDateTime(sample))
    expect(formatDateTimeOr(sample.toISOString())).toBe(formatDateTime(sample))
    expect(formatDateTimeOr(sample, '--', formatShortDateTime)).toBe(formatShortDateTime(sample))
    expect(formatDateTimeOr(sample, '--', formatClockTime)).toBe(formatClockTime(sample))
  })
})

describe('formatRelativeTime', () => {
  const now = new Date(2026, 10, 14, 15, 30, 0).getTime()

  it('一分钟内（含时钟微偏）返回刚刚', () => {
    expect(formatRelativeTime(now + 5_000, now)).toBe('刚刚')
    expect(formatRelativeTime(now, now)).toBe('刚刚')
    expect(formatRelativeTime(now - 59_999, now)).toBe('刚刚')
  })

  it('一小时内按整分钟显示', () => {
    expect(formatRelativeTime(now - 60_000, now)).toBe('1 分钟前')
    expect(formatRelativeTime(now - 3_599_999, now)).toBe('59 分钟前')
  })

  it('一天内按整小时显示', () => {
    expect(formatRelativeTime(now - 3_600_000, now)).toBe('1 小时前')
    expect(formatRelativeTime(now - 86_399_999, now)).toBe('23 小时前')
  })

  it('满一天或更早回落到完整日期时间', () => {
    const oneDayAgo = now - 86_400_000
    expect(formatRelativeTime(oneDayAgo, now)).toBe(formatDateTime(oneDayAgo))
  })
})
