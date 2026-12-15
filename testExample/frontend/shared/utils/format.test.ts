import { describe, expect, it } from 'vitest'
import {
  formatBytes,
  formatCompactNumber,
  formatDuration,
  formatMib,
  formatNumber,
  formatTokenCount
} from '@/shared/utils/format'

describe('formatNumber', () => {
  it('区分整数计数和保留一位小数的统计值', () => {
    expect(formatNumber(1234.56)).toBe('1,235')
    expect(formatNumber(1234.56, 1)).toBe('1,234.6')
    expect(formatNumber(undefined)).toBe('0')
    expect(formatNumber(Number.NaN)).toBe('--')
  })
})

describe('formatDuration', () => {
  it.each([
    [undefined, '--'],
    [null, '--'],
    [0, '--'],
    [-5, '--'],
    [Number.NaN, '--'],
    [999.6, '1000 ms'],
    [1000, '1 s'],
    [1234, '1.2 s'],
    [59999, '60 s'],
    [60000, '1 min'],
    [210000, '3.5 min']
  ])('%s -> %s', (input, expected) => {
    expect(formatDuration(input as number | undefined)).toBe(expected)
  })
})

describe('formatTokenCount', () => {
  it.each([
    [undefined, '0'],
    [Number.POSITIVE_INFINITY, '--'],
    [0, '0'],
    [999, '999'],
    [1000, '1k'],
    [10000, '1万'],
    [32000, '3.2万'],
    [35000000, '3500万'],
    [100000000, '1亿'],
    [135000000, '1.35亿'],
    [-8500, '-8.5k']
  ])('%s -> %s', (input, expected) => {
    expect(formatTokenCount(input as number | undefined)).toBe(expected)
  })
})

describe('formatBytes', () => {
  it.each([
    [undefined, '--'],
    [-1, '--'],
    [Number.NaN, '--'],
    [0, '0 B'],
    [1024, '1.0 KB'],
    [1536, '1.5 KB'],
    [1048576, '1.0 MB'],
    [1572864, '1.5 MB']
  ])('%s -> %s', (input, expected) => {
    expect(formatBytes(input as number | undefined)).toBe(expected)
  })
})

describe('formatMib', () => {
  it.each([
    [undefined, '--'],
    [-1, '--'],
    [0, '0.0 MiB'],
    [524288, '0.5 MiB']
  ])('%s -> %s', (input, expected) => {
    expect(formatMib(input as number | undefined)).toBe(expected)
  })
})

describe('formatCompactNumber', () => {
  it.each([
    [undefined, '0'],
    [Number.POSITIVE_INFINITY, '0'],
    [999, '999'],
    [12000, '1.2万'],
    [100000000, '1亿'],
    [135000000, '1.4亿']
  ])('%s -> %s', (input, expected) => {
    expect(formatCompactNumber(input as number | undefined)).toBe(expected)
  })
})
