import { describe, expect, it } from 'vitest'
import { isPendingActionAvailable } from '@/features/observability/utils/pendingAction'

describe('命令审批有效期', () => {
  const item = { id: 7, expiresAt: '2026-12-12T08:00:00Z' }
  const expiry = Date.parse(item.expiresAt)
  it.each([
    [expiry - 1, null, true],
    [expiry, null, false],
    [expiry + 1, null, false],
    [expiry - 1, 7, false]
  ] as const)('时间 %d、待核对编号 %s 时可处理状态为 %s', (time, verifyingId, expected) => {
    expect(isPendingActionAvailable(item, time, verifyingId)).toBe(expected)
  })
  it('缺失有效时间时不能处理', () => {
    expect(isPendingActionAvailable({ ...item, expiresAt: '' }, expiry, null)).toBe(false)
  })
})
