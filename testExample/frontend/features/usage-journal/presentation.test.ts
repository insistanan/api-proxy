import { describe, expect, it } from 'vitest'
import type { JournalDetail, JournalUsage } from '@/types/usage-journal'
import { allTokens, cacheHitShare, inputTotal, reportRows, ticketVersion } from '@/features/usage-journal/presentation'

const usage = (overrides: Partial<JournalUsage> = {}): JournalUsage => ({
  input: 0,
  inputTotal: 0,
  output: 0,
  cacheCreation: 0,
  cacheRead: 0,
  attempts: 0,
  ...overrides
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
      date: '2026-12-05',
      tokens: 116383,
      coverage: 'complete' as const,
      upstream: usage({
        input: 115883,
        inputTotal: 115883,
        cacheRead: 93693,
        cacheCreation: 3443,
        output: 500,
        attempts: 1
      }),
      estimated: usage(),
      missingAttempts: 0,
      models: [],
      peakHour: null,
      updatedAt: null,
      timeZone: 'Asia/Shanghai',
      revision: 1,
      lateUpdate: false
    } satisfies JournalDetail
    const rows = Object.fromEntries(reportRows(detail))
    expect(rows['输入合计']).toBe('115,883')
    expect(rows['未缓存输入']).toBe('18,747')
    expect(rows['缓存读取']).toBe('93,693')
  })

  it('票据时分固定使用北京时间，页面和导出不出现 GMT 偏移或时区标识符', () => {
    const detail: JournalDetail = {
      date: '2026-12-05',
      tokens: 100,
      coverage: 'complete',
      upstream: usage(),
      estimated: usage(),
      missingAttempts: 0,
      models: [],
      peakHour: '2026-12-04T17:00:00Z',
      updatedAt: null,
      timeZone: 'America/New_York',
      revision: 2,
      lateUpdate: true
    }
    expect(Object.fromEntries(reportRows(detail))['最活跃时段']).toBe('01:00 起的一小时')
    expect(ticketVersion(detail)).toBe('第 2 版 · 已补记迟到用量')
  })
})
