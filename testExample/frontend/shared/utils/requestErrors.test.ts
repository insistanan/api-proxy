import { describe, expect, it } from 'vitest'
import { availabilityReason, errorDescription, errorLabel, errorOptions } from '@/shared/utils/requestErrors'

describe('请求错误展示', () => {
  it('筛选保留原码，中文名称区分缺终态、截帧和网络中断', () => {
    const codes = ['stream_incomplete', 'sse_truncated', 'stream_read_failed', 'network']
    const items = errorOptions(codes)
    expect(items.map(item => item.value)).toEqual(codes)
    expect(new Set(codes.map(errorLabel)).size).toBe(codes.length)
    expect(items[0]?.title).toBe('流结束时缺少完成事件 · stream_incomplete')
    expect(errorOptions()).toContainEqual(items[0])
  })

  it.each(['vendor_new', 'constructor', '__proto__'])('原样展示未知错误 %s', code => {
    expect(errorLabel(code)).toBe(code)
    expect(errorDescription(code)).toBe(code)
    expect(availabilityReason(code)).toBe(code)
  })

  it('模型可用性兼容历史原因，未记录原因不冒充故障', () => {
    expect(availabilityReason('model_not_found')).toBe(errorLabel('model_unavailable'))
    expect(availabilityReason('rate_limited')).toBe(errorLabel('rate_limit'))
    expect(availabilityReason('credential_or_quota')).toBe('凭据或额度异常')
    expect(availabilityReason('')).toBe('尚无有效结果')
    expect(errorLabel(null)).toBe('')
    expect(errorDescription()).toBe('')
  })
})
