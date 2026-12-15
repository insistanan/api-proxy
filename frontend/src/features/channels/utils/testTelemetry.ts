import type { TestTelemetry } from '@/types/model-test'

export const seconds = (ms: number | null) => (ms == null ? '—' : `${(ms / 1000).toFixed(2)}s`)

export function speedHint(value: TestTelemetry) {
  if (value.tokensPerSecond != null) return '正文 token 数 ÷ 首段正文至流结束的耗时'
  if (value.ttftMs == null) return '未收到正文，无法测速'
  if (value.totalMs - value.ttftMs < 50) return '首段正文到流结束不足 50 毫秒，无法准确测速'
  if (!value.outputTokens) return '上游未返回有效输出用量'
  return '无法确定正文 token 数，未计算速度'
}
