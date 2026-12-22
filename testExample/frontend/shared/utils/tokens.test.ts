import { describe, expect, it } from 'vitest'
import { cacheHitRate, resolveInputTotalTokens } from '@/shared/utils/tokens'

describe('cacheHitRate', () => {
  it('总量式上报：input 已含缓存读取，分母取 input', () => {
    // quick-opus55 实测：115883 = 18747 未缓存 + 93693 读 + 3443 写。
    expect(cacheHitRate(115883, 93693, 3443)).toBeCloseTo(80.85, 2)
    // deepseek-flash 实测：input=121826、read=120960。
    expect(cacheHitRate(121826, 120960, 0)).toBeCloseTo(99.29, 2)
  })

  it('未缓存式上报：input 只是余量，分母加上缓存量', () => {
    expect(cacheHitRate(2459, 73238, 0)).toBeCloseTo(96.75, 2)
    expect(cacheHitRate(0, 16248, 14246)).toBeCloseTo(53.28, 2)
  })

  it('缓存创建未计入 input 时用读+写兜底', () => {
    expect(cacheHitRate(1000, 500, 1500)).toBe(25)
  })

  it('无数据返回 undefined，命中率不超过 100', () => {
    expect(cacheHitRate(undefined, undefined, undefined)).toBeUndefined()
    expect(cacheHitRate(0, 0, 0)).toBeUndefined()
    expect(cacheHitRate(10, 500, 0)).toBeCloseTo(98.04, 2)
  })

  it('优先使用后端归一后的输入总量作分母', () => {
    // 转换型上游下发的 input 只是未缓存余量，后端总量更准。
    expect(cacheHitRate(400, 600, 0, 1000)).toBe(60)
    // inputTotal=0 表示无输入，不能再回落到按原始字段估算。
    expect(cacheHitRate(10, 500, 0, 0)).toBeUndefined()
  })
})

describe('resolveInputTotalTokens', () => {
  it('优先返回归一后的输入总量（兼容 inputTotalTokens 与 totalInputTokens），显式 0 不回退', () => {
    expect(resolveInputTotalTokens({ inputTotalTokens: 1200, inputTokens: 100, cacheReadTokens: 500 })).toBe(1200)
    expect(resolveInputTotalTokens({ totalInputTokens: 900, inputTokens: 100, cacheReadTokens: 500 })).toBe(900)
    expect(resolveInputTotalTokens({ inputTotalTokens: 0, inputTokens: 100, cacheReadTokens: 500 })).toBe(0)
  })

  it('缺少归一总量时按缓存明细估算，三项皆缺返回 undefined', () => {
    expect(resolveInputTotalTokens({ inputTokens: 400, cacheReadTokens: 600 })).toBe(1000)
    expect(resolveInputTotalTokens({})).toBeUndefined()
  })
})
