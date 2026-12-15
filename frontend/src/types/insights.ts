export interface InsightsSettings {
  fallbackProtocol: '' | 'messages' | 'responses' | 'chat' | 'gemini'
  review: { autoEnabled: boolean; model: string }
  groupChat: { enabled: boolean; timedSpeech: boolean; intervalMinutes: number; dailyCallLimit: number }
}
export interface InsightsStatus {
  sessions: number
  userTurns: number
  today: { chatCalls: number; backgroundCalls: number }
  runningReviewTask: string
  runningChatRound: string
  runningBackgrounds: number
  extraction: {
    requestLogsEnabled: boolean
    localHistoryEnabled?: boolean
    running: boolean
    lastRunAt: number
    lastSuccessAt: number
    lastError: string
  }
}
export interface InsightSession {
  key: string
  apiType: string
  conversationId: string
  clientFamily: string
  title: string
  firstAt: number
  lastAt: number
  requestCount: number
  userTurns: number
  incomplete: boolean
  incompleteReason: string
  contextResets: number
  topModel: string
  models?: string[]
  memberKey: string
  endedAt: number
  hasReport: boolean
  reportStale?: boolean
}
export interface InsightTurn {
  number: number
  requestId: string
  at: number
  userText: string
  assistantText: string
  toolNames: string[]
  filtered: Array<{ rule: string; preview: string }> | null
  context?: Array<{
    role: string
    kind: string
    text: string
    name?: string
    callId?: string
    model?: string
    error?: boolean
    truncated?: boolean
  }>
  omittedEvents?: number
}
export interface SessionPage {
  sessions: InsightSession[]
  nextCursor: string
}
export interface SessionDetail {
  session: InsightSession
  turns: InsightTurn[]
}
export type InsightTaskStatus = 'pending' | 'running' | 'completed' | 'cancelled' | 'failed' | 'interrupted'
export interface ReviewTask {
  id: string
  sessionKey: string
  trigger: string
  model: string
  status: InsightTaskStatus
  done: number
  total: number
  error: string
  cancelling: boolean
  createdAt: number
  updatedAt: number
}
export interface ReviewItem {
  turn: number
  original: string
  problem: string
  improved: string
  reason: string
  category: 'goal' | 'context' | 'constraint' | 'acceptance' | 'scope' | 'contradiction' | 'repeat' | 'guess'
  severity: 'high' | 'medium' | 'low'
}
export interface ReviewReport {
  sessionKey: string
  taskId: string
  model: string
  channelName: string
  turnsCovered: number
  createdAt: number
  content: { overall: string; strengths: string[]; items: ReviewItem[] }
}
export interface InsightProfile {
  content: string
  reportCount: number
  availableReports: number
  model: string
  status: string
  error: string
  updatedAt: number
}
export interface MemberRouting {
  protocol: string
  poolId: string
  channelId: string
  model: string
}
export interface ChatMember {
  key: string
  family: string
  displayName: string
  nickname: string
  topModel: string
  persona: string
  personaLocked: boolean
  personaSummaryCount: number
  personaUpdatedAt: number
  avatarMediaId: string
  joinedAt: number
  lastSpokeAt: number
  offlineReason: string
  summaryCount: number
  latestSummaryAt: number
  routing: MemberRouting
}
export interface ChatMessage {
  id: number
  roundId: string
  kind: 'text' | 'system' | 'drawing' | 'image'
  memberKey: string
  content: string
  mediaId: string
  visibleAt: number
  createdAt: number
}
export interface InsightJob {
  id: string
  kind: string
  target: string
  status: string
  error: string
  attemptedAt: number
}
export const insightTaskLabels: Record<InsightTaskStatus, string> = {
  pending: '排队中',
  running: '分析中',
  completed: '已完成',
  cancelled: '已取消',
  failed: '失败',
  interrupted: '已中断'
}
export const reviewCategoryLabels: Record<ReviewItem['category'], string> = {
  goal: '目标不清',
  context: '缺少上下文',
  constraint: '缺少约束',
  acceptance: '缺少验收标准',
  scope: '一次塞太多',
  contradiction: '前后矛盾',
  repeat: '反复纠正',
  guess: '让模型猜'
}
