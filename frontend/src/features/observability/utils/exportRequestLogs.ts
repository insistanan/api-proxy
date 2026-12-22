import type { RequestLogEntry } from '@/types/logs'
import { downloadCsv } from '@/features/observability/utils/exportCsv'
import { responseModelNotice } from '@/features/observability/utils/responseModel'

export function exportRequestLogs(requestLogs: RequestLogEntry[], page: number) {
  downloadCsv(
    `模型调用-第${page}页.csv`,
    [
      '时间',
      '请求 ID',
      '尝试 ID',
      '入口',
      '状态',
      '尝试结果码',
      '上游 HTTP',
      '渠道',
      '请求模型',
      '映射目标',
      '发往上游',
      '上游响应模型',
      '模型差异',
      '总耗时(ms)',
      '首字(ms)',
      '输入 Token（未缓存）',
      '输出 Token',
      '缓存创建',
      '缓存读取',
      '重试',
      '流式',
      '错误类型',
      '错误原因'
    ],
    requestLogs.map(log => [
      log.timestamp,
      log.requestId || '',
      log.attemptId || '',
      log.entry || log.apiType,
      log.status,
      log.statusCode || '',
      log.upstreamStatusCode || '',
      log.channelName || '',
      log.model,
      log.resolvedModel || '',
      log.sentUpstreamModel || '',
      log.upstreamResponseModel || '',
      responseModelNotice(log),
      log.durationMs || '',
      log.firstTokenMs || '',
      log.inputTokens || 0,
      log.outputTokens || 0,
      log.cacheCreationTokens || 0,
      log.cacheReadTokens || 0,
      log.retried ? '是' : '否',
      log.stream ? '是' : '否',
      log.errorType || '',
      log.errorMessage || ''
    ])
  )
}
