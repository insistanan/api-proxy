import { observabilityApi } from '@/features/observability/services/observability'
import { getRequestDelta, logConversationKey, traceContent } from '@/features/observability/utils/logConversation'
import type { SystemLogDetail, TrafficLog } from '@/types/logs'

async function conversationIds(key: string, signal: AbortSignal) {
  // 分页从最新一页向前查，每页内部按轮次正序返回。
  const ids = new Set<string>()
  let before: string | undefined
  let expected: number | undefined
  do {
    const page = await observabilityApi.getLogConversationRequests({ key, before, limit: 100 }, signal)
    signal.throwIfAborted()
    if (!page.logs.length) throw new Error(before ? '会话轮次不完整，请刷新后重新导出' : '暂无可导出的会话日志')
    expected ??= page.logs[page.logs.length - 1].conversationRound
    for (let index = page.logs.length - 1; index >= 0; index--) {
      const { requestId, conversationRound } = page.logs[index]
      if (!expected || conversationRound !== expected || ids.has(requestId)) {
        throw new Error('会话轮次已变化，请刷新后重新导出')
      }
      ids.add(requestId)
      expected--
    }
    before = page.nextCursor
  } while (before && expected)
  if (expected || before) throw new Error('会话轮次不完整，请刷新后重新导出')
  return Array.from(ids).reverse()
}

function content(body?: string): unknown {
  if (!body) return null
  try {
    return JSON.parse(body)
  } catch (error) {
    // 纯文本回复和截断的 JSON 都按原文保留。
    if (error instanceof SyntaxError) return body
    throw error
  }
}

function exportRound(detail: SystemLogDetail, round: number, previous?: TrafficLog) {
  const { input, output, attempts } = traceContent(detail.trafficLogs)
  const delta = input?.body && getRequestDelta(previous, input)
  const record = {
    round,
    summary: detail.summary,
    input: input
      ? {
          bodyState: input.bodyState,
          truncated: input.truncated,
          originalBytes: input.originalBytes,
          changes: delta ? { ...delta, top: content(delta.top), body: content(delta.body) } : null
        }
      : null,
    output: output
      ? {
          phase: output.phase,
          bodyState: output.bodyState,
          truncated: output.truncated,
          originalBytes: output.originalBytes,
          body: content(output.body)
        }
      : null,
    attempts: attempts.map(({ request, response, error, headers }) => ({
      attemptId: request?.attemptId ?? response?.attemptId ?? error?.attemptId ?? headers?.attemptId,
      statusCode: response?.statusCode ?? headers?.statusCode,
      error: error?.body
    })),
    context: detail.contexts?.find(snapshot => snapshot.phase === input?.phase),
    contextChange: detail.contextChange,
    toolLinks: detail.toolLinks
  }
  return { input, record }
}

export async function exportConversation(
  key: string,
  signal: AbortSignal,
  progress: (done: number, total: number) => void
) {
  const ids = await conversationIds(key, signal)
  const exportedAt = new Date().toISOString()
  const parts: Array<string | Blob> = [
    `{"conversationKey":${JSON.stringify(key)},"exportedAt":"${exportedAt}","roundCount":${ids.length},"rounds":[\n`
  ]
  let previous: TrafficLog | undefined
  progress(0, ids.length)
  // 按批读取，逐轮编码，只保留上一轮输入用于比较，不挤占页面详情缓存。
  for (let offset = 0; offset < ids.length; offset += 3) {
    const batch = await Promise.all(ids.slice(offset, offset + 3).map(id => observabilityApi.getSystemLog(id, signal)))
    signal.throwIfAborted()
    for (const [index, detail] of batch.entries()) {
      const round = offset + index + 1
      if (detail.requestId !== ids[round - 1] || logConversationKey(detail.summary) !== key) {
        throw new Error(`第 ${round} 轮的会话信息已变化，请刷新后重新导出`)
      }
      const { input, record } = exportRound(detail, round, previous)
      parts.push(new Blob([round > 1 ? ',\n' : '', JSON.stringify(record, null, 2)]))
      previous = input
      progress(round, ids.length)
    }
  }
  parts.push('\n]}')
  const filename = `conversation-${key.replace(/[^a-zA-Z0-9_-]/g, '_').slice(-64)}-${exportedAt.replace(/[:.]/g, '-')}.json`
  return { filename, blob: new Blob(parts, { type: 'application/json;charset=utf-8' }) }
}
