import { describe, expect, it } from 'vitest'
import { planCalendarSnake } from '@/features/usage-journal/calendar-snake'

describe('小蛇用量寻路', () => {
  it.each([0, 1, 2, 3, 4, 5, 6])('年度起始偏移 %i：吃完密集或稀疏用量，始终相邻移动且不穿身', offset => {
    for (const stride of [1, 3, 17, 89]) {
      const foods = Array.from({ length: 366 }, (_, i) => i).filter(i => i % stride === 0)
      const path = planCalendarSnake(366, offset, foods, () => 0.37)
      const eaten = new Set<number>()
      const body: number[] = []
      path.forEach((point, i) => {
        const cell = point.column * 7 + point.row
        const growing = foods.includes(point.index) && !eaten.has(point.index)
        const lengthBefore = Math.min(10, 3 + eaten.size)
        const occupied = body.length >= lengthBefore && !growing ? body.slice(1) : body
        expect(occupied).not.toContain(cell)
        if (i) {
          const before = path[i - 1]
          expect(Math.abs(point.column - before.column) + Math.abs(point.row - before.row)).toBe(1)
        }
        if (foods.includes(point.index)) eaten.add(point.index)
        body.push(cell)
        while (body.length > Math.min(10, 3 + eaten.size)) body.shift()
      })
      expect([...eaten].sort((a, b) => a - b)).toEqual(foods)
    }
  })

  it('分散且不规则的用量分布不会遗漏食物或形成局部循环', () => {
    let seed = 1927
    const random = () => {
      seed = (seed * 16807) % 2147483647
      return seed / 2147483647
    }
    for (let round = 0; round < 30; round++) {
      const foods = Array.from({ length: 365 }, (_, i) => i).filter(() => random() < 0.25)
      const path = planCalendarSnake(365, round % 7, foods, random)
      const visited = new Set(path.map(point => point.index))
      expect(foods.filter(index => !visited.has(index))).toEqual([])
    }
  })

  it('直接跨过空白周寻找用量，不扫完整列；重新播放可选不同起点', () => {
    const foods = [0, 14]
    const first = planCalendarSnake(21, 0, foods, () => 0)
    const second = planCalendarSnake(21, 0, foods, () => 0.99)
    expect(first).toHaveLength(3)
    expect(first[0].index).not.toBe(second[0].index)
  })
})
