/**
 * 输入总量（token），与后端 tokenusage.TotalInputTokens 对齐。
 *
 * 与 cacheHitRate 使用同一判据：缓存读取大于 input 时说明 input 只是未缓存余量，
 * 需要加上缓存量；否则 input 已是含缓存的总量，再与 read+creation 取较大者兜底
 * 缓存创建未计入 input 的上游。
 */
export function totalInputTokens(input?: number, cacheRead?: number, cacheCreation?: number): number {
  const inputTokens = Math.max(0, input ?? 0)
  const readTokens = Math.max(0, cacheRead ?? 0)
  const creationTokens = Math.max(0, cacheCreation ?? 0)
  return readTokens > inputTokens
    ? inputTokens + readTokens + creationTokens
    : Math.max(inputTokens, readTokens + creationTokens)
}

export interface InputTokenFields {
  inputTotalTokens?: number
  totalInputTokens?: number
  inputTokens?: number
  cacheReadTokens?: number
  cacheCreationTokens?: number
}

/**
 * 优先取后端逐条归一的输入总量（兼容 RequestLogEntry.inputTotalTokens 与 KeyHistoryDataPoint.totalInputTokens）；
 * 旧记录缺总量时按单条缓存明细回退。三项明细全缺失时返回 undefined。
 */
export function resolveInputTotalTokens(fields: InputTokenFields): number | undefined {
  const normalized = fields.inputTotalTokens ?? fields.totalInputTokens
  if (normalized !== undefined) return normalized
  if (
    fields.inputTokens === undefined &&
    fields.cacheReadTokens === undefined &&
    fields.cacheCreationTokens === undefined
  ) {
    return undefined
  }
  return totalInputTokens(fields.inputTokens, fields.cacheReadTokens, fields.cacheCreationTokens)
}

/**
 * 缓存命中率口径（%），与后端请求日志、渠道指标的归一结果一致。
 *
 * 上游对 input 的报法不一致：
 * - 多数中转/OpenAI/Gemini：input 是本次输入总量，cache_read 是它的子集；
 * - Anthropic 原生：input 只是未缓存余量，需要再加上缓存量。
 *
 * 判据见 totalInputTokens。TotalInputTokens 恒不小于 cacheRead，结果不会超过 100。
 * 没有输入数据返回 undefined，有输入但未命中缓存返回 0。
 *
 * 注意：汇总一个时间窗口时不能先加总原始 inputTokens 再调用本函数——同一窗口常混有两种
 * 上游，应先对每条记录调用 totalInputTokens 再求和（见各图表的分桶累加）。
 */
export function cacheHitRate(
  input?: number,
  cacheRead?: number,
  cacheCreation?: number,
  inputTotal?: number
): number | undefined {
  const total = inputTotal ?? totalInputTokens(input, cacheRead, cacheCreation)
  if (total <= 0) return undefined
  const readTokens = Math.max(0, cacheRead ?? 0)
  return (readTokens / total) * 100
}
