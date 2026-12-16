import { describe, expect, it } from 'vitest'
import { responseModelNotice } from '@/features/observability/utils/responseModel'

describe('上游模型声明', () => {
  it.each([
    [undefined, undefined, ''],
    [undefined, 'example', ''],
    ['example', undefined, ''],
    [' Example ', 'example', ''],
    ['example-latest', 'example-2026-01-01', '疑似版本差异'],
    ['example', 'example-20260101', '疑似版本差异'],
    ['example', 'vendor/example', '模型不一致'],
    ['example', 'example-mini', '模型不一致']
  ])('比较发送名 %s 和响应名 %s', (sentUpstreamModel, upstreamResponseModel, expected) => {
    expect(responseModelNotice({ sentUpstreamModel, upstreamResponseModel })).toBe(expected)
  })

  it('终态与发出的名称一致时仍提示流内声明冲突', () => {
    expect(
      responseModelNotice({
        sentUpstreamModel: 'example',
        upstreamResponseModel: 'example',
        upstreamResponseModelConflict: true
      })
    ).toBe('声明冲突')
  })
})
