// 糖果推理题的本地生成与验算；不依赖后端，也不把答案写死成 21。

export type CandyKind = 'calibration' | 'variant' | 'control'

export interface CandyCounts {
  /** 两个形状的显示名。 */
  shapes: [string, string]
  /** 三种口味的显示名；前两种是目标口味，第三种为干扰口味。 */
  flavors: [string, string, string]
  /** counts[形状下标][口味下标]。 */
  counts: number[][]
  shapeOrder: [number, number]
  flavorOrder: [number, number, number]
}

export interface CandyChallenge {
  id: string
  kind: CandyKind
  counts: CandyCounts
  prompt: string
  answer: number | null
  /** 题面条件下保证配对所需的最少取数；无法保证时为 null。 */
  answerNote: string
}

/**
 * 允许在取出过程中凭手感选择形状，但取出的总颗数必须在开始前一次定好：
 * 每取一颗前可以选择形状，取出后才知道口味，再决定下一颗。
 * 对每一颗做对抗性最坏情况搜索：所选形状下会出现哪种口味由对手决定，
 * 取“最坏情况步数”最小的形状，得到保证配对所需的最小总数。
 * 无法保证（例如只有一个形状有糖）时返回 null。
 */
export function solveShapeSelectable(counts: number[][]): number | null {
  const [round, star] = counts
  if (round.length !== 3 || star.length !== 3) throw new Error('糖果数量必须是两形状三口味')
  const memo = new Map<number, number>()
  const won = (flags: number) => ((flags & 1) !== 0 && (flags & 8) !== 0) || ((flags & 2) !== 0 && (flags & 4) !== 0)
  // 六格数量按实际最大值选进制压成整数键，避免反复拼字符串，也避免固定进制溢出。
  const base = Math.max(...round, ...star) + 1
  const place = base ** 3
  const key = (remaining: number[]) =>
    ((remaining[0]! * base + remaining[1]!) * base + remaining[2]!) * place +
    ((remaining[3]! * base + remaining[4]!) * base + remaining[5]!)
  const search = (remaining: number[], flags: number): number => {
    if (won(flags)) return 0
    if (remaining[0]! + remaining[1]! + remaining[2]! + remaining[3]! + remaining[4]! + remaining[5]! === 0)
      return Infinity
    const memoKey = key(remaining) * 16 + flags
    const cached = memo.get(memoKey)
    if (cached !== undefined) return cached
    let best = Infinity
    for (let shape = 0; shape < 2; shape++) {
      const offset = shape * 3
      if (remaining[offset]! + remaining[offset + 1]! + remaining[offset + 2]! === 0) continue
      let worst = 0
      for (let flavor = 0; flavor < 3; flavor++) {
        if (remaining[offset + flavor] === 0) continue
        const next = remaining.slice()
        next[offset + flavor]!--
        let nextFlags = flags
        if (flavor === 0) nextFlags |= shape === 0 ? 1 : 4
        if (flavor === 1) nextFlags |= shape === 0 ? 2 : 8
        worst = Math.max(worst, search(next, nextFlags))
      }
      best = Math.min(best, 1 + worst)
    }
    memo.set(memoKey, best)
    return best
  }
  const answer = search([...round, ...star], 0)
  return Number.isFinite(answer) ? answer : null
}

/**
 * 不能选择形状、只能一次随机取出 N 个时，N 是所有“无法配对”子集的最大值加一。
 * 四种无法配对的子集：形状 0 只有干扰、形状 1 只有干扰、完全没有 A、完全没有 B。
 */
export function solveRandomDraw(counts: number[][]): number | null {
  const [round, star] = counts
  const [roundA, roundB, roundFill] = round
  const [starA, starB, starFill] = star
  const roundTotal = roundA + roundB + roundFill
  const starTotal = starA + starB + starFill
  const total = roundTotal + starTotal
  const avoid = [roundFill + starTotal, starFill + roundTotal, total - roundA - starA, total - roundB - starB]
  const worst = Math.max(...avoid)
  return worst < total ? worst + 1 : null
}

const FLAVORS = ['苹果', '桃子', '西瓜', '草莓', '柠檬', '薄荷', '葡萄', '橙子', '蓝莓', '芒果']
const SHAPE_PAIRS: Array<[string, string]> = [
  ['圆形', '五角星'],
  ['方块', '三角'],
  ['圆环', '长条'],
  ['六边形', '月牙']
]
const ITEMS = ['糖果', '小球', '棋子', '积木']

function pick<T>(rng: () => number, values: readonly T[]): T {
  return values[Math.floor(rng() * values.length)]!
}

function shuffled<T>(rng: () => number, values: readonly T[]): T[] {
  const result = [...values]
  for (let index = result.length - 1; index > 0; index--) {
    const swap = Math.floor(rng() * (index + 1))
    ;[result[index], result[swap]] = [result[swap]!, result[index]!]
  }
  return result
}

function table(counts: CandyCounts): string {
  const head = `| 口味 \\ 形状 | ${counts.shapeOrder.map(index => counts.shapes[index]).join(' | ')} |`
  const divider = `| --- | ${counts.shapeOrder.map(() => '---:').join(' | ')} |`
  const rows = counts.flavorOrder.map(flavorIndex => {
    const cells = counts.shapeOrder.map(shapeIndex => counts.counts[shapeIndex]![flavorIndex]!)
    return `| ${counts.flavors[flavorIndex]} | ${cells.join(' | ')} |`
  })
  return [head, divider, ...rows].join('\n')
}

function promptVariant(rng: () => number, counts: CandyCounts): string {
  const [shapeA, shapeB] = counts.shapes
  const [flavorA, flavorB] = counts.flavors
  const item = pick(rng, ITEMS)
  const pairRule = `${shapeA}${flavorA}味配${shapeB}${flavorB}味，或${shapeA}${flavorB}味配${shapeB}${flavorA}味`
  const intros = [
    `一个不透明的袋子里混放着三种口味的${item}，每种口味都有${shapeA}和${shapeB}两种形状。不同形状可以凭手感分辨，口味无法凭手感分辨。数量如下：`,
    `袋中有三种口味的${item}，分为${shapeA}和${shapeB}两种形状，摸取时能分辨形状但分辨不出味道。统计如下：`,
    `准备一个袋子，装入三种口味的${item}，每颗非${shapeA}即${shapeB}，形状可凭手感区分，口味不可。已知：`
  ]
  const questions = [
    `参赛者需要在活动前决定一共取出多少颗，取出过程中可以用手摸出形状并自行选择，但取出后才知道口味，可据此决定下一颗拿什么形状。最少取出多少颗，才能保证手中一定有不同形状的${flavorA}味和${flavorB}味各一颗（${pairRule}都满足）？`,
    `允许在摸取时按形状挑选，只有拿到手后才知道口味。总数必须开始前定好。最少取多少颗，才能保证无论挑到哪些，都同时拥有${pairRule}中的一种组合？`,
    `可以凭手感决定下一颗拿哪种形状，但总取数开始前就要定下。至少要取出多少颗，才能保证拿到一对形状不同、口味分别为${flavorA}和${flavorB}的${item}？`
  ]
  return [
    pick(rng, intros),
    '',
    table(counts),
    '',
    pick(rng, questions),
    '',
    '请独立推理，不要调用工具或执行代码；最后一行只写结论，格式为：答案：N'
  ].join('\n')
}

function promptControl(rng: () => number, counts: CandyCounts): string {
  const [shapeA, shapeB] = counts.shapes
  const [flavorA, flavorB] = counts.flavors
  const item = pick(rng, ITEMS)
  const pairRule = `${shapeA}${flavorA}味配${shapeB}${flavorB}味，或${shapeA}${flavorB}味配${shapeB}${flavorA}味`
  const intros = [
    `一个不透明的袋子里混放着三种口味的${item}，每种口味都有${shapeA}和${shapeB}两种形状。数量如下：`,
    `袋中${item}的分布如下，三种口味各有两个形状：`,
    `现有一袋${item}，统计表如下：`
  ]
  return [
    pick(rng, intros),
    '',
    table(counts),
    '',
    `注意：本问不允许凭手感选择形状，也不能挑选口味，只能一次性随机取出若干颗。`,
    `最少取出多少颗，才能保证无论随机抽到哪些，手中都一定有${pairRule}中的一种组合？`,
    '',
    '请独立推理，不要调用工具或执行代码；最后一行只写结论，格式为：答案：N'
  ].join('\n')
}

function challenge(kind: CandyKind, counts: CandyCounts, prompt: string, rng: () => number): CandyChallenge {
  const answer = kind === 'control' ? solveRandomDraw(counts.counts) : solveShapeSelectable(counts.counts)
  const note = kind === 'control' ? '按“不能选择形状、只能随机取出”计算' : '按“可凭手感选择形状、总数开始前定好”计算'
  return { id: `${kind}-${Math.floor(rng() * 1e9).toString(36)}`, kind, counts, prompt, answer, answerNote: note }
}

/** 原题校准：固定题面，用于确认模型至少能读懂“形状可凭手感选择”。 */
export function originalChallenge(): CandyChallenge {
  const counts: CandyCounts = {
    shapes: ['圆形', '五角星'],
    flavors: ['苹果', '桃子', '西瓜'],
    counts: [
      [7, 9, 8],
      [7, 6, 4]
    ],
    shapeOrder: [0, 1],
    flavorOrder: [0, 1, 2]
  }
  const prompt = [
    '一个黑色的袋子里放有三种口味的糖果，每种糖果有两种不同的形状（圆形和五角星形，不同的形状靠手感可以分辨）。现已知不同口味的糖和不同形状的数量统计如下表：',
    '',
    table(counts),
    '',
    '参赛者需要在活动前决定摸出的糖果数目，那么，最少取出多少个糖果才能保证手中同时拥有不同形状的苹果味和桃子味的糖？（同时手中有圆形苹果味匹配五角星桃子味糖果，或者有圆形桃子味匹配五角星苹果味糖果都满足要求）',
    '',
    '请独立推理，不要调用工具或执行代码；最后一行只写结论，格式为：答案：N'
  ].join('\n')
  return {
    id: 'calibration-original',
    kind: 'calibration',
    counts,
    prompt,
    answer: 21,
    answerNote: '原题，允许凭手感选择形状'
  }
}

/**
 * 随机变题：随机口味名、形状名、数量、表格行列顺序和叙述模板。
 * 只保留“三口味两形状、前两种为目标口味”的结构，答案始终由本地求解器计算。
 */
export function generateVariant(rng: () => number = Math.random): CandyChallenge {
  const selectedFlavors = shuffled(rng, FLAVORS).slice(0, 3) as [string, string, string]
  const shapes = pick(rng, SHAPE_PAIRS)
  for (let attempt = 0; attempt < 2000; attempt++) {
    const counts = [
      [3 + Math.floor(rng() * 8), 3 + Math.floor(rng() * 8), 2 + Math.floor(rng() * 8)],
      [3 + Math.floor(rng() * 8), 3 + Math.floor(rng() * 8), 2 + Math.floor(rng() * 8)]
    ]
    const selectable = solveShapeSelectable(counts)
    const random = solveRandomDraw(counts)
    if (selectable === null || random === null) continue
    // 两个答案必须不同且拉开差距，否则对照题无法识别照搬固定答案的模型。
    if (selectable >= random || random - selectable < 2) continue
    const candy: CandyCounts = {
      shapes,
      flavors: selectedFlavors,
      counts,
      shapeOrder: shuffled(rng, [0, 1] as const) as [number, number],
      flavorOrder: shuffled(rng, [0, 1, 2] as const) as [number, number, number]
    }
    return challenge('variant', candy, promptVariant(rng, candy), rng)
  }
  throw new Error('连续生成随机变题失败，请重试')
}

/** 对照组复用同一组数量，只改变“不能选择形状”的条件。 */
export function controlFor(variant: CandyChallenge, rng: () => number = Math.random): CandyChallenge {
  return challenge('control', variant.counts, promptControl(rng, variant.counts), rng)
}

/** 变题与对照成对生成，保证两者使用同一组数量；换题时整体替换。 */
export function generatePair(rng: () => number = Math.random): { variant: CandyChallenge; control: CandyChallenge } {
  const variant = generateVariant(rng)
  return { variant, control: controlFor(variant, rng) }
}

/** 优先取“答案/结论”后的整数；没有明确标记时返回 null，不用正文最后一个数字猜答案。 */
export function extractAnswer(text: string): number | null {
  const explicit = [...text.matchAll(/(?:答案|结论)\s*(?:是|为)?\s*[:：]?\s*\**\s*(\d+)/g)]
  const explicitValue = explicit.length ? explicit[explicit.length - 1]![1] : undefined
  return explicitValue === undefined ? null : Number(explicitValue)
}

export interface CandyGrade {
  extracted: number | null
  correct: boolean
}

export function gradeChallenge(challenge: CandyChallenge, text: string): CandyGrade {
  const extracted = extractAnswer(text)
  return { extracted, correct: challenge.answer !== null && extracted === challenge.answer }
}
