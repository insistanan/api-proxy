export interface JournalStatus {
  enabledAt: string | null
  timeZone: string
  today: string
  syncIssue: boolean
}

export interface JournalDay {
  date: string
  tokens: number
  coverage: 'unrecorded' | 'partial' | 'open' | 'complete'
}

export interface JournalUsage {
  input: number
  /** 逐条归一后的输入总量（含缓存），与请求日志、渠道指标同一口径。 */
  inputTotal: number
  output: number
  cacheCreation: number
  cacheRead: number
  attempts: number
}

export interface JournalDetail extends JournalDay {
  upstream: JournalUsage
  estimated: JournalUsage
  missingAttempts: number
  models: Array<{ name: string; tokens: number }>
  peakHour: string | null
  updatedAt: string | null
  timeZone: string
  revision: number
  lateUpdate: boolean
}
