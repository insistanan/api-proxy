export type TreeKind = 'usage' | 'focus' | 'rest'
export type TreeCondition = 'healthy' | 'damaged' | 'destroyed'

export interface ForestTree {
  id: number
  kind: TreeKind
  style: number
  name: string
  x: number
  y: number
  variant: number
  planted: number
  assetVersion: number
  accessory: string
  condition: TreeCondition
  conditionRevision: number
}

export interface ForestPoint {
  x: number
  y: number
}
export interface ForestExclusion {
  kind: 'circle' | 'capsule'
  a: ForestPoint
  b: ForestPoint
  radius: number
}
export interface ForestTerrain {
  clearingRadius: number
  trail: ForestPoint[]
  stream: ForestPoint[]
  streamWidth: number
  pond: ForestPoint
  pondRx: number
  pondRy: number
  streamVisible: boolean
  pondVisible: boolean
  landmarks: Array<ForestPoint & { id: string }>
}
export interface ForestCompanion {
  id: string
  type: string
  treeId: number
  round: number
  at: number
}
export interface ForestScene {
  revision: number
  bounds: { forestRadius: number; minTreeSpacing: number; layoutTier: number; treeHeight: number }
  trees: ForestTree[]
  companions: ForestCompanion[]
  terrain: ForestTerrain
  exclusions: ForestExclusion[]
}

export interface ForestEvent {
  sequence: number
  id: string
  treeId: number
  at: number
  title: string
  story: string
  effects: ForestEventEffects
  affected?: Array<{ treeId: number; before: TreeCondition; after: TreeCondition }>
}

export interface ForestResources {
  wood: number
  seeds: number
  dew: number
}
export interface ForestEventEffects extends ForestResources {
  points: number
  damaged: number
  destroyed: number
  restored: number
  awayDays: number
  riskPercent: number
}
export interface ForestEcology {
  damaged: number
  destroyed: number
  repairCost: ForestResources
  replantCost: ForestResources
}
export interface ForestShopItem {
  id: string
  name: string
  description: string
  category: 'landscape' | 'species' | 'accessory'
  rarity: string
  price: number
  level: number
  owned: boolean
  cost: ForestResources
  kind?: TreeKind
  style: number
}
export interface ForestAchievement {
  id: string
  name: string
  description: string
  rarity: string
  target: number
  progress: number
  points: number
  unlockedAt: number
  treeId: number
}
export interface ForestEventFeed {
  instance: string
  events: ForestEvent[]
  cursor: number
  more: boolean
}

export interface ForestDay {
  trees: ForestTree[]
  counts: Record<TreeKind, number>
  events: ForestEvent[]
}

export interface ForestAutoBreak {
  enabled: boolean
  pending: boolean
  windowStart: number
  activeMs: number
  snoozedUntil: number
  seq: number
}

export interface ForestTimer {
  auto: ForestAutoBreak
  revision: number
  mode: '' | 'focus' | 'focus-due' | 'paused' | 'rest'
  started: number
  due: number
  duration: number
  left: number
  waitStarted: number
  waitDue: number
  serverNow: number
}

export interface ForestWorld {
  revision: number
  tokens: number
  seed: number
  seedGoal: number
  focus: number
  rest: number
  level: number
  levelProgress: number
  levelGoal: number
  baseline: number
  points: number
  balance: number
  counts: Record<TreeKind, number>
  discoveries: Array<{ kind: TreeKind; style: number; firstPlanted: number }>
  latest: ForestTree | null
  timer: ForestTimer
  ornaments: ForestShopItem[]
  resources: ForestResources
  achievements: ForestAchievement[]
  milestones: ForestEvent[]
  catchingUp: boolean
  syncIssue: boolean
  ecology: ForestEcology
}
