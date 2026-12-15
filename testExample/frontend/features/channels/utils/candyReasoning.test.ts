import { describe, expect, it } from 'vitest'
import {
  controlFor,
  extractAnswer,
  generatePair,
  generateVariant,
  gradeChallenge,
  originalChallenge,
  solveRandomDraw,
  solveShapeSelectable,
  type CandyCounts
} from '@/features/channels/utils/candyReasoning'

const original: CandyCounts = {
  shapes: ['圆形', '五角星'],
  flavors: ['苹果', '桃子', '西瓜'],
  counts: [
    [7, 9, 8],
    [7, 6, 4]
  ],
  shapeOrder: [0, 1],
  flavorOrder: [0, 1, 2]
}

// 固定种子，保证随机变题测试可复现；LCG 与生产用的 Math.random 接口一致。
function seeded(seed: number) {
  return () => {
    seed = (seed * 1664525 + 1013904223) % 4294967296
    return seed / 4294967296
  }
}

describe('糖果推理题求解器', () => {
  it('允许按形状挑选时，原题答案为 21', () => {
    expect(solveShapeSelectable(original.counts)).toBe(21)
  })

  it('不能按形状挑选时，原题答案为 29', () => {
    expect(solveRandomDraw(original.counts)).toBe(29)
  })

  it('所有数量集中在一个形状时无法组成异形配对', () => {
    expect(
      solveShapeSelectable([
        [0, 0, 0],
        [3, 4, 5]
      ])
    ).toBeNull()
    expect(
      solveRandomDraw([
        [0, 0, 0],
        [3, 4, 5]
      ])
    ).toBeNull()
  })

  it('小规模枚举与公式一致', () => {
    // 独立实现的对抗性枚举：每步自选形状，对手决定该形状下出现哪种口味，
    // 与求解器的记忆化动态规划交叉校验。
    const bruteSelectable = (counts: number[][]) => {
      const start = [...(counts[0] as number[]), ...(counts[1] as number[])]
      const seen = new Map<string, number>()
      const won = (flags: number) =>
        ((flags & 1) !== 0 && (flags & 8) !== 0) || ((flags & 2) !== 0 && (flags & 4) !== 0)
      const walk = (remaining: number[], flags: number): number => {
        if (won(flags)) return 0
        if (remaining.every(value => value === 0)) return Infinity
        const key = `${remaining.join(',')}|${flags}`
        const cached = seen.get(key)
        if (cached !== undefined) return cached
        let best = Infinity
        for (let shape = 0; shape < 2; shape++) {
          const base = shape * 3
          if (remaining[base]! + remaining[base + 1]! + remaining[base + 2]! === 0) continue
          let worst = 0
          for (let flavor = 0; flavor < 3; flavor++) {
            if (remaining[base + flavor] === 0) continue
            const next = remaining.slice()
            next[base + flavor]!--
            const nextFlags =
              flavor === 0 ? flags | (shape === 0 ? 1 : 4) : flavor === 1 ? flags | (shape === 0 ? 2 : 8) : flags
            worst = Math.max(worst, walk(next, nextFlags))
          }
          best = Math.min(best, 1 + worst)
        }
        seen.set(key, best)
        return best
      }
      const result = walk(start, 0)
      return Number.isFinite(result) ? result : null
    }
    for (let seed = 1; seed <= 25; seed++) {
      const rng = seeded(seed)
      const counts = [
        [1 + Math.floor(rng() * 3), 1 + Math.floor(rng() * 3), Math.floor(rng() * 2)],
        [1 + Math.floor(rng() * 3), 1 + Math.floor(rng() * 3), Math.floor(rng() * 2)]
      ]
      expect(solveShapeSelectable(counts)).toBe(bruteSelectable(counts))
    }
  })
})

describe('随机变题与对照题', () => {
  it('变题的答案、题面和对照答案互相区分', () => {
    for (let seed = 1; seed <= 25; seed++) {
      const variant = generateVariant(seeded(seed))
      expect(variant.kind).toBe('variant')
      expect(variant.answer).toBe(solveShapeSelectable(variant.counts.counts))
      expect(variant.prompt).toContain('答案：N')
      const control = controlFor(variant, seeded(seed + 1000))
      expect(control.answer).toBe(solveRandomDraw(variant.counts.counts))
      expect(control.answer).not.toBe(variant.answer)
      expect(control.prompt).toContain('不允许凭手感选择形状')
      expect(control.counts).toEqual(variant.counts)
    }
  })

  it('变题不泄露参考答案', () => {
    for (let seed = 1; seed <= 25; seed++) {
      const variant = generateVariant(seeded(seed))
      expect(variant.prompt).not.toContain(`答案：${variant.answer}`)
    }
  })

  it('成对生成时，变题与对照共用同一组数据', () => {
    for (let seed = 1; seed <= 25; seed++) {
      const pair = generatePair(seeded(seed))
      expect(pair.control.counts).toEqual(pair.variant.counts)
      expect(pair.control.answer).toBe(solveRandomDraw(pair.variant.counts.counts))
      expect(pair.variant.answer).toBe(solveShapeSelectable(pair.variant.counts.counts))
      expect(pair.control.answer).not.toBe(pair.variant.answer)
      // 两个题面必须使用同一张数量表，否则“同数据”不成立。
      const rows = pair.variant.prompt.split('\n').filter(line => line.startsWith('|'))
      for (const row of rows) expect(pair.control.prompt).toContain(row)
    }
  })

  it('变题要求总数在活动前定好，但允许摸取时选择形状，避免被理解成固定配比', () => {
    for (let seed = 1; seed <= 25; seed++) {
      const variant = generateVariant(seeded(seed))
      expect(variant.prompt).toMatch(/活动前|开始前|总取数|总数|一共取出/)
      expect(variant.prompt).toMatch(/凭手感|按形状|选择形状|自行选择/)
      expect(variant.prompt).not.toMatch(/各取多少颗|各取几颗|不得根据已见口味调整/)
    }
  })
})

describe('答案提取与评分', () => {
  it('优先取“答案/结论”后的整数', () => {
    expect(extractAnswer('先算 9+12。\n答案：21')).toBe(21)
    expect(extractAnswer('结论: **21**')).toBe(21)
    expect(extractAnswer('答案：21，理由中还有 29 和 28')).toBe(21)
    expect(extractAnswer('答案：29（对照题的结论）')).toBe(29)
  })

  it('没有显式答案标记时不猜最后一个整数', () => {
    expect(extractAnswer('最多 1,000 颗，最终需要 21')).toBeNull()
    expect(extractAnswer('答案 21')).toBe(21)
    expect(extractAnswer('结论为 21')).toBe(21)
    expect(extractAnswer('没有数字')).toBeNull()
  })

  it('按题面独立评分，不把固定 21 当成所有题的答案', () => {
    const variant = generateVariant(seeded(7))
    const control = controlFor(variant, seeded(8))
    expect(gradeChallenge(variant, `答案：${variant.answer}`).correct).toBe(true)
    expect(gradeChallenge(variant, `答案：${control.answer}`).correct).toBe(false)
    expect(gradeChallenge(control, `答案：${control.answer}`).correct).toBe(true)
    expect(gradeChallenge(originalChallenge(), '答案：21').correct).toBe(true)
    expect(gradeChallenge(originalChallenge(), '答案：29').correct).toBe(false)
  })
})
