export interface SnakeCell {
  column: number
  row: number
  index: number
}

/** 只在开始或活跃日期变化时规划；寻找用量前先检查移动后能否绕回尾部，避免困住自己。 */
export function planCalendarSnake(count: number, offset: number, foodIndices: number[], random = Math.random): SnakeCell[] {
  if (!foodIndices.length || count < 1) return []
  const columns = Math.ceil((count + offset) / 7)
  const size = columns * 7
  const foods = new Set(foodIndices.map(index => index + offset))
  const directions = [[0, 1], [1, 0], [0, -1], [-1, 0]]
  const turn = Math.floor(random() * 4)
  const adjacent = Array.from({ length: size }, (_, cell) => {
    const column = Math.floor(cell / 7), row = cell % 7
    return directions.flatMap((_, i) => {
      const [dx, dy] = directions[(i + turn) % 4]
      const x = column + dx, y = row + dy
      return x >= 0 && x < columns && y >= 0 && y < 7 ? [x * 7 + y] : []
    })
  })
  const start = foodIndices[Math.floor(random() * foodIndices.length)] + offset
  const route = [start]
  let body = [start]
  let consumed = foods.delete(start) ? 1 : 0
  const visits = new Map<number, number>()
  // 限制最坏情况下的主线程工作量，不允许规划器无限循环。
  for (let moves = 0; foods.size && moves < size * 8; moves++) {
    let chosen: number | undefined
    let chosenBody: number[] = []
    let best = -Infinity
    for (const candidate of adjacent[body[body.length - 1]]) {
      const growing = foods.has(candidate)
      const nextBody = [...body, candidate]
      const length = Math.min(10, 3 + consumed + Number(growing))
      while (nextBody.length > length) nextBody.shift()
      if (nextBody.slice(0, -1).includes(candidate)) continue
      const blocked = new Uint8Array(size)
      nextBody.slice(1, -1).forEach(cell => { blocked[cell] = 1 })
      const distances = new Int16Array(size).fill(-1)
      distances[candidate] = 0
      const open = [candidate]
      let distance = growing ? 0 : Infinity
      for (let i = 0; i < open.length; i++) {
        const cell = open[i], depth = distances[cell]
        if (foods.has(cell)) distance = Math.min(distance, depth)
        for (const next of adjacent[cell]) {
          if (blocked[next] || distances[next] >= 0) continue
          distances[next] = depth + 1
          open.push(next)
        }
      }
      const safe = distances[nextBody[0]] >= 0
      const score = Number(safe) * size * size - (Number.isFinite(distance) ? distance : size) * size
        - (visits.get(candidate) || 0) * 4 + open.length / size
      if (score > best) { best = score; chosen = candidate; chosenBody = nextBody }
    }
    if (chosen === undefined) break
    route.push(chosen)
    visits.set(chosen, (visits.get(chosen) || 0) + 1)
    if (foods.delete(chosen)) { consumed++; visits.clear() }
    body = chosenBody
  }
  return route.map(cell => ({ column: Math.floor(cell / 7), row: cell % 7, index: cell - offset }))
}
