import { describe, expect, it } from 'vitest'
import type { JournalDetail, JournalUsage } from '@/types/usage-journal'
import { allTokens, cacheHitShare, inputTotal, reportRows } from '@/features/usage-journal/presentation'

const usage = (overrides: Partial<JournalUsage> = {}): JournalUsage => ({
  input: 0, inputTotal: 0, output: 0, cacheCreation: 0, cacheRead: 0, attempts: 0, ...overrides
})

describe('usage-journal presentation', () => {
  it('输入合计直接采用后端归一后的 inputTotal，不再自行相加', () => {
    // 总量式上游：input 已含缓存，自行相加会把读取与创建重复计入。
    expect(inputTotal(usage({ input: 115883, inputTotal: 115883, cacheRead: 93693, cacheCreation: 3443 }))).toBe(115883)
    expect(allTokens(usage({ inputTotal: 115883, output: 500 }))).toBe(116383)
  })

  it('缓存命中率以归一总量为分母', () => {
    expect(cacheHitShare(usage({ inputTotal: 191580, cacheRead: 166931 }))).toBe('87.1%')
    expect(cacheHitShare(usage())).toBe('—')
  })

  it('票据的未缓存输入由归一总量反推', () => {
    const detail = {
      date: '2026-12-05', tokens: 116383, coverage: 'complete' as const,
      upstream: usage({ input: 115883, inputTotal: 115883, cacheRead: 93693, cacheCreation: 3443, output: 500, attempts: 1 }),
      estimated: usage(), missingAttempts: 0, models: [], peakHour: null, updatedAt: null,
      timeZone: 'Asia/Shanghai', revision: 1, lateUpdate: false
    } satisfies JournalDetail
    const rows = Object.fromEntries(reportRows(detail, 'Asia/Shanghai'))
    expect(rows['输入合计']).toBe('115,883')
    expect(rows['未缓存输入']).toBe('18,747')
    expect(rows['缓存读取']).toBe('93,693')
  })
})
