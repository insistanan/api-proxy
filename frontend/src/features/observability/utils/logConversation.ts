// 会话分组与增量展示只比较实际记录的请求，不把上游响应当作下一轮的输入历史。
import type { RequestLogEntry, SystemLogSummary, TrafficLog } from '@/types/logs'
import { errorLabel } from '@/shared/utils/requestErrors'
import { logStatusLabel } from '@/features/observability/utils/logFilters'

export interface LogConversationGroup {
  key: string
  latest: SystemLogSummary
  requests: SystemLogSummary[]
}

export interface LogUpstreamAttempt {
  key: string
  label: string
  request?: TrafficLog
  response?: TrafficLog
  error?: TrafficLog
  headers?: TrafficLog
  admission?: TrafficLog
}

export function logConversationKey(entry: SystemLogSummary): string {
  return entry.conversationId
    ? `${(entry.apiType || '').toLowerCase()}:${entry.conversationId}`
    : `request:${entry.requestId}`
}

export function requestInputLog(logs: TrafficLog[]): TrafficLog | undefined {
  return logs.find(log => log.phase === 'client_input') || logs.find(log => log.phase === 'client_request')
}

export function latestStreamOutput(logs: TrafficLog[], attemptId?: string): TrafficLog | undefined {
  for (let index = logs.length - 1; index >= 0; index--) {
    const entry = logs[index]
    if (entry.phase === 'stream_synth' && (!attemptId || entry.attemptId === attemptId)) return entry
  }
}

export function groupLogConversations(entries: SystemLogSummary[]): LogConversationGroup[] {
  const groups = new Map<string, LogConversationGroup>()
  for (const entry of entries) {
    const key = logConversationKey(entry)
    const group = groups.get(key) || { key, latest: entry, requests: [] }
    group.requests.push(entry)
    if (entry.unixMilli > group.latest.unixMilli) group.latest = entry
    groups.set(key, group)
  }
  return Array.from(groups.values())
    .map(group => ({
      ...group,
      requests: group.requests.sort((a, b) => (a.startedAt || a.unixMilli) - (b.startedAt || b.unixMilli))
    }))
    .sort((a, b) => b.latest.unixMilli - a.latest.unixMilli)
}

const attemptFields = new Map<string, Exclude<keyof LogUpstreamAttempt, 'key' | 'label'>>([
  ['upstream_request', 'request'],
  ['upstream_response', 'response'],
  ['upstream_error', 'error'],
  ['upstream_headers', 'headers'],
  ['upstream_admission', 'admission']
])

// 旧日志没有尝试 ID。只有一个请求、至多一个响应时才可安全归为同一次尝试。
function hasSingleLegacyAttempt(logs: TrafficLog[]): boolean {
  let requests = 0
  let responses = 0
  for (const log of logs) {
    if (!attemptFields.has(log.phase)) continue
    if (log.attemptId) return false
    if (log.phase === 'upstream_request') requests++
    if (log.phase === 'upstream_response') responses++
    if (requests > 1 || responses > 1) return false
  }
  return requests === 1
}

export function getLogAttempts(logs: TrafficLog[]): LogUpstreamAttempt[] {
  const singleLegacy = hasSingleLegacyAttempt(logs)
  const groups = new Map<string, LogUpstreamAttempt>()
  for (const entry of logs) {
    const field = attemptFields.get(entry.phase)
    if (!field) continue
    const key =
      entry.attemptId || (singleLegacy ? 'legacy-single' : `legacy-${entry.id || entry.timestamp}-${entry.phase}`)
    let group = groups.get(key)
    if (!group) {
      const label = key.startsWith('legacy-') && !singleLegacy ? '历史记录（尝试关联未知）' : `尝试 ${groups.size + 1}`
      group = { key, label }
      groups.set(key, group)
    }
    group[field] = entry
  }
  return [...groups.values()]
}

export function traceContent(logs: TrafficLog[]) {
  const attempts = getLogAttempts(logs)
  const last = attempts[attempts.length - 1]
  return {
    input: requestInputLog(logs),
    attempts,
    output: latestStreamOutput(logs, last?.request?.attemptId) || last?.response
  }
}

function stableJSON(value: unknown): string {
  return JSON.stringify(value, (_key, item: unknown) => {
    if (item && typeof item === 'object' && !Array.isArray(item))
      return Object.fromEntries(Object.entries(item).sort(([a], [b]) => a.localeCompare(b)))
    return item
  })
}

interface RequestParts {
  top: Record<string, unknown>
  topJSON: string
  topValues?: Record<string, string>
  messages: unknown[]
  messageJSON: string[]
  hashes: string[]
  field: string
  offset: number
  total: number
  topHash: string
  requestHash: string
  notice: string
}
const requestPartsCache = new WeakMap<TrafficLog, { body: string; parts?: RequestParts }>()

function parseRequestParts(body: string, phase: string): RequestParts | undefined {
  const data = JSON.parse(body) as Record<string, unknown> | null
  if (!data || typeof data !== 'object' || Array.isArray(data)) return undefined
  const field = ['messages', 'input', 'contents'].find(
    key => Array.isArray(data[key]) || (key === 'input' && typeof data[key] === 'string')
  )
  if (!field) return undefined
  const top = { ...data }
  const messages = typeof top[field] === 'string' ? [{ role: 'user', content: top[field] }] : (top[field] as unknown[])
  delete top[field]
  const meta =
    phase === 'client_input' && top._log && typeof top._log === 'object'
      ? (top._log as Record<string, unknown>)
      : undefined
  if (meta) delete top._log
  const offset =
    typeof meta?.messageOffset === 'number' && Number.isSafeInteger(meta.messageOffset) && meta.messageOffset >= 0
      ? meta.messageOffset
      : 0
  const hashes =
    Array.isArray(meta?.messageHashes) &&
    meta.messageHashes.length === messages.length &&
    meta.messageHashes.every(hash => typeof hash === 'string' && /^[a-f0-9]{64}$/.test(hash))
      ? (meta.messageHashes as string[])
      : []
  return {
    top,
    topJSON: stableJSON(top),
    messages,
    messageJSON: messages.map(stableJSON),
    hashes,
    field,
    offset,
    total: typeof meta?.originalMessages === 'number' ? meta.originalMessages : messages.length,
    topHash: typeof meta?.topHash === 'string' ? meta.topHash : '',
    requestHash: typeof meta?.requestHash === 'string' ? meta.requestHash : '',
    notice: typeof meta?.notice === 'string' ? meta.notice : ''
  }
}

function splitRequest(log?: TrafficLog): RequestParts | undefined {
  if (!log?.body || log.truncated) return undefined
  const cached = requestPartsCache.get(log)
  if (cached?.body === log.body) return cached.parts
  let parts: RequestParts | undefined
  try {
    parts = parseRequestParts(log.body, log.phase)
  } catch {
    // 解析失败时交给调用方展示原文和原因；同一份无效正文不重复解析。
  }
  requestPartsCache.set(log, { body: log.body, parts })
  return parts
}

function topFieldValues(parts: RequestParts) {
  return (parts.topValues ??= Object.fromEntries(
    Object.entries(parts.top).map(([key, value]) => [key, stableJSON(value)])
  ))
}

function formatTopChanges(prior: RequestParts | undefined, next: RequestParts, removed: string[]): string {
  let changed = next.top
  if (prior) {
    const before = topFieldValues(prior)
    const after = topFieldValues(next)
    changed = Object.fromEntries(Object.entries(next.top).filter(([key]) => before[key] !== after[key]))
  }
  return JSON.stringify(
    Object.keys(changed).length || removed.length ? changed : { 提示: '配置发生变化，已保存的摘要未包含具体差异字段' },
    null,
    2
  )
}

function compareRequestHistory(prior: RequestParts | undefined, next: RequestParts, sameTop: boolean) {
  if (!prior) return { sharedCount: next.offset, repeated: false, notice: '当前加载范围的首轮，展示已保存配置与输入' }

  const commonOffset = Math.max(prior.offset, next.offset)
  const priorEnd = prior.offset + prior.messages.length
  const comparable = prior.field === next.field && commonOffset <= priorEnd
  let sharedCount = next.offset
  if (comparable) {
    const end = Math.min(priorEnd, next.offset + next.messages.length)
    const useHashes = prior.hashes.length > 0 && next.hashes.length > 0
    const previousMessages = useHashes ? prior.hashes : prior.messageJSON
    const currentMessages = useHashes ? next.hashes : next.messageJSON
    sharedCount = commonOffset
    while (
      sharedCount < end &&
      previousMessages[sharedCount - prior.offset] === currentMessages[sharedCount - next.offset]
    ) {
      sharedCount++
    }
  }

  const snapshot = Boolean(next.notice || prior.notice)
  const sameInput = snapshot
    ? Boolean(next.requestHash) && next.requestHash === prior.requestHash
    : comparable && sharedCount === prior.total && sharedCount === next.total
  const repeated = sameTop && sameInput

  if (repeated) return { sharedCount, repeated, notice: '客户端重发相同请求，没有新增输入' }
  if ((comparable && sharedCount < priorEnd) || next.total < prior.total) {
    return { sharedCount, repeated, notice: `历史从第 ${sharedCount + 1} 条起发生变化，展示实际替换内容` }
  }
  const notice = comparable
    ? `已折叠 ${sharedCount - commonOffset} 条相同历史`
    : '上一轮没有可比较的历史，展示已保存输入'
  return { sharedCount, repeated, notice }
}

export function getRequestDelta(previous: TrafficLog | undefined, current: TrafficLog) {
  const next = splitRequest(current)
  if (!next) {
    const notice = current.truncated ? '正文已截断，无法可靠比较历史' : '正文无法按消息拆分，展示原始记录'
    return {
      top: '',
      removedTopFields: [] as string[],
      body: current.body || '',
      notice,
      sharedCount: 0,
      repeated: false
    }
  }

  const prior = splitRequest(previous)
  const sameTop = Boolean(
    prior && (prior.topHash && next.topHash ? prior.topHash === next.topHash : prior.topJSON === next.topJSON)
  )
  const removedTopFields =
    prior && Boolean(prior.notice) === Boolean(next.notice)
      ? Object.keys(prior.top).filter(key => !Object.prototype.hasOwnProperty.call(next.top, key))
      : []
  const { sharedCount, repeated, notice: historyNotice } = compareRequestHistory(prior, next, sameTop)
  const notice = next.notice
    ? `${historyNotice}。第 ${next.offset + 1}～${next.total} 条消息的摘要：${next.notice}`
    : historyNotice
  const top = sameTop ? '' : formatTopChanges(prior, next, removedTopFields)
  const body = JSON.stringify({ [next.field]: next.messages.slice(Math.max(0, sharedCount - next.offset)) })
  return { top, removedTopFields, body, notice, sharedCount, repeated }
}

const compactionKindLabels: Record<string, string> = {
  native: '原生压缩',
  automatic: '自动压缩策略',
  history: '压缩历史重放'
}

/** 压缩方式的中文名；未知取值原样返回，便于发现上游新增的类型。 */
export function compactionKindLabel(kind?: string): string {
  return (kind && compactionKindLabels[kind]) || kind || ''
}

export function upstreamStatus(entry: Pick<RequestLogEntry, 'upstreamSent' | 'upstreamStatusCode'>) {
  if (entry.upstreamSent === false) return '未发送到上游'
  if (entry.upstreamStatusCode) return `上游 HTTP ${entry.upstreamStatusCode}`
  return entry.upstreamSent ? '已发送，未收到响应头' : '未记录上游阶段'
}

export function attemptStatus(entry: Pick<RequestLogEntry, 'status' | 'statusCode'>) {
  const label = logStatusLabel(entry.status)
  return `尝试结果：${label}${entry.statusCode ? ` ${entry.statusCode}` : ''}`
}

export function logStatus(entry: SystemLogSummary): { label: string; color: string } {
  const statuses: Record<string, { label: string; color: string }> = {
    processing: { label: '处理中', color: 'info' },
    retrying: { label: '上游重试中', color: 'warning' },
    completed: { label: '已完成', color: 'success' },
    cancelled: { label: '已取消', color: 'secondary' },
    interrupted: { label: '未正常收尾', color: 'warning' },
    blocked: { label: '已拦截', color: 'warning' }
  }
  if (entry.status === 'cancelled' && entry.errorType === 'downstream_write') {
    return { label: errorLabel(entry.errorType), color: 'secondary' }
  }
  if (entry.status && statuses[entry.status]) return statuses[entry.status]!
  if (entry.status === 'failed') {
    const code = entry.errorType
    const warning = code === 'rate_limit' || code === 'model_capacity'
    return { label: errorLabel(code) || '失败', color: warning ? 'warning' : 'error' }
  }
  return { label: entry.missingPhases?.length ? '阶段记录不完整' : '结束状态未知', color: 'warning' }
}
