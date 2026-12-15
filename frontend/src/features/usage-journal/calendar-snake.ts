export interface SnakeCell {
  column: number
  row: number
  index: number
}

// 一次搜索规划到食物的整段路径，再模拟进食后的身体和逃生路线。
// 安全路段可直接复用，避免每走一格都为四个方向遍历整个年历。
function foodRoute(body: number[], consumed: number, foods: Set<number>, adjacent: number[][]): number[] {
  const head = body[body.length - 1]
  const blocked = new Set(body.slice(0, -1))
  const parents = new Int16Array(adjacent.length).fill(-1)
  parents[head] = head
  const open = [head]
  for (let i = 0; i < open.length; i++) {
    const cell = open[i]
    if (foods.has(cell)) {
      const path: number[] = []
      for (let cursor = cell; cursor !== head; cursor = parents[cursor]) path.push(cursor)
      path.reverse()
      const future = [...body]
      for (const step of path) {
        future.push(step)
        const length = Math.min(10, 3 + consumed + Number(step === cell))
        while (future.length > length) future.shift()
      }
      const occupied = new Set(future.slice(1, -1))
      const reachable = new Set([cell])
      const escape = [cell]
      for (let j = 0; j < escape.length && !reachable.has(future[0]); j++) {
        for (const next of adjacent[escape[j]]) {
          if (occupied.has(next) || reachable.has(next)) continue
          reachable.add(next)
          escape.push(next)
        }
      }
      if (reachable.has(future[0])) return path
      // 不穿过未接受的食物继续搜索，否则后面的增长模拟会低估蛇身。
      continue
    }
    for (const next of adjacent[cell]) {
      if (blocked.has(next) || parents[next] >= 0) continue
      parents[next] = cell
      open.push(next)
    }
  }
  return []
}

/** 只在开始或活跃日期变化时规划；寻找用量前先检查移动后能否绕回尾部，避免困住自己。 */
export function planCalendarSnake(
  count: number,
  offset: number,
  foodIndices: number[],
  random = Math.random
): SnakeCell[] {
  if (!foodIndices.length || count < 1) return []
  const columns = Math.ceil((count + offset) / 7)
  const size = columns * 7
  const foods = new Set(foodIndices.map(index => index + offset))
  const directions = [
    [0, 1],
    [1, 0],
    [0, -1],
    [-1, 0]
  ]
  const turn = Math.floor(random() * 4)
  const adjacent = Array.from({ length: size }, (_, cell) => {
    const column = Math.floor(cell / 7),
      row = cell % 7
    return directions.flatMap((_, i) => {
      const [dx, dy] = directions[(i + turn) % 4]
      const x = column + dx,
        y = row + dy
      return x >= 0 && x < columns && y >= 0 && y < 7 ? [x * 7 + y] : []
    })
  })
  const start = foodIndices[Math.floor(random() * foodIndices.length)] + offset
  const route = [start]
  let body = [start]
  let consumed = foods.delete(start) ? 1 : 0
  const visits = new Map<number, number>()
  let planned: number[] = []
  // 限制最坏情况下的主线程工作量，不允许规划器无限循环。
  for (let moves = 0; foods.size && moves < size * 8; moves++) {
    if (!planned.length) planned = foodRoute(body, consumed, foods, adjacent)
    if (planned.length) {
      const next = planned.shift()!
      route.push(next)
      body.push(next)
      if (foods.delete(next)) {
        consumed++
        visits.clear()
      }
      while (body.length > Math.min(10, 3 + consumed)) body.shift()
      continue
    }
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
      nextBody.slice(1, -1).forEach(cell => {
        blocked[cell] = 1
      })
      const distances = new Int16Array(size).fill(-1)
      distances[candidate] = 0
      const open = [candidate]
      let distance = growing ? 0 : Infinity
      for (let i = 0; i < open.length; i++) {
        const cell = open[i],
          depth = distances[cell]
        if (foods.has(cell)) distance = Math.min(distance, depth)
        for (const next of adjacent[cell]) {
          if (blocked[next] || distances[next] >= 0) continue
          distances[next] = depth + 1
          open.push(next)
        }
      }
      const safe = distances[nextBody[0]] >= 0
      const score =
        Number(safe) * size * size -
        (Number.isFinite(distance) ? distance : size) * size -
        (visits.get(candidate) || 0) * 4 +
        open.length / size
      if (score > best) {
        best = score
        chosen = candidate
        chosenBody = nextBody
      }
    }
    if (chosen === undefined) break
    route.push(chosen)
    visits.set(chosen, (visits.get(chosen) || 0) + 1)
    if (foods.delete(chosen)) {
      consumed++
      visits.clear()
    }
    body = chosenBody
  }
  return route.map(cell => ({ column: Math.floor(cell / 7), row: cell % 7, index: cell - offset }))
}
